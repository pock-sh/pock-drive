//go:build js && wasm

// Command drive-api-wasm runs the full Pock Drive HTTP API server inside a
// browser Service Worker / Web Worker using sql.js (SQLite WASM) + IndexedDB.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/url"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall/js"
	"time"

	"github.com/google/uuid"
	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/blob"
	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/db"
	"github.com/pock-sh/pock-drive/api/internal/embed"
	"github.com/pock-sh/pock-drive/api/internal/geocode"
	"github.com/pock-sh/pock-drive/api/internal/httpapi"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
	"github.com/pock-sh/pock-drive/api/internal/rerank"
	"github.com/pock-sh/pock-drive/api/migrations"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	if err := boot(log); err != nil {
		log.Error("drive-api-wasm boot failed", "err", err)
		if cb := js.Global().Get("__pockDriveError"); !cb.IsUndefined() && !cb.IsNull() {
			cb.Invoke(err.Error())
		}
		return
	}

	// Keep the Go WASM runtime alive to serve incoming Service Worker requests.
	select {}
}

func boot(log *slog.Logger) error {
	ctx := context.Background()

	origin := "http://localhost"
	if v := js.Global().Get("__pockOrigin"); v.Type() == js.TypeString && v.String() != "" {
		origin = strings.TrimRight(v.String(), "/")
	}

	// Deterministic 32-byte secret derived per origin so signed blob/session
	// tokens remain valid across Service Worker restarts.
	secSum := sha256.Sum256([]byte("pock-drive-browser-wasm-secret-v1:" + origin))
	secret := secSum[:]

	pool, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		return fmt.Errorf("open sqlite: %w", err)
	}
	if err := db.Migrate(ctx, pool, migrations.FS); err != nil {
		return fmt.Errorf("migrate sqlite: %w", err)
	}

	store := blob.NewMem(blob.MemOptions{
		PublicURL: origin,
		Secret:    secret,
		OnPut: func(key string, data []byte) {
			cb := js.Global().Get("__pockBlobPut")
			if cb.IsUndefined() || cb.IsNull() {
				return
			}
			ua := js.Global().Get("Uint8Array").New(len(data))
			js.CopyBytesToJS(ua, data)
			cb.Invoke(key, ua)
		},
		OnDelete: func(key string) {
			cb := js.Global().Get("__pockBlobDelete")
			if cb.IsUndefined() || cb.IsNull() {
				return
			}
			cb.Invoke(key)
		},
	})

	// Hydrate persisted blobs from IndexedDB.
	if initBlobs := js.Global().Get("__pockInitialBlobs"); !initBlobs.IsUndefined() && !initBlobs.IsNull() {
		n := initBlobs.Length()
		for i := 0; i < n; i++ {
			entry := initBlobs.Index(i)
			k := entry.Get("key").String()
			dataJS := entry.Get("data")
			buf := make([]byte, dataJS.Get("byteLength").Int())
			js.CopyBytesToGo(buf, dataJS)
			store.Seed(k, buf)
		}
	}

	cfg := config.Config{
		Env:                "local",
		Listen:             ":0",
		PublicURL:          origin,
		BrandName:          "Pock Drive",
		MCPName:            "pock-drive",
		DAVRealm:           "Pock Drive",
		DBDriver:           "sqlite",
		DatabaseURL:        ":memory:",
		Secret:             secret,
		Storage:            "disk",
		AuthMode:           "local",
		SessionLifetime:    30 * 24 * time.Hour,
		SignedURLTTL:       15 * time.Minute,
		PublicRatePerMin:   600,
		CostCurrency:       "USD",
		CostStorageGBMonth: 0.025,
		CostEgressGB:       0.114,
		GeocoderURL:        "off",
		Archive:            "off",
	}

	m := metrics.New()
	svc := &core.Service{
		DB:        pool,
		Blob:      store,
		Embed:     embed.New("", "", ""),
		Rerank:    rerank.New("", "", "", time.Second),
		Log:       log,
		PublicURL: cfg.PublicURL,
		Secret:    cfg.Secret,
		URLTTL:    cfg.SignedURLTTL,
		Hooks:     core.Hooks{OnEvent: m.OnEvent},
		Costs:     core.CostRates{Currency: cfg.CostCurrency, StorageGBMonth: cfg.CostStorageGBMonth, EgressGB: cfg.CostEgressGB},
	}

	root, err := svc.EnsureRoot(ctx)
	if err != nil {
		return fmt.Errorf("ensure root: %w", err)
	}

	// Bootstrap default local admin + starter workspace only on a brand-new DB.
	var userCount int64
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&userCount)
	if userCount == 0 {
		hash, err := auth.HashPassword("pockdrive")
		if err != nil {
			return fmt.Errorf("hash bootstrap password: %w", err)
		}
		admin, err := svc.UpsertLocalUser(ctx, "admin", "admin@pock.local", "Admin", "admin", hash)
		if err != nil {
			return fmt.Errorf("bootstrap admin: %w", err)
		}
		seedStarterWorkspace(ctx, svc, store, admin, root)
	}

	loc := auth.NewLocal(pool)
	srv := &httpapi.Server{
		S:            svc,
		Cfg:          cfg,
		Log:          log,
		Metrics:      m,
		Hub:          httpapi.NewHub(svc, log),
		Stopping:     make(chan struct{}),
		Geocoder:     geocode.New("off", "pock-drive-wasm/1"),
		Decider:      loc,
		Granter:      loc,
		DatabasesOff: "disabled: browser wasm",
		ScriptsOff:   "disabled: browser wasm",
	}
	router := srv.Router()

	handleFn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		reqObj := args[0]
		method := reqObj.Get("method").String()
		rawURL := reqObj.Get("url").String()

		var bodyBytes []byte
		bodyVal := reqObj.Get("body")
		if !bodyVal.IsUndefined() && !bodyVal.IsNull() {
			n := bodyVal.Get("byteLength").Int()
			if n > 0 {
				bodyBytes = make([]byte, n)
				js.CopyBytesToGo(bodyBytes, bodyVal)
			}
		}

		headers := http.Header{}
		hdrVal := reqObj.Get("headers")
		if !hdrVal.IsUndefined() && !hdrVal.IsNull() {
			n := hdrVal.Length()
			for i := 0; i < n; i++ {
				pair := hdrVal.Index(i)
				headers.Add(pair.Index(0).String(), pair.Index(1).String())
			}
		}

		promiseCtor := js.Global().Get("Promise")
		var executor js.Func
		executor = js.FuncOf(func(_ js.Value, pArgs []js.Value) any {
			resolve := pArgs[0]
			reject := pArgs[1]
			go func() {
				defer executor.Release()
				defer func() {
					if r := recover(); r != nil {
						reject.Invoke(fmt.Sprintf("drive-api-wasm panic: %v", r))
					}
				}()

				var bodyReader io.Reader
				if len(bodyBytes) > 0 {
					bodyReader = bytes.NewReader(bodyBytes)
				}
				httpReq, err := http.NewRequest(method, rawURL, bodyReader)
				if err != nil {
					reject.Invoke(err.Error())
					return
				}
				httpReq.Header = headers
				httpReq.RemoteAddr = "127.0.0.1:0"
				if len(bodyBytes) > 0 {
					httpReq.ContentLength = int64(len(bodyBytes))
				}

				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httpReq)
				res := rec.Result()
				respBody, _ := io.ReadAll(res.Body)
				_ = res.Body.Close()

				// Pack headers as [[k, v], ...] preserving multiple Set-Cookie headers.
				hdrArr := js.Global().Get("Array").New()
				for k, vals := range res.Header {
					for _, v := range vals {
						pair := js.Global().Get("Array").New(2)
						pair.SetIndex(0, k)
						pair.SetIndex(1, v)
						hdrArr.Call("push", pair)
					}
				}

				outBody := js.Global().Get("Uint8Array").New(len(respBody))
				if len(respBody) > 0 {
					js.CopyBytesToJS(outBody, respBody)
				}

				outObj := js.Global().Get("Object").New()
				outObj.Set("status", res.StatusCode)
				outObj.Set("headers", hdrArr)
				outObj.Set("body", outBody)
				resolve.Invoke(outObj)
			}()
			return nil
		})
		return promiseCtor.New(executor)
	})

	js.Global().Set("__pockDriveHandle", handleFn)
	if cb := js.Global().Get("__pockDriveReady"); !cb.IsUndefined() && !cb.IsNull() {
		cb.Invoke()
	}
	return nil
}

