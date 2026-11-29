// Package config reads the service configuration from DRIVE_* variables.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env         string // local | staging | production
	Listen      string
	PublicURL   string // origin users see, e.g. https://drive.example.com
	BrandName        string // white-label display name (default: Pock Drive)
	BrandURL         string // optional footer/home URL
	BrandLogoURL     string // optional starter logo URL (DRIVE_BRAND_LOGO_URL)
	DefaultTheme     string // optional starter theme preset: midnight|carbon|aurora|daylight|mono (DRIVE_DEFAULT_THEME)
	AutoUpdate            bool   // automatically download & apply server updates (DRIVE_AUTO_UPDATE)
	UpdateRepo            string // GitHub owner/repo for release checks (DRIVE_UPDATE_REPO)
	UpdateChannel         string // stable | nightly (DRIVE_UPDATE_CHANNEL)
	UpdateWaitForIdle     bool   // smart idle gate before swapping binaries (DRIVE_UPDATE_WAIT_IDLE, default true)
	UpdateIntervalMinutes int    // poll interval in minutes (DRIVE_UPDATE_INTERVAL_MINUTES)
	EnableDownloader bool   // starter Media Downloader plugin toggle (DRIVE_ENABLE_DOWNLOADER, default true)
	AutoIndex        *bool  // optional starter extension auto-indexing override (DRIVE_AUTO_INDEX)
	MCPName     string // MCP server identifier (default: pock-drive)
	DAVRealm    string // WebDAV Basic auth realm (default: BrandName)
	DBDriver    string // sqlite | libsql | postgres
	DatabaseURL string
	Secret      []byte // signs link-unlock cookies, encrypts link tokens
	WebDir      string // built SPA to serve; empty in dev (Vite serves it)
	ServeWeb    bool   // serve built-in/embedded web UI & /s/* share pages (DRIVE_SERVE_WEB, default true)
	WebURL      string // optional external/edge web origin (DRIVE_WEB_URL, e.g. Cloudflare Pages/Workers)

	Storage     string // disk | s3
	DataDir     string // local blob directory when Storage == "disk"
	HostMounts  []HostMountConfig // optional live passthrough host folders (DRIVE_HOST_MOUNTS)
	WorkerToken       string            // bearer secret for /api/worker/v1/* (DRIVE_WORKER_TOKEN)
	LocalWorker       bool              // supervise built-in local pock-worker by default (DRIVE_LOCAL_WORKER)
	WorkerDir         string            // optional path to pock-worker/ (DRIVE_WORKER_DIR)
	WorkerName        string            // display name for embedded local worker (DRIVE_WORKER_NAME)
	WorkerConcurrency int               // parallel slots for embedded local worker (DRIVE_WORKER_CONCURRENCY)
	S3Endpoint  string
	S3Region    string
	S3Bucket    string
	S3AccessKey string
	S3SecretKey string
	S3PathStyle bool

	EmbedURL   string
	EmbedKey   string
	EmbedModel string
	// The search reranker (llama.cpp --reranking); off when the URL is empty.
	RerankURL     string
	RerankKey     string
	RerankModel   string
	RerankTimeout time.Duration
	// RerankProbabilities: the reranker's scores are 0-1 (Qwen3-Reranker,
	// the default) rather than logits (bge-reranker: DRIVE_RERANK_SCORES=logit).
	RerankProbabilities bool

	AuthMode      string // local | dev | oidc
	AccessFixture string // dev: JSON list of people granted the drive service

	OIDCIssuer        string
	OIDCClientID      string
	AdminUsername     string // optional bootstrap admin username
	AdminEmail        string // optional bootstrap admin email
	AdminPassword     string // optional bootstrap admin password
	StaffDomains      []string
	SessionLifetime   time.Duration
	SignedURLTTL      time.Duration
	PublicRatePerMin  int
	// DeferredQuiet is DRIVE_DEFERRED_QUIET_MINUTES (default 15, 0 to 120):
	// how long a folder goes without a deferred upload before its deferred
	// processing may run (core/deferred.go). Negative here means none.
	DeferredQuiet time.Duration

	// Monthly cost estimate (admin storage report). Defaults: S3 Standard in
	// ap-southeast-2, USD per GB-month stored and per GB downloaded.
	CostCurrency       string
	CostStorageGBMonth float64
	CostEgressGB       float64

	// Maps: the MapLibre style the web app draws with, and the Nominatim
	// server address search goes through ("off" turns address search off).
	MapStyleURL     string
	MapStyleDarkURL string
	GeocoderURL     string

	// GeoIPDB is a MaxMind DB file (DB-IP City Lite in the image) that places
	// share-link visitors on the sharing activity map; empty turns that off.
	GeoIPDB string

	// ViewersDisabled is DRIVE_VIEWERS_DISABLED: file viewers (by id, e.g.
	// drive.project) the web app must not offer; docs/viewers.md.
	ViewersDisabled []string
	// ClientReleaseKeys is DRIVE_CLIENT_RELEASE_KEYS: "id:base64" Ed25519
	// public keys for desktop client release manifests (public keys only).
	ClientReleaseKeys string

	// Archive is the storage-tier mode: off | emulated (database only, for
	// dev and tests) | s3. ArchiveEmulatedRestore is how long an emulated
	// restore takes to become ready.
	Archive string
	// ArchiveRestoreManagers is DRIVE_ARCHIVE_RESTORE_BY=managers: only a
	// file's managers may restore it from deep archive. The default (readers)
	// lets anyone who can open the file ask for it back.
	ArchiveRestoreManagers bool
	ArchiveEmulatedRestore time.Duration

	// Databases is DRIVE_DATABASES=1 and its DRIVE_DATABASES_* limits
	// (docs/databases.md); off, every database route answers 404.
	Databases DatabasesConfig
	Scripts   ScriptsConfig // DRIVE_SCRIPTS (scripts.go)

	// Notifications is DRIVE_NOTIFICATIONS=1: the bell, link upload
	// sessions and their routes (docs/guide-notifications.md); off by default.
	Notifications bool
}

