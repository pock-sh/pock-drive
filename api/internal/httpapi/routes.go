package httpapi

import (
	"context"
	"io"
	"mime"
	"io/fs"
	"net/http"

	"github.com/pock-sh/pock-drive/api/internal/updater"
	"net/url"
	"path"
	"github.com/pock-sh/pock-drive/api/internal/webembed"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

func (h *Server) Router() http.Handler {
	h.limiter = newLimiter(h.Cfg.PublicRatePerMin, time.Minute)
	h.dbRoutes = nil // recorded again below (dbRoute)
	r := chi.NewRouter()
	r.Use(h.corsMiddleware)
	r.Use(h.observe)
	r.Use(h.trackInFlight)

	if sh, ok := h.S.Blob.(blob.SignedHandler); ok {
		r.Handle("/_blob/*", sh.HTTPHandler())
	}
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]bool{"ok": true}) })
	r.Get("/readyz", h.ready)
	r.Handle("/metrics", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if ip != "127.0.0.1" && ip != "::1" && ip != "localhost" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h.Metrics.Handler().ServeHTTP(w, r)
	}))

	r.Get("/.well-known/pock-server.json", h.wellKnownServerDoc)
	r.Get("/api/v1/config", h.config)
	r.Get("/api/v1/auth/providers", h.authProviders)
	r.With(h.rateLimit).Post("/api/v1/auth/accept-invite", h.acceptUserInvite)
	r.With(h.rateLimit).Post("/api/v1/federation/register-peer", h.registerPeerInbound)
	r.With(h.rateLimit).Post("/api/v1/federation/challenge", h.federationChallenge)
	r.With(h.rateLimit).Post("/api/v1/federation/exchange", h.federationExchange)
	r.With(h.rateLimit).Get("/api/v1/auth/invites/{code}", h.inspectUserInvite)
	r.With(h.rateLimit).Get("/api/v1/p2p/join/{code}", h.joinP2PSession)
	r.With(h.rateLimit).Get("/api/public/p2p/ws/{room}", h.publicP2PRelayWS)
	r.With(h.rateLimit).Post("/api/v1/p2p/join/{code}/signal", h.signalP2PByCode)
	r.Put("/api/v1/federation/backup-receive", h.receivePeerBackup)
	r.Get("/api/v1/federation/backup-list", h.listPeerBackupsS2S)
	r.Get("/api/v1/federation/backup-fetch", h.fetchPeerBackupS2S)
	r.With(h.rateLimit).Post("/api/v1/federation/p2p-notify", h.receivePeerP2PNotifyS2S)
	r.With(h.rateLimit).Post("/api/v1/auth/passkeys/login/begin", h.passkeyLoginBegin)
	r.With(h.rateLimit).Post("/api/v1/auth/passkeys/login/finish", h.passkeyLoginFinish)
	r.Get("/auth/desktop-handoff", h.desktopAuthHandoff)
	r.Get("/auth/login", h.login)
	r.With(h.rateLimit).Post("/auth/login", h.localLogin)
	r.Get("/auth/callback", h.callback)
	if h.Cfg.AuthMode == "dev" {
		r.Get("/api/v1/dev/users", h.devUsers)
		r.Post("/api/v1/dev/login", h.devLogin)
	}
	r.Post("/api/v1/logout", h.logout)


	r.With(h.rateLimit).Get("/api/oembed", h.oembed)
	r.Route("/api/public/links/{token}", func(r chi.Router) {
		r.Use(h.rateLimit)
		r.Get("/", h.publicLink)
		r.Post("/unlock", h.publicUnlock)
		r.Get("/children", h.publicChildren)
		r.Get("/search", h.publicSearch)
		r.Get("/content", h.publicContent)
		r.Get("/download", h.publicDownload)
		r.Head("/download", h.publicDownload)
		r.Get("/thumbnail", h.publicThumbnail)
		r.Get("/card.jpg", h.publicCard)
		r.Get("/zip", h.publicZip)
		r.Head("/zip", h.publicZip)
		r.Post("/uploads", h.publicUploadStart)
		r.Get("/uploads/{id}", h.publicUploadState)
		r.Post("/uploads/{id}/parts", h.publicUploadParts)
		r.Post("/uploads/{id}/complete", h.publicUploadComplete)
		r.Delete("/uploads/{id}", h.publicUploadAbort)
		r.Post("/sessions/{id}/finish", h.publicUploadSessionFinish) // notifications.go
	})

	r.Put("/api/worker/v1/plugin-uploads/{id}", h.workerPluginUpload)
	r.Route("/api/worker/v1", h.workerRoutes)
	r.Route("/api/client/v1", h.clientReleaseRoutes) // clientreleases.go: public

	r.Route("/api/mount/v1", func(r chi.Router) {
		r.Post("/link", h.linkStart)
		r.Post("/link/token", h.linkToken)
		r.Group(func(r chi.Router) {
			r.Use(h.authenticate("mount"), requireMountToken) // GETs, plus heartbeats from read-only devices too
			r.Get("/bootstrap", h.mountBootstrap)
			r.Get("/manifest", h.mountManifest)
			r.Get("/nodes/{id}/content", h.mountContent)
			r.Head("/nodes/{id}/content", h.mountContent)
			r.Get("/generated/{id}", h.mountGenerated)
			r.Get("/publication/{id}", h.mountPublication)
			r.Post("/heartbeat", h.mountHeartbeat)
		})
	})

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(h.authenticate("web"), readOnlyTokens)
		r.Get("/me", h.me)
		r.Post("/me/password", h.changePassword)
		r.Get("/stream", h.stream)
		r.Get("/changes", h.changes)                    // changes.go
		r.Get("/client-releases", h.listClientReleases) // clientreleases.go: admins and publish_client_releases
		r.Post("/client-releases", h.publishClientRelease)
		r.Post("/client-releases/artifacts", h.startReleaseArtifact)
		r.Post("/client-releases/{channel}/current", h.setReleaseChannel)

		r.Get("/nodes/{id}", h.getNode)
		r.Post("/nodes/{id}/seal", h.setSeal(true))
		r.Delete("/nodes/{id}/seal", h.setSeal(false))
		r.Patch("/nodes/{id}", h.updateNode)
		r.Delete("/nodes/{id}", h.trashNode)
		r.Get("/nodes/{id}/children", h.children)
		r.Post("/nodes/{id}/folders", h.createFolder)
		r.Post("/nodes/{id}/shortcuts", h.createShortcut)
		r.Get("/nodes/{id}/shortcuts", h.shortcutsTo)
		r.Put("/nodes/{id}/target", h.retargetShortcut)
		r.Post("/nodes/{id}/copy", h.copyNode)
		r.Get("/copy-requests/{key}", h.copyRequestState)
		r.Get("/nodes/{id}/archive-policy", h.archivePolicy)
		r.Put("/nodes/{id}/archive-policy", h.setArchivePolicy)
		r.Get("/nodes/{id}/archive", h.archiveSummary)
		r.Post("/nodes/{id}/archive", h.archiveNow)
		r.Post("/nodes/{id}/archive/restore", h.archiveRestore)
		r.Delete("/nodes/{id}/archive", h.archiveMoveBack)
		r.Get("/nodes/{id}/cover", h.cover)
		r.Put("/nodes/{id}/cover", h.setCover)
		r.Delete("/nodes/{id}/cover", h.removeCover)
		r.Put("/nodes/{id}/geo", h.setGeo)
		r.Delete("/nodes/{id}/geo", h.clearGeo)
		r.Get("/nodes/{id}/places", h.places)
		r.Get("/geocode", h.geocode)
		r.Put("/nodes/{id}/auto-thumbnail", h.setAutoThumbnail)
		r.Post("/nodes/{id}/restore", h.restoreNode)
		r.Get("/nodes/{id}/content", h.content)
		r.Head("/nodes/{id}/content", h.download)
		r.Get("/nodes/{id}/download", h.download)
		r.Head("/nodes/{id}/download", h.download)
		r.Get("/nodes/{id}/thumbnail", h.thumbnail)
		r.Post("/nodes/{id}/warm-thumbnails", h.warmFolderThumbnails)
		r.Get("/nodes/{id}/derivatives", h.derivatives)
		r.Post("/nodes/{id}/process", h.processNow) // derivatives.go: deferred processing, now
		r.Get("/nodes/{id}/derivatives/{kind}", h.derivative)
		r.Get("/nodes/{id}/versions", h.versions)
		r.Post("/nodes/{id}/versions/{version_id}/restore", h.restoreVersion)
		r.Get("/nodes/{id}/zip", h.zipNode)
		r.Head("/nodes/{id}/zip", h.zipNode)
		r.Get("/zip", h.zipMany)
		r.Head("/zip", h.zipMany)
		r.Get("/nodes/{id}/text", h.text)
		r.Get("/nodes/{id}/activity", h.activity)
		r.Get("/nodes/{id}/tags", h.nodeTags)
		r.Post("/nodes/{id}/tags", h.tagNode)
		r.Post("/tags/apply", h.applyTags)
		r.Get("/tags", h.tagVocabulary)
		r.Get("/tags/values", h.tagValues)
		r.Get("/tags/facets", h.tagFacets)
		r.Get("/nodes/{id}/tag-suggestions", h.tagSuggestions)
		r.Get("/tag-rules", h.tagRules)
		r.Get("/nodes/{id}/access", h.access)
		r.Post("/nodes/{id}/grants", h.setGrant)
		r.Get("/nodes/{id}/links", h.listLinks)
		r.Post("/nodes/{id}/links", h.createLink)
		r.Get("/nodes/{id}/share-activity", h.shareActivity)
		r.Get("/nodes/{id}/webhooks", h.listWebhooks)
		r.Post("/nodes/{id}/webhooks", h.createWebhook)
		h.databaseRoutes(r) // databases.go (404 unless DRIVE_DATABASES=1)
		h.scriptRoutes(r)   // scripts.go (404 unless DRIVE_SCRIPTS=1)

		h.notificationRoutes(r) // notifications.go (404 unless DRIVE_NOTIFICATIONS=1)

		r.Get("/trash", h.trash)
		r.Delete("/trash/{id}", h.purge)
		r.Get("/shared", h.shared)
		r.Get("/recent", h.recent)
		r.Get("/photos", h.photosTimeline)
		r.Get("/storage/insights", h.storageInsights)
		r.Post("/storage/dedupe", h.storageDedupe)
		r.Get("/resolve", h.resolve)
		r.Post("/index-states", h.indexStates)
		r.Get("/files/{folder}/*", h.fileByPath)
		r.Get("/files/n/{folder}/*", h.fileByPath)
		r.Get("/search", h.search)
		r.Get("/clusters/map", h.clusterMap)
		r.Get("/extensions", h.extensionsOverview)
		r.Patch("/extensions/{id}", h.updateExtensionConfig)
		r.Get("/extensions/runs", h.listEnrichmentRuns)
		r.Post("/extensions/runs", h.startEnrichmentRun)
		r.Get("/nodes/{id}/enrichment", h.getNodeEnrichment)
		r.Post("/nodes/{id}/enrich", h.enrichNodeNow)
		r.Get("/nodes/{id}/similar", h.similarNodes)
		r.Get("/entities", h.listEntities)
		r.Patch("/entities/{id}", h.renameEntity)
		r.Get("/entities/{id}/crop", h.entityCrop)
		r.Get("/music/tracks", h.listMusicTracks)
		r.Get("/federation", h.federationOverview)
		r.Patch("/federation/server", h.updateServerIdentity)
		r.Patch("/federation/mail", h.updateMailProvider)
		r.Post("/federation/mail/test", h.testMailProvider)
		r.Post("/auth/invites", h.createUserInvite)
		r.Post("/federation/assert", h.federationAssert)
		r.Post("/federation/device-cert", h.federationDeviceCert)
		r.Post("/peers/invite", h.createPeerInvite)
		r.Post("/peers/connect", h.connectPeerServer)
		r.Patch("/peers/{server_id}", h.updatePeerServer)
		r.Delete("/peers/{server_id}", h.deletePeerServer)
		r.Post("/peers/{server_id}/grants", h.createPeerGrant)
		r.Delete("/peers/grants/{id}", h.deletePeerGrant)
		r.Post("/backups", h.createMutualBackup)
		r.Post("/backups/{id}/run", h.runMutualBackup)
		r.Post("/backups/{id}/verify", h.verifyMutualBackup)
		r.Post("/backups/{id}/restore", h.restoreMutualBackup)
		r.Patch("/backups/{id}/schedule", h.updateMutualBackupSchedule)
		r.Get("/extensions/queue", h.extensionQueueStatus)
		r.Post("/extensions/auto-index", h.setAutoIndexConfig)
		r.Get("/vaults", h.listVaultFolders)
		r.Get("/nodes/{id}/vault", h.getVaultFolder)
		r.Post("/nodes/{id}/vault", h.enableVaultFolder)
		r.Delete("/nodes/{id}/vault", h.deleteVaultFolder)
		r.Get("/auth/passkeys", h.listPasskeys)
		r.Post("/auth/passkeys/register/begin", h.passkeyRegisterBegin)
		r.Post("/auth/passkeys/register/finish", h.passkeyRegisterFinish)
		r.Delete("/auth/passkeys/{id}", h.deletePasskey)
		r.Post("/p2p/notify-peer", h.notifyPeerP2PDrop)
		r.Get("/federation/inbox", h.listFederatedInbox)
		r.Post("/federation/inbox/{id}/read", h.markFederatedInboxRead)
		r.Post("/mount/token", h.issueDesktopMountToken)
		r.Post("/p2p/sessions", h.createP2PSession)
		r.Get("/p2p/sessions/{id}", h.getP2PSession)
		r.Post("/p2p/sessions/{id}/signal", h.signalP2PSession)
		r.Post("/p2p/nearby/heartbeat", h.p2pNearbyHeartbeat)
		r.Post("/p2p/nearby/offer", h.p2pNearbyOffer)
		r.Post("/p2p/nearby/dismiss", h.p2pNearbyDismiss)
		r.Put("/p2p/relay/{id}", h.p2pRelayUpload)
		r.Get("/p2p/relay/{id}", h.p2pRelayDownload)
		h.searchRoutes(r) // search_extras.go: click log
		r.Get("/saved-searches", h.listSavedSearches)
		r.Post("/saved-searches", h.createSavedSearch)
		r.Put("/saved-searches/pins", h.reorderSavedPins)
		r.Get("/saved-searches/{id}", h.getSavedSearch)
		r.Patch("/saved-searches/{id}", h.updateSavedSearch)
		r.Delete("/saved-searches/{id}", h.deleteSavedSearch)
		r.Get("/saved-searches/{id}/results", h.runSavedSearch)
		r.Put("/saved-searches/{id}/pin", h.pinSavedSearch(true))
		r.Delete("/saved-searches/{id}/pin", h.pinSavedSearch(false))
		r.Get("/duplicates", h.duplicates)
		r.Get("/nodes/{id}/duplicates", h.duplicatesOf)
		r.Get("/nodes/{id}/passages", h.passages)


		r.Get("/pins", h.listPins)
		r.Put("/pins", h.reorderPins)
		r.Put("/pins/{id}", h.pin)
		r.Delete("/pins/{id}", h.unpin)
		r.Delete("/pins", h.dropHiddenPins)
		h.pluginRoutes(r)
		r.Get("/me/visits", h.listVisits)
		r.Post("/me/visits", h.recordVisit)
		r.Delete("/me/visits", h.forgetVisits)
		r.Put("/me/visits/pause", h.pauseVisits(true))
		r.Delete("/me/visits/pause", h.pauseVisits(false))
		r.Get("/activity/live", h.liveActivity)

		r.Get("/devices", h.listDevices)
		r.Delete("/devices/{id}", h.revokeDevice)
		r.Get("/device-links/{code}", h.linkInfo)
		r.Post("/device-links/{code}/approve", h.linkDecide(true))
		r.Post("/device-links/{code}/deny", h.linkDecide(false))

		r.Get("/uploads", h.pendingUploads)
		r.Post("/uploads", h.startUpload)
		r.Post("/uploads/check", h.checkUploads)
		r.Get("/uploads/{id}", h.uploadState)
		r.Post("/uploads/{id}/parts", h.uploadParts)
		r.Post("/uploads/{id}/complete", h.completeUpload)
		r.Delete("/uploads/{id}", h.abortUpload)

		r.Delete("/grants/{id}", h.revokeGrant)
		r.Get("/principals", h.principals)
		r.Delete("/links/{id}", h.revokeLink)
		r.Patch("/links/{id}", h.updateLink)

		r.Get("/tokens", h.listTokens)
		r.Post("/tokens", h.createToken)
		r.Delete("/tokens/{id}", h.revokeToken)
		r.Delete("/webhooks/{id}", h.deleteWebhook)
		r.Get("/webhooks/{id}/deliveries", h.deliveries)

		r.With(refuseMountWrites).Route("/transforms", h.transformRoutes) // admins and manage_transforms (transforms.go); the drive app only reads

		r.Get("/system/update", h.systemUpdateCheck)
		r.Post("/system/update", h.systemUpdateApply)
		r.Put("/system/update/config", h.systemUpdateConfig)
		r.Route("/admin", func(r chi.Router) {
			r.Get("/users", h.adminUsers)
			r.Patch("/users/{id}", h.adminUpdateUser)
			r.Post("/users/{id}/revoke", h.adminRevoke)
			r.Post("/users/{id}/password", h.adminSetPassword)
			r.Post("/users/{id}/disabled", h.adminSetUserDisabled)
			r.Delete("/users/{id}", h.adminDeleteUser)
			r.Get("/access", h.adminAccess)
			r.Get("/devices", h.adminDevices)
			r.Post("/invites", h.adminInvite)
			r.Get("/services", h.adminServices)
			r.Post("/services", h.adminCreateService)
			r.Get("/services/{id}", h.adminService)
			r.Patch("/services/{id}", h.adminUpdateService)
			r.Get("/services/{id}/tokens", h.adminServiceTokens)
			r.Post("/services/{id}/tokens", h.adminCreateServiceToken)
			r.Delete("/services/{id}/tokens/{token_id}", h.adminRevokeServiceToken)
			r.Get("/managed-folders", h.adminManagedFolders)
			r.Get("/groups", h.adminGroups)
			r.Post("/groups", h.adminCreateGroup)
			r.Patch("/groups/{id}", h.adminRenameGroup)
			r.Delete("/groups/{id}", h.adminDeleteGroup)
			r.Get("/groups/{id}/members", h.adminGroupMembers)
			r.Post("/groups/{id}/members", h.adminAddMember)
			r.Delete("/groups/{id}/members/{user_id}", h.adminRemoveMember)
			r.Put("/tag-rules", h.adminPutTagRule)
			r.Delete("/tag-rules", h.adminDeleteTagRule)
			r.Post("/tags/rename", h.adminRenameTags)
			r.Post("/tags/delete", h.adminDeleteTags)
			r.Get("/events", h.adminEvents)
			h.adminDatabaseRoutes(r) // databases.go
			h.adminScriptRoutes(r)   // scripts.go
			r.Get("/share-activity", h.adminShareActivity)
			r.Get("/backups", h.adminListBackups)
			r.Post("/backups/config", h.adminUpdateBackupConfig)
			r.Post("/backups/run", h.adminRunBackup)
			r.Get("/stats", h.adminStats)
			r.Get("/overview", h.adminOverview)
			r.Put("/branding", h.adminUpdateBranding)
			h.adminWorkerRoutes(r)
			h.governanceRoutes(r) // holds, policies, incidents, reviews, storage (governance.go)
		})
	})

	r.Route("/p/{binding_id}", func(r chi.Router) {
		r.Use(h.authenticate("web"), readOnlyTokens)
		r.HandleFunc("/", h.dispatchPluginWebRoute)
		r.HandleFunc("/*", h.dispatchPluginWebRoute)
	})

	if h.MCP != nil {
		// bearer-only; see VerifyToken. A tool call (a POST) holds its
		// database slots until its response is written, as the API does.
		h.mcpRoute(r) // databases.go
	}
	dav := h.davHandler() // Basic auth with a personal token; docs/api.md "WebDAV"
	r.Handle("/dav", dav)
	r.Handle("/dav/*", dav)
	if !h.Cfg.ServeWeb {
		// Headless / API-only mode: built-in web UI and /s/* share pages are disabled on this server.
		// Edge frontends (e.g. Cloudflare Pages/Workers) still talk to /api/*, /api/public/*, /_blob/*, and /dav/*.
		r.NotFound(func(w http.ResponseWriter, r *http.Request) {
			resp := map[string]any{
				"error":       "web_disabled",
				"message":     "Web UI is disabled on this server (DRIVE_SERVE_WEB=false). Connect with a Pock Drive desktop client or an edge web frontend.",
				"web_enabled": false,
			}
			if h.Cfg.WebURL != "" {
				resp["web_url"] = h.Cfg.WebURL
			}
			writeJSON(w, http.StatusNotFound, resp)
		})
	} else if h.Cfg.WebDir != "" {
		r.NotFound(h.spa(h.Cfg.WebDir))
	} else if webembed.FS != nil {
		fsh := http.FileServer(http.FS(webembed.FS))
		r.NotFound(func(w http.ResponseWriter, r *http.Request) {
			clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
			if clean != "" {
				if _, err := fs.Stat(webembed.FS, clean); err == nil {
					fsh.ServeHTTP(w, r)
					return
				}
			}
			if b, err := fs.ReadFile(webembed.FS, "index.html"); err == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(b)
				return
			}
			http.NotFound(w, r)
		})
	}
	return r
}