func seedStarterWorkspace(ctx context.Context, svc *core.Service, store *blob.MemStore, admin *core.User, rootID uuid.UUID) {
	actor := core.Actor{User: admin, Channel: "system"}
	projects, err := svc.CreateFolder(ctx, actor, rootID, "Projects", "rename")
	if err == nil {
		_, _ = svc.CreateFolder(ctx, actor, projects.ID, "Tower Alpha", "rename")
		_, _ = svc.CreateFolder(ctx, actor, projects.ID, "Design System", "rename")
		_ = svc.Pin(ctx, actor, projects.ID)
	}
	lib, err := svc.CreateFolder(ctx, actor, rootID, "3D Library", "rename")
	if err == nil {
		_, _ = svc.CreateFolder(ctx, actor, lib.ID, "USDZ Assets", "rename")
	}

	// Seed a real downloadable welcome markdown file so previews & downloads work right away.
	content := []byte("# Welcome to Pock Drive (In-Browser WASM Server)\n\n" +
		"This entire Pock Drive instance — Go `chi` API server, Argon2id auth, SQLite WASM (`sql.js`),\n" +
		"HMAC-signed blob storage, and the Rust GPUI WebGPU UI — is running 100% inside your browser tab.\n\n" +
		"- **Credentials:** `admin` / `pockdrive`\n" +
		"- **Persistence:** Stored locally in IndexedDB across reloads.\n" +
		"- **Try:** Create folders, drag-and-drop files, download, search, tag, share links, and inspect Admin charts.\n")
	if ticket, err := svc.StartUpload(ctx, actor, core.UploadIn{
		ParentID: rootID,
		Name:     "Welcome_to_Pock_Drive.md",
		Size:     int64(len(content)),
		Mime:     "text/markdown",
		Conflict: "rename",
	}); err == nil {
		if u, err := url.Parse(ticket.URL); err == nil {
			if key := u.Query().Get("key"); key != "" {
				if err := store.PutSmall(ctx, key, "text/markdown", content); err == nil {
					_, _ = svc.CompleteUpload(ctx, actor, ticket.UploadID, nil)
				}
			}
		}
	}
}