// DatabasesConfig holds the databases feature switch and limits. Zero
// values take the documented defaults.
type DatabasesConfig struct {
	On             bool
	MaxBytes       int64
	Statement      time.Duration
	Transaction    time.Duration
	MaxRows        int
	MaxResultBytes int
	MaxStatements  int
	MaxParamsBytes int
	MaxBulk        int
	Copies         int
	Reads          int
	WorkerBytes    int64
	ResultDays     int
	Queue          int
	QueueWait      time.Duration
	Retries        int
	CacheBytes     int64
	TempDir        string
	OpLogDays      int
	// DevUnsandboxed (DRIVE_DATABASES_DEV_UNSANDBOXED=1) lets the feature
	// run outside Linux, where workers have no Landlock or seccomp (local
	// development on a Mac). It has no effect on Linux: there the sandbox
	// is always required.
	DevUnsandboxed bool
}

// zeroIsNone: core reads 0 as "the default" and a negative as "none".
func zeroIsNone(n int64) int {
	if n == 0 {
		return -1
	}
	return int(n)
}

func loadDatabases() (DatabasesConfig, []error) {
	var errs []error
	d := DatabasesConfig{On: os.Getenv("DRIVE_DATABASES") == "1", TempDir: os.Getenv("DRIVE_DATABASES_TMPDIR"), Queue: -1, Retries: -1,
		DevUnsandboxed: os.Getenv("DRIVE_DATABASES_DEV_UNSANDBOXED") == "1"}
	num := func(key string, def int64, set func(int64)) {
		v := os.Getenv(key)
		if v == "" {
			set(def)
			return
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			errs = append(errs, fmt.Errorf("%s must be a non-negative whole number", key))
			return
		}
		set(n)
	}
	num("DRIVE_DATABASES_MAX_BYTES", 64<<20, func(n int64) { d.MaxBytes = n })
	num("DRIVE_DATABASES_STATEMENT_MS", 5000, func(n int64) { d.Statement = time.Duration(n) * time.Millisecond })
	num("DRIVE_DATABASES_TRANSACTION_MS", 15000, func(n int64) { d.Transaction = time.Duration(n) * time.Millisecond })
	num("DRIVE_DATABASES_MAX_ROWS", 1000, func(n int64) { d.MaxRows = int(n) })
	num("DRIVE_DATABASES_MAX_RESULT_BYTES", 4<<20, func(n int64) { d.MaxResultBytes = int(n) })
	num("DRIVE_DATABASES_MAX_STATEMENTS", 100, func(n int64) { d.MaxStatements = int(n) })
	num("DRIVE_DATABASES_MAX_BULK", 5000, func(n int64) { d.MaxBulk = int(n) })
	num("DRIVE_DATABASES_MAX_PARAMS_BYTES", 256<<10, func(n int64) { d.MaxParamsBytes = int(n) })
	num("DRIVE_DATABASES_COPIES", 2, func(n int64) { d.Copies = int(n) })
	num("DRIVE_DATABASES_READS", 3, func(n int64) { d.Reads = int(n) })
	num("DRIVE_DATABASES_WORKER_MB", 64, func(n int64) { d.WorkerBytes = n << 20 })
	num("DRIVE_DATABASES_RESULT_DAYS", 30, func(n int64) { d.ResultDays = int(n) })
	num("DRIVE_DATABASES_QUEUE", 16, func(n int64) { d.Queue = zeroIsNone(n) })
	num("DRIVE_DATABASES_QUEUE_WAIT_MS", 10000, func(n int64) { d.QueueWait = time.Duration(n) * time.Millisecond })
	num("DRIVE_DATABASES_RETRIES", 3, func(n int64) { d.Retries = zeroIsNone(n) })
	num("DRIVE_DATABASES_CACHE_MB", 256, func(n int64) { d.CacheBytes = n << 20 })
	num("DRIVE_DATABASES_OPLOG_DAYS", 30, func(n int64) { d.OpLogDays = int(n) })
	if v := os.Getenv("DRIVE_DATABASES"); v != "" && v != "0" && v != "1" {
		errs = append(errs, errors.New("DRIVE_DATABASES must be 0 or 1"))
	}
	return d, errs
}