func (h *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if h.Draining != nil && h.Draining() {
		// Stopping (a rolling deploy): send new requests elsewhere.
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "draining"})
		return
	}
	checks := map[string]string{"db": "ok", "s3": "ok"}
	status := http.StatusOK
	if err := h.S.DB.Ping(ctx); err != nil {
		checks["db"], status = "unreachable", http.StatusServiceUnavailable
	}
	if err := h.S.Blob.Ping(ctx); err != nil {
		checks["s3"], status = "unreachable", http.StatusServiceUnavailable
	}
	writeJSON(w, status, checks)
}

func (h *Server) config(w http.ResponseWriter, r *http.Request) {
	brandName := h.brandName()
	brandMap := map[string]string{"name": brandName, "url": h.Cfg.BrandURL, "mcp_name": h.mcpName()}
	var defaultTheme any
	if wb, err := h.S.GetWorkspaceBranding(r.Context()); err == nil && wb != nil {
		if wb.Name != "" {
			brandMap["name"] = wb.Name
		}
		if wb.Tagline != "" {
			brandMap["tagline"] = wb.Tagline
		}
		if wb.LogoURL != "" {
			brandMap["logo_url"] = wb.LogoURL
		}
		if len(wb.DefaultTheme) > 0 {
			defaultTheme = wb.DefaultTheme
		}
	}
	out := map[string]any{"version": updater.NormalizeVersion(updater.Version), "auto_update": (h.Updater != nil && h.Updater.Config().Enabled) || h.Cfg.AutoUpdate, "auth_mode": h.Cfg.AuthMode, "oidc": h.OIDC != nil, "public_base_url": h.Cfg.PublicURL, "embedder": h.S.Embed.Enabled(),
		"brand": brandMap,
		"map": map[string]any{"style": h.Cfg.MapStyleURL, "style_dark": h.Cfg.MapStyleDarkURL, "address_search": h.Geocoder.Enabled()}}
	if defaultTheme != nil {
		out["default_theme"] = defaultTheme
	}
	if h.Cfg.Archive != "" && h.Cfg.Archive != "off" {
		out["archive"] = true
	}
	out["scripts"] = h.S.Scripts != nil
	if pm := h.S.PublicMountNames(); len(pm) > 0 {
		out["public_mounts"] = pm
	} // DRIVE_SCRIPTS (scripts.go)
	if h.S.Scripts == nil && h.ScriptsOff != "" {
		out["scripts_off"] = h.ScriptsOff // the short reason only, as databases_off
	}
	// Scripting v2 (spec §6.5): hooks and schedules, off by default.
	out["scripts_automation"] = h.S.AutomationOn()
	if h.S.Scripts != nil {
		// The release switches (scripts_parts.go): which parts past a
		// click are on, so the web app can say which are off.
		out["scripts_parts"] = h.S.ScriptPartsOn()
	}
	if h.S.Scripts != nil && !h.S.AutomationOn() && h.S.Scripts.Automation.Off != "" && h.S.Scripts.Automation.Off != "off" {
		out["scripts_automation_off"] = h.S.Scripts.Automation.Off
	}
	if h.S.Notifications {
		out["notifications"] = true
	}
	if h.S.Databases != nil {
		out["databases"] = map[string]any{"max_bytes": h.S.Databases.Limits.MaxBytes}
	} else if h.DatabasesOff != "" {
		// Switched on but refused to start: the short reason only (which
		// sandbox layer the runtime lacks), no paths or errors.
		out["databases_off"] = h.DatabasesOff
	}
	if len(h.Cfg.ViewersDisabled) > 0 {
		out["viewers_disabled"] = h.Cfg.ViewersDisabled
	}
	primaryHost := ""
	rootDomain := ""
	effWeb := h.Cfg.EffectiveWebURL()
	out["web_enabled"] = h.Cfg.ServeWeb
	out["web_url"] = effWeb
	out["web_domain_available"] = effWeb != ""
	domSource := effWeb
	if domSource == "" {
		domSource = h.Cfg.PublicURL
	}
	if u, err := url.Parse(domSource); err == nil && u.Hostname() != "" {
		primaryHost = strings.ToLower(u.Hostname())
		parts := strings.Split(primaryHost, ".")
		if len(parts) >= 2 {
			rootDomain = strings.Join(parts[len(parts)-2:], ".")
		}
	}
	if rootDomain != "" {
		out["share_base_domain"] = rootDomain
	}
	reqHost := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Host")))
	if i := strings.IndexByte(reqHost, ','); i >= 0 {
		reqHost = strings.TrimSpace(reqHost[:i])
	}
	if reqHost == "" {
		reqHost = strings.ToLower(strings.TrimSpace(r.Host))
	}
	if idx := strings.IndexByte(reqHost, ':'); idx >= 0 {
		reqHost = reqHost[:idx]
	}
	if reqHost != "" && reqHost != primaryHost && reqHost != "localhost" && reqHost != "127.0.0.1" {
		if tok, ok := h.S.ResolveHostShareToken(r.Context(), reqHost, rootDomain); ok {
			out["host_share_token"] = tok
		}
	}
	writeJSON(w, 200, out)
}

