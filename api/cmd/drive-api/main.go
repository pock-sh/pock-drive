// Command drive-api serves Pock Drive.
//
//	drive-api serve    run the HTTP API, job runner and live-update hub
//	drive-api migrate  apply database migrations and exit
//	drive-api search-eval  measure search against judged queries (read-only)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/geocode"
	"github.com/pock-sh/pock-drive/api/internal/geoip"
	"github.com/pock-sh/pock-drive/api/internal/graceful"
	"github.com/pock-sh/pock-drive/api/internal/httpapi"
	"github.com/pock-sh/pock-drive/api/internal/mcpserver"
	"github.com/pock-sh/pock-drive/api/internal/sftpserver"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
	"github.com/pock-sh/pock-drive/api/internal/rerank"
	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
	"github.com/pock-sh/pock-drive/api/internal/sqlexec"
	"github.com/pock-sh/pock-drive/api/internal/updater"
	"github.com/pock-sh/pock-drive/api/migrations"
)

// drainDelay: how long a stopping server still answers new requests before
// it closes its listener. Then requests in flight get shutdownGrace
// (DRIVE_SHUTDOWN_GRACE, default 15 s). drainDelay + the grace + 8 s for the
// scene-open flush must stay within the pod's terminationGracePeriodSeconds
// (30 s by default; deploy/prod/api.yaml sets 300 with a 270 s grace).
const drainDelay = 5 * time.Second

func shutdownGrace(log *slog.Logger) time.Duration {
	v := os.Getenv("DRIVE_SHUTDOWN_GRACE")
	if v == "" {
		return 15 * time.Second
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		log.Warn("DRIVE_SHUTDOWN_GRACE is not a duration; using 15s", "value", v)
		return 15 * time.Second
	}
	return d
}

func main() {
	sqlexec.Main()    // a database worker (internal/sqlexec) is this binary too
	scriptexec.Main() // so is a script worker (internal/scriptexec)
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log) // db.Migrate's lock retries log through it
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	updater.CleanupOldBinary()
	updater.RestartHook = restartInstalledService
	switch cmd {
	case "serve":
		var serveArgs []string
		if len(os.Args) > 2 {
			serveArgs = os.Args[2:]
		}
		handled, svcErr := runAsServiceIfNeeded(log, func(svcCtx context.Context) error {
			return serve(svcCtx, log, serveArgs)
		})
		if handled {
			err = svcErr
		} else {
			err = serve(ctx, log, serveArgs)
		}
	case "version", "--version", "-v":
		fmt.Printf("pock-drive %s (%s, %s/%s)\n", updater.NormalizeVersion(updater.Version), updater.Commit, runtime.GOOS, runtime.GOARCH)
		return
	case "update":
		err = runUpdateCmd(ctx, os.Args[2:])
	case "service":
		err = runServiceCmd(os.Args[2:])
	case "migrate":
		err = migrate(ctx, log)
	case "admin":
		err = runAdmin(ctx, log, os.Args[2:])
	case "search-eval":
		err = searchEval(ctx, os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q (serve | version | update | service | migrate | admin | search-eval)", cmd)
	}
	if err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func migrate(ctx context.Context, log *slog.Logger) error {
	driver := os.Getenv("DRIVE_DB")
	url := os.Getenv("DRIVE_DATABASE_URL")
	if url == "" && (driver == "" || driver == "sqlite") {
		dataDir := os.Getenv("DRIVE_DATA_DIR")
		if dataDir == "" {
			dataDir = "./data"
		}
		url = "file:" + dataDir + "/pock-drive.db"
	}
	pool, err := db.Open(ctx, driver, url)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		return err
	}
	log.Info("migrations applied")
	return nil
}