func Load() (Config, error) {
	brandName := env("DRIVE_BRAND_NAME", "Pock Drive")
	storage := strings.ToLower(strings.TrimSpace(os.Getenv("DRIVE_STORAGE")))
	if storage == "" {
		if os.Getenv("DRIVE_S3_BUCKET") != "" {
			storage = "s3"
		} else {
			storage = "disk"
		}
	}
	dbURL := os.Getenv("DRIVE_DATABASE_URL")
	dbDriver := strings.ToLower(strings.TrimSpace(os.Getenv("DRIVE_DB")))
	if dbDriver == "" {
		if strings.HasPrefix(dbURL, "postgres://") || strings.HasPrefix(dbURL, "postgresql://") {
			dbDriver = "postgres"
		} else {
			dbDriver = "sqlite"
		}
	}
	c := Config{
		Env:               env("DRIVE_ENV", "local"),
		Listen:            env("DRIVE_LISTEN", "127.0.0.1:8080"),
		PublicURL:         strings.TrimRight(env("DRIVE_PUBLIC_URL", "http://127.0.0.1:8080"), "/"),
		BrandName:             brandName,
		BrandURL:              strings.TrimRight(os.Getenv("DRIVE_BRAND_URL"), "/"),
		BrandLogoURL:          strings.TrimSpace(os.Getenv("DRIVE_BRAND_LOGO_URL")),
		DefaultTheme:          strings.ToLower(strings.TrimSpace(os.Getenv("DRIVE_DEFAULT_THEME"))),
		AutoUpdate:            envBoolDefault("DRIVE_AUTO_UPDATE", false),
		UpdateRepo:            env("DRIVE_UPDATE_REPO", "pock-sh/pock-drive"),
		UpdateChannel:         strings.ToLower(strings.TrimSpace(env("DRIVE_UPDATE_CHANNEL", "stable"))),
		UpdateWaitForIdle:     envBoolDefault("DRIVE_UPDATE_WAIT_IDLE", true),
		UpdateIntervalMinutes: envIntDefault("DRIVE_UPDATE_INTERVAL_MINUTES", 0),
		EnableDownloader:      envBoolDefault("DRIVE_ENABLE_DOWNLOADER", true),
		AutoIndex:             envOptBool("DRIVE_AUTO_INDEX"),
		MCPName:           env("DRIVE_MCP_NAME", "pock-drive"),
		DAVRealm:          env("DRIVE_DAV_REALM", brandName),
		DBDriver:          dbDriver,
		DatabaseURL:       dbURL,
		Secret:            []byte(os.Getenv("DRIVE_SECRET")),
		WebDir:            os.Getenv("DRIVE_WEB_DIR"),
		ServeWeb:          envBoolDefault("DRIVE_SERVE_WEB", true),
		WebURL:            strings.TrimRight(strings.TrimSpace(os.Getenv("DRIVE_WEB_URL")), "/"),
		Storage:           storage,
		DataDir:           env("DRIVE_DATA_DIR", "./data"),
		HostMounts:        parseHostMounts(os.Getenv("DRIVE_HOST_MOUNTS")),
		WorkerToken:       strings.TrimSpace(os.Getenv("DRIVE_WORKER_TOKEN")),
		LocalWorker:       envBoolDefault("DRIVE_LOCAL_WORKER", true),
		WorkerDir:         strings.TrimSpace(os.Getenv("DRIVE_WORKER_DIR")),
		WorkerName:        strings.TrimSpace(os.Getenv("DRIVE_WORKER_NAME")),
		WorkerConcurrency: envIntDefault("DRIVE_WORKER_CONCURRENCY", 4),
		S3Endpoint:        os.Getenv("DRIVE_S3_ENDPOINT"),
		S3Region:          env("DRIVE_S3_REGION", "us-east-1"),
		S3Bucket:          os.Getenv("DRIVE_S3_BUCKET"),
		S3AccessKey:       os.Getenv("DRIVE_S3_ACCESS_KEY"),
		S3SecretKey:       os.Getenv("DRIVE_S3_SECRET_KEY"),
		S3PathStyle:       os.Getenv("DRIVE_S3_PATH_STYLE") == "true",
		EmbedURL:          strings.TrimRight(os.Getenv("DRIVE_EMBED_URL"), "/"),
		EmbedKey:          os.Getenv("DRIVE_EMBED_KEY"),
		EmbedModel:        env("DRIVE_EMBED_MODEL", "embeddinggemma-2-Q8_0"),
		RerankURL:         strings.TrimRight(os.Getenv("DRIVE_RERANK_URL"), "/"),
		RerankKey:         env("DRIVE_RERANK_KEY", os.Getenv("DRIVE_EMBED_KEY")),
		RerankModel:       env("DRIVE_RERANK_MODEL", "qwen3-reranker-0.6b-q8_0"),
		AuthMode:          env("DRIVE_AUTH_MODE", "local"),
		AccessFixture:     os.Getenv("DRIVE_ACCESS_FIXTURE"),
		OIDCIssuer:        os.Getenv("DRIVE_OIDC_ISSUER"),
		OIDCClientID:      os.Getenv("DRIVE_OIDC_CLIENT_ID"),
		AdminUsername:     strings.TrimSpace(os.Getenv("DRIVE_ADMIN_USERNAME")),
		AdminEmail:        strings.TrimSpace(os.Getenv("DRIVE_ADMIN_EMAIL")),
		AdminPassword:     os.Getenv("DRIVE_ADMIN_PASSWORD"),
		StaffDomains:      splitList(os.Getenv("DRIVE_STAFF_DOMAINS")),
		SessionLifetime:   30 * 24 * time.Hour,
		SignedURLTTL:      5 * time.Minute,
		PublicRatePerMin:  120,
		CostCurrency:      env("DRIVE_COST_CURRENCY", "USD"),
		MapStyleURL:       env("DRIVE_MAP_STYLE_URL", "https://tiles.openfreemap.org/styles/liberty"),
		MapStyleDarkURL:   env("DRIVE_MAP_STYLE_DARK_URL", "https://tiles.openfreemap.org/styles/dark"),
		GeocoderURL:       env("DRIVE_GEOCODER_URL", "https://nominatim.openstreetmap.org"),
		GeoIPDB:           env("DRIVE_GEOIP_DB", ""),
		ViewersDisabled:   splitList(os.Getenv("DRIVE_VIEWERS_DISABLED")),
		ClientReleaseKeys: os.Getenv("DRIVE_CLIENT_RELEASE_KEYS"),
	}
	var errs []error
	var err error
	if c.CostStorageGBMonth, err = envFloat("DRIVE_COST_STORAGE_GB_MONTH", 0.025); err != nil {
		errs = append(errs, err)
	}
	if c.CostEgressGB, err = envFloat("DRIVE_COST_EGRESS_GB", 0.114); err != nil {
		errs = append(errs, err)
	}
	switch c.Archive = env("DRIVE_ARCHIVE", "off"); c.Archive {
	case "off", "emulated", "s3":
	default:
		errs = append(errs, fmt.Errorf("DRIVE_ARCHIVE must be off, emulated or s3, not %q", c.Archive))
	}
	switch v := env("DRIVE_NOTIFICATIONS", "0"); v {
	case "0", "1":
		c.Notifications = v == "1"
	default:
		errs = append(errs, errors.New("DRIVE_NOTIFICATIONS must be 0 or 1"))
	}
	switch by := env("DRIVE_ARCHIVE_RESTORE_BY", "readers"); by {
	case "readers", "managers":
		c.ArchiveRestoreManagers = by == "managers"
	default:
		errs = append(errs, fmt.Errorf("DRIVE_ARCHIVE_RESTORE_BY must be readers or managers, not %q", by))
	}
	if mins, err := strconv.Atoi(env("DRIVE_DEFERRED_QUIET_MINUTES", "15")); err != nil || mins < 0 || mins > 120 {
		errs = append(errs, errors.New("DRIVE_DEFERRED_QUIET_MINUTES must be a whole number from 0 to 120"))
	} else if mins == 0 {
		c.DeferredQuiet = -1 // none (core: 0 is the default)
	} else {
		c.DeferredQuiet = time.Duration(mins) * time.Minute
	}
	if secs, err := strconv.Atoi(env("DRIVE_ARCHIVE_EMULATED_RESTORE_SECONDS", "30")); err != nil || secs <= 0 {
		errs = append(errs, errors.New("DRIVE_ARCHIVE_EMULATED_RESTORE_SECONDS must be a positive whole number"))
	} else {
		c.ArchiveEmulatedRestore = time.Duration(secs) * time.Second
	}
	var dbErrs []error
	c.Databases, dbErrs = loadDatabases()
	errs = append(errs, dbErrs...)
	var scriptErrs []error
	c.Scripts, scriptErrs = loadScripts()
	errs = append(errs, scriptErrs...)
	c.RerankProbabilities = env("DRIVE_RERANK_SCORES", "probability") == "probability"
	var rerankMS float64
	if rerankMS, err = envFloat("DRIVE_RERANK_TIMEOUT_MS", 1500); err != nil || rerankMS <= 0 {
		errs = append(errs, errors.Join(err, errors.New("DRIVE_RERANK_TIMEOUT_MS must be a positive number")))
	} else {
		c.RerankTimeout = time.Duration(rerankMS * float64(time.Millisecond))
	}
	if c.DatabaseURL == "" && c.DBDriver == "postgres" {
		errs = append(errs, errors.New("DRIVE_DATABASE_URL is required for postgres"))
	}
	if c.DatabaseURL == "" && (c.DBDriver == "sqlite" || c.DBDriver == "libsql") {
		c.DatabaseURL = "file:" + c.DataDir + "/pock-drive.db"
	}
	switch c.DBDriver {
	case "sqlite", "libsql", "postgres":
	default:
		errs = append(errs, fmt.Errorf("DRIVE_DB must be sqlite, libsql or postgres, not %q", c.DBDriver))
	}
	if len(c.Secret) < 32 {
		errs = append(errs, errors.New("DRIVE_SECRET must be at least 32 bytes"))
	}
	switch c.Storage {
	case "disk":
		if c.DataDir == "" {
			errs = append(errs, errors.New("DRIVE_DATA_DIR is required when DRIVE_STORAGE=disk"))
		}
	case "s3":
		if c.S3Bucket == "" {
			errs = append(errs, errors.New("DRIVE_S3_BUCKET is required when DRIVE_STORAGE=s3"))
		}
	default:
		errs = append(errs, fmt.Errorf("DRIVE_STORAGE must be disk or s3, not %q", c.Storage))
	}
	switch c.AuthMode {
	case "local":
	case "dev":
		if c.Env == "production" {
			errs = append(errs, errors.New("DRIVE_AUTH_MODE=dev is refused in production"))
		}
	case "oidc":
		if c.OIDCIssuer == "" || c.OIDCClientID == "" {
			errs = append(errs, errors.New("oidc mode needs DRIVE_OIDC_ISSUER and DRIVE_OIDC_CLIENT_ID"))
		}
	default:
		errs = append(errs, fmt.Errorf("unknown DRIVE_AUTH_MODE %q", c.AuthMode))
	}
	if c.LocalWorker && c.WorkerToken == "" {
		var b [24]byte
		if _, rerr := rand.Read(b[:]); rerr == nil {
			c.WorkerToken = "pock-local-" + hex.EncodeToString(b[:])
		}
	}
	return c, errors.Join(errs...)
}