// spa serves the built web app, falling back to index.html for client routes
// (with a share link's preview card in it for /s/ and /embed/ paths).
func (h *Server) spa(dir string) http.HandlerFunc {
	fs := http.FileServer(http.Dir(dir))
	return func(w http.ResponseWriter, r *http.Request) {
		if davRootProbe(w, r) {
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/") || strings.HasPrefix(r.URL.Path, "/_blob/") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "not found"})
			return
		}
		p := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				// A build file that's gone (a page from before a deploy asking
				// for its old chunk): say so, not index.html as JavaScript.
				w.Header().Set("Cache-Control", "no-store")
				http.NotFound(w, r)
				return
			}
			h.sharePage(w, r, spaIndex(dir))
			return
		}
		if r.URL.Path == "/sw.js" {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Service-Worker-Allowed", "/")
		}
		if r.URL.Path == "/manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json")
			w.Header().Set("Cache-Control", "no-cache")
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			if precompressed(w, r, p) {
				return
			}
		}
		fs.ServeHTTP(w, r)
	}
}

// precompressed serves the build's .br or .gz copy of a big build file (the
// 3D viewer's 27 MB rosetta wasm is 3.6 MB as brotli) when the browser takes
// it. A file with copies always says it varies by Accept-Encoding, the plain
// response too, so no shared cache keeps one answer for every browser.
func precompressed(w http.ResponseWriter, r *http.Request, p string) bool {
	encodings := []struct{ name, ext string }{{"br", ".br"}, {"gzip", ".gz"}}
	negotiable := false
	for _, enc := range encodings {
		if st, err := os.Stat(p + enc.ext); err == nil && !st.IsDir() {
			negotiable = true
		}
	}
	if !negotiable {
		return false
	}
	w.Header().Add("Vary", "Accept-Encoding")
	accept := r.Header.Get("Accept-Encoding")
	for _, enc := range encodings {
		if !acceptsEncoding(accept, enc.name) {
			continue
		}
		f, err := os.Open(p + enc.ext)
		if err != nil {
			continue
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			return false
		}
		if ext := strings.ToLower(filepath.Ext(p)); ext == ".wasm" {
			w.Header().Set("Content-Type", "application/wasm")
		} else if t := mime.TypeByExtension(ext); t != "" {
			w.Header().Set("Content-Type", t)
		}
		w.Header().Set("Content-Encoding", enc.name)
		http.ServeContent(w, r, "", st.ModTime(), f)
		return true
	}
	return false
}

func acceptsEncoding(header, name string) bool {
	for _, part := range strings.Split(header, ",") {
		token, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(token), name) {
			continue
		}
		q := strings.ReplaceAll(strings.TrimSpace(params), " ", "")
		return q != "q=0" && q != "q=0.0" && q != "q=0.00" && q != "q=0.000"
	}
	return false
}

// davRootProbe answers Windows' WebDAV client, which asks the site root
// whether it speaks WebDAV (OPTIONS /, PROPFIND /) before it maps /dav. The
// root is an empty collection; the drive itself is only under /dav.
func davRootProbe(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/" {
		return false
	}
	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("DAV", "1, 2")
		w.Header().Set("MS-Author-Via", "DAV")
		w.Header().Set("Allow", "OPTIONS, GET, HEAD, PROPFIND")
		w.WriteHeader(http.StatusOK)
	case "PROPFIND":
		w.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>`+
			`<D:multistatus xmlns:D="DAV:"><D:response><D:href>/</D:href><D:propstat><D:prop>`+
			`<D:resourcetype><D:collection/></D:resourcetype><D:displayname></D:displayname>`+
			`</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`)
	default:
		return false
	}
	return true
}