func serve(ctx context.Context, log *slog.Logger, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--no-local-worker" || a == "--local-worker=false" || a == "--with-local-worker=false" || a == "--no-worker":
			cfg.LocalWorker = false
		case a == "--with-local-worker" || a == "--local-worker=true" || a == "--with-local-worker=true":
			cfg.LocalWorker = true
		case a == "--no-web" || a == "--serve-web=false":
			cfg.ServeWeb = false
		case a == "--serve-web" || a == "--serve-web=true":
			cfg.ServeWeb = true
		case a == "--web-url" && i+1 < len(args):
			i++
			cfg.WebURL = strings.TrimRight(strings.TrimSpace(args[i]), "/")
		case strings.HasPrefix(a, "--web-url="):
			cfg.WebURL = strings.TrimRight(strings.TrimSpace(strings.TrimPrefix(a, "--web-url=")), "/")
		}
	}
	if !cfg.ServeWeb {
		if cfg.WebURL == "" {
			log.Warn("web UI and /s/* share pages disabled (DRIVE_SERVE_WEB=false) with no DRIVE_WEB_URL configured — public share links will not resolve unless an edge web domain or custom share host is set")
		} else {
			log.Info("built-in web UI disabled; resolving web & share links via edge web_url", "web_url", cfg.WebURL)
		}
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	pool, err := db.Open(ctx, cfg.DBDriver, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		return err
	}
	var store blob.Store
	var s3Store *blob.S3Store
	switch cfg.Storage {
	case "disk":
		store, err = blob.NewDisk(blob.DiskOptions{Dir: cfg.DataDir, PublicURL: cfg.PublicURL, Secret: cfg.Secret})
	case "s3":
		s3Store, err = blob.New(ctx, blob.Options{Endpoint: cfg.S3Endpoint, Region: cfg.S3Region, Bucket: cfg.S3Bucket,
			AccessKey: cfg.S3AccessKey, SecretKey: cfg.S3SecretKey, PathStyle: cfg.S3PathStyle})
		store = s3Store
	}
	if err != nil {
		return err
	}
	if cfg.Env == "local" || cfg.Storage == "disk" {
		if err := store.EnsureBucket(ctx, []string{cfg.PublicURL}); err != nil {
			return fmt.Errorf("ensure storage: %w", err)
		}
	}
	m := metrics.New()
	svc := &core.Service{DB: pool, Blob: store, Embed: embed.New(cfg.EmbedURL, cfg.EmbedKey, cfg.EmbedModel), Log: log,
		Rerank:    rerank.New(cfg.RerankURL, cfg.RerankKey, cfg.RerankModel, cfg.RerankTimeout),
		PublicURL: cfg.PublicURL, WebURL: cfg.EffectiveWebURL(), Secret: cfg.Secret, URLTTL: cfg.SignedURLTTL, Hooks: core.Hooks{OnEvent: m.OnEvent, OnTransformWait: m.TransformWaitSeconds.Observe, OnTransformHit: m.TransformCacheHits.Inc,
			OnTransformStuckDeletes: m.TransformStuckDeletes.Set,
			OnTransformStepCacheHit: func(provider, op string) { m.TransformStepCacheHits.WithLabelValues(provider, op).Inc() },
			OnTransformStep: func(provider, op, state string, seconds float64) {
				m.TransformStepSeconds.WithLabelValues(provider, op, state).Observe(seconds)
			},
			OnTransformRun: func(state string, seconds float64) {
				m.TransformRuns.WithLabelValues(state).Inc()
				m.TransformRunSeconds.Observe(seconds)
			}},
		StaffDomains: cfg.StaffDomains, ArchiveMode: cfg.Archive, ArchiveRestoreManagers: cfg.ArchiveRestoreManagers, DeferredQuiet: cfg.DeferredQuiet,
		ArchiveRetryAfter: core.DefaultArchiveRetryAfter, ArchiveRecheckAfter: core.DefaultArchiveRecheckAfter,
		Costs: core.CostRates{Currency: cfg.CostCurrency, StorageGBMonth: cfg.CostStorageGBMonth, EgressGB: cfg.CostEgressGB}}
	svc.Rerank.Probabilities = cfg.RerankProbabilities
	svc.Notifications = cfg.Notifications
	if svc.ClientReleaseKeys, err = core.ParseReleaseKeys(cfg.ClientReleaseKeys); err != nil {
		log.Error("DRIVE_CLIENT_RELEASE_KEYS", "err", err)
		os.Exit(1)
	}
	if geo, err := geoip.Open(cfg.GeoIPDB); err != nil {
		log.Warn("visitor places off: can't open the GeoIP database", "path", cfg.GeoIPDB, "err", err)
	} else if geo != nil {
		svc.Geo = geo
		defer geo.Close()
	}
	switch cfg.Archive {
	case "emulated":
		svc.Tiering = &blob.Emulated{RestoreAfter: cfg.ArchiveEmulatedRestore}
		// Nothing is billed per call here, and a developer is watching: check
		// back on the next chore tick instead of waiting out the S3 back-offs.
		svc.ArchiveRetryAfter, svc.ArchiveRecheckAfter = 0, 0
	case "s3":
		if s3Store != nil {
			svc.Tiering = s3Store.Tiering()
		}
	}
	log.Info("archive tiers", "mode", cfg.Archive)
	dbs, databasesOff := openDatabasesWhy(cfg.Databases, log)
	if dbs != nil {
		d := cfg.Databases
		defer dbs.Close()
		svc.Databases = dbs
		svc.DatabaseOpLogRetention = time.Duration(d.OpLogDays) * 24 * time.Hour
		svc.DatabaseResultRetention = time.Duration(d.ResultDays) * 24 * time.Hour
		svc.Hooks.OnDatabaseOp, svc.Hooks.OnDatabaseRead, svc.Hooks.OnDatabaseInflight = m.OnDatabaseOp, m.OnDatabaseRead, m.OnDatabaseInflight
	}
	log.Info("databases", "on", svc.Databases != nil)
	var scriptsOff string
	svc.Scripts, scriptsOff = openScripts(ctx, cfg.Scripts, log) // scripts.go
	log.Info("scripts", "on", svc.Scripts != nil)
	if _, err := svc.EnsureRoot(ctx); err != nil {
		return fmt.Errorf("ensure root: %w", err)
	}
	if err := svc.EnsureWorkerMesh(ctx); err != nil {
		return fmt.Errorf("ensure worker mesh: %w", err)
	}
	if len(cfg.HostMounts) > 0 {
		specs := make([]core.HostMountSpec, 0, len(cfg.HostMounts))
		for _, hm := range cfg.HostMounts {
			specs = append(specs, core.HostMountSpec{
				Name: hm.Name, Path: hm.Path, Public: hm.Public, ReadOnly: hm.ReadOnly, AdminOnly: hm.AdminOnly,
			})
		}
		if err := svc.ConfigureHostMounts(ctx, specs); err != nil {
			return fmt.Errorf("configure host mounts: %w", err)
		}
		log.Info("host mounts configured", "count", len(specs))
	}
	if err := svc.EnsurePlugins(ctx); err != nil {
		log.Warn("plugins init failed", "err", err)
	}
	svc.SeedWizardDefaults(ctx, cfg.BrandName, cfg.BrandLogoURL, cfg.DefaultTheme, cfg.EnableDownloader, cfg.AutoIndex)

	srv := &httpapi.Server{S: svc, Cfg: cfg, Log: log, Metrics: m, Hub: httpapi.NewHub(svc, log), Stopping: make(chan struct{}),
		Geocoder: geocode.New(cfg.GeocoderURL, "pock-drive/1 (+"+cfg.PublicURL+")"), DatabasesOff: databasesOff, ScriptsOff: scriptsOff}
	local := cfg.Env == "local"
	srv.Webhooks = core.WebhookPolicy{AllowHTTP: local, AllowLoopback: local}
	switch cfg.AuthMode {
	case "local":
		loc := auth.NewLocal(pool)
		srv.Decider, srv.Granter = loc, loc
	case "dev":
		dev, err := auth.LoadDev(pool, cfg.AccessFixture)
		if err != nil {
			return err
		}
		if err := dev.Seed(ctx, svc); err != nil {
			return fmt.Errorf("seed fixture people: %w", err)
		}
		srv.Dev, srv.Decider, srv.Granter = dev, dev, dev
		log.Warn("DEV AUTH: anyone reaching this API can sign in as a fixture person", "fixture", cfg.AccessFixture)
	case "oidc":
		o, err := auth.NewOIDC(ctx, cfg.OIDCIssuer, cfg.OIDCClientID, cfg.PublicURL, cfg.Secret)
		if err != nil {
			return fmt.Errorf("oidc discovery: %w", err)
		}
		loc := auth.NewLocal(pool)
		srv.OIDC, srv.Decider, srv.Granter = o, loc, loc
	}
	if err := bootstrapAdmin(ctx, cfg, svc, log); err != nil {
		return err
	}
	srv.MCP = mcpserver.Handler(svc, srv.VerifyToken, mcpserver.Options{Name: cfg.MCPName, Title: cfg.BrandName})

	background, stop := context.WithCancel(ctx)
	var loops sync.WaitGroup
	defer func() { stop(); loops.Wait() }()
	loops.Go(func() { srv.Hub.Run(background) })
	runner := &core.JobRunner{S: svc, Webhooks: srv.Webhooks, OnJob: m.OnJob}
	loops.Go(func() { runner.Run(background) })
	svc.StartScriptAutomation(background)
	loops.Go(func() { svc.RunHostMountIndexer(background, log) })
	loops.Go(func() { svc.RunMutualBackupScheduler(background, log) })
	loops.Go(func() { srv.RunBackupScheduler(background) })
	loops.Go(func() { svc.RunExtensionAutoIndexer(background, log) })
	updateCtx, cancelForUpdate := context.WithCancel(ctx)
	defer cancelForUpdate()
	auCfg := svc.GetAutoUpdateConfig(ctx, updater.RuntimeConfig{
		Enabled:              cfg.AutoUpdate,
		Channel:              cfg.UpdateChannel,
		WaitForIdle:          cfg.UpdateWaitForIdle,
		CheckIntervalMinutes: cfg.UpdateIntervalMinutes,
		Repo:                 cfg.UpdateRepo,
	})
	activityFn := func(c context.Context) (int, string) {
		reqN := srv.InFlightRequests()
		workN, workReason := svc.ActiveWorkCount(c)
		total := reqN + workN
		var parts []string
		if reqN > 0 {
			parts = append(parts, fmt.Sprintf("%d HTTP request(s)", reqN))
		}
		if workReason != "" {
			parts = append(parts, workReason)
		}
		return total, strings.Join(parts, ", ")
	}
	srv.Updater = updater.NewManager(auCfg, activityFn, func() {
		log.Info("smart-updater triggering fast graceful cutover")
		cancelForUpdate()
		go func() {
			time.Sleep(3 * time.Second)
			os.Exit(0)
		}()
	}, log)
	loops.Go(func() { srv.Updater.Run(updateCtx) })
	sftpAddr := os.Getenv("DRIVE_SFTP_ADDR")
	if sftpAddr != "off" && sftpAddr != "disabled" {
		if sftpSrv, err := sftpserver.New(svc, func(c context.Context, tok string) (core.Actor, error) { return srv.VerifyToken(c, tok, nil) }, sftpAddr, log); err == nil {
			loops.Go(func() { sftpSrv.Run(background) })
			srv.SFTPPortFn = sftpSrv.Port
		} else {
			log.Warn("sftp init failed", "err", err)
		}
	}
	lanHTTPPort := 8080
	if tcp, ok := listener.Addr().(*net.TCPAddr); ok && tcp.Port > 0 {
		lanHTTPPort = tcp.Port
	}
	loops.Go(func() { svc.RunLANBeacon(background, lanHTTPPort, srv.SFTPPortFn, log) }) // scripting v2: no-op while DRIVE_SCRIPTS_AUTOMATION is off
	if cfg.LocalWorker {
		loopbackURL := "http://127.0.0.1:8080"
		if tcp, ok := listener.Addr().(*net.TCPAddr); ok && tcp.Port > 0 {
			loopbackURL = fmt.Sprintf("http://127.0.0.1:%d", tcp.Port)
		}
		lwCfg := core.LocalWorkerConfig{
			APIURL:      loopbackURL,
			Token:       cfg.WorkerToken,
			WorkerDir:   cfg.WorkerDir,
			WorkerName:  cfg.WorkerName,
			Concurrency: cfg.WorkerConcurrency,
		}
		loops.Go(func() { core.RunLocalWorker(background, lwCfg, log) })
	}

	hs := &http.Server{Addr: cfg.Listen, Handler: srv.Router(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	hs.RegisterOnShutdown(func() { close(srv.Stopping) })
	gs := &graceful.Server{}
	srv.Draining = gs.Draining
	grace := shutdownGrace(log)
	log.Info("drive-api listening", "addr", cfg.Listen, "public_url", cfg.PublicURL, "auth", cfg.AuthMode, "embedder", svc.Embed.Enabled(), "reranker", svc.Rerank.Enabled())
	// On SIGTERM: /readyz turns 503 and responses close their connections,
	// new requests are still served for drainDelay while the ingress learns
	// this replica is going, then requests in flight (a WebDAV PUT streaming
	// a big file) get the grace to finish. Upload state lives in the database
	// and storage, never in this process: a cut upload resumes elsewhere.
	err = gs.Serve(ctx, hs, listener, graceful.Options{Drain: drainDelay, Grace: grace, Log: log.Info})
	return err
}

// openDatabases starts the databases feature, or returns nil: a feature
// that can't start (its private directory can't be made, say) is logged
// loudly and left off, and the drive serves everything else.
func openDatabases(d config.DatabasesConfig, log *slog.Logger) *core.Databases {
	dbs, _ := openDatabasesWhy(d, log)
	return dbs
}

// openDatabasesWhy is openDatabases with the reason a feature that is
// switched on stays off, for the admin page ("disabled: sandbox
// unavailable: landlock"). The worker sandbox is all or nothing: on Linux
// NewDatabases makes this process non-dumpable and runs a real worker
// that must show every layer; elsewhere (no Landlock or seccomp, so never
// production) the feature runs only with DRIVE_DATABASES_DEV_UNSANDBOXED=1.
func openDatabasesWhy(d config.DatabasesConfig, log *slog.Logger) (*core.Databases, string) {
	if !d.On {
		return nil, ""
	}
	if !sqlexec.Sandboxed && !d.DevUnsandboxed {
		why := "sandbox unavailable: no Landlock or seccomp on " + runtime.GOOS
		log.Error("DATABASES DISABLED: "+why+"; DRIVE_DATABASES_DEV_UNSANDBOXED=1 runs it unsandboxed for local development", "os", runtime.GOOS)
		return nil, "disabled: " + why
	}
	dbs, err := core.NewDatabases(core.DatabaseLimits{MaxBytes: d.MaxBytes, Statement: d.Statement, Transaction: d.Transaction,
		MaxRows: d.MaxRows, MaxResultBytes: d.MaxResultBytes, MaxStatements: d.MaxStatements, MaxParamsBytes: d.MaxParamsBytes, MaxBulk: d.MaxBulk,
		Copies: d.Copies, Reads: d.Reads, WorkerBytes: d.WorkerBytes, Queue: d.Queue, QueueWait: d.QueueWait, Retries: d.Retries, CacheBytes: d.CacheBytes, TempDir: d.TempDir})
	if err != nil {
		why := "could not start (see the API log)"
		var se *sqlexec.SandboxError
		if errors.As(err, &se) {
			why = se.Reason()
		}
		log.Error("DATABASES DISABLED: the feature could not start; the drive runs without it", "reason", why, "err", err, "tmpdir", d.TempDir)
		return nil, "disabled: " + why
	}
	if !sqlexec.Sandboxed {
		log.Warn("DATABASES UNSANDBOXED: workers run with resource limits only (DRIVE_DATABASES_DEV_UNSANDBOXED=1, local development)", "os", runtime.GOOS)
	}
	return dbs, ""
}


func runUpdateCmd(ctx context.Context, args []string) error {
	checkOnly := false
	repo := os.Getenv("DRIVE_UPDATE_REPO")
	if repo == "" {
		repo = updater.DefaultRepo
	}
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--check":
			checkOnly = true
		case args[i] == "--repo" && i+1 < len(args):
			i++
			repo = args[i]
		case strings.HasPrefix(args[i], "--repo="):
			repo = strings.TrimPrefix(args[i], "--repo=")
		}
	}
	st, err := updater.Check(ctx, repo, false, true)
	if err != nil {
		return err
	}
	if !st.UpdateAvailable {
		fmt.Printf("pock-drive %s is already up to date.\n", st.CurrentVersion)
		return nil
	}
	fmt.Printf("Update available: %s -> %s (%s)\n", st.CurrentVersion, st.LatestVersion, st.ReleaseURL)
	if checkOnly {
		return nil
	}
	fmt.Printf("Downloading %s...\n", st.AssetName)
	if _, err := updater.Apply(ctx, repo); err != nil {
		return err
	}
	fmt.Printf("Updated pock-drive to %s.\n", st.LatestVersion)
	if err := restartInstalledService(); err == nil {
		fmt.Println("Restarted background service.")
	} else {
		fmt.Println("Restart Pock Drive to use the new version.")
	}
	return nil
}