func envBoolDefault(key string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if v == "" {
		return def
	}
	return v != "0" && v != "false" && v != "no" && v != "off"
}

func envIntDefault(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envFloat(key string, def float64) (float64, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("%s must be a non-negative number", key)
	}
	return f, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(strings.ToLower(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// HostMountConfig configures one live passthrough host directory exposed as a
// top-level folder in the drive (DRIVE_HOST_MOUNTS).
// Syntax: "name=/abs/path[:flag1:flag2],name2=/abs/path2[:flags]"
// Supported flags: public (anonymous read), ro (read-only), rw (default), admin (restricted to admins/grants).
type HostMountConfig struct {
	Name      string
	Path      string
	Public    bool
	ReadOnly  bool
	AdminOnly bool
}

func parseHostMounts(raw string) []HostMountConfig {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []HostMountConfig
	for _, entry := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' }) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, rest, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		rest = strings.TrimSpace(rest)
		if name == "" || rest == "" {
			continue
		}
		parts := strings.Split(rest, ":")
		dir := strings.TrimSpace(parts[0])
		if dir == "" {
			continue
		}
		m := HostMountConfig{Name: name, Path: dir}
		for _, fl := range parts[1:] {
			switch strings.ToLower(strings.TrimSpace(fl)) {
			case "public", "pub", "public_ro", "guest":
				m.Public = true
			case "ro", "readonly", "read-only":
				m.ReadOnly = true
			case "rw", "readwrite":
				m.ReadOnly = false
			case "admin", "private", "restricted":
				m.AdminOnly = true
			}
		}
		out = append(out, m)
	}
	return out
}


// EffectiveWebURL returns the public web origin where the web UI and /s/* share links resolve.
// When ServeWeb is false (API-only / headless mode), only an explicitly configured WebURL
// (e.g. a Cloudflare edge deployment) is returned; empty means no web domain is available.
func (c Config) EffectiveWebURL() string {
	if c.WebURL != "" {
		return c.WebURL
	}
	if c.ServeWeb {
		return c.PublicURL
	}
	return ""
}

func envOptBool(key string) *bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return nil
	}
	b := v == "1" || v == "true" || v == "yes" || v == "on"
	return &b
}
