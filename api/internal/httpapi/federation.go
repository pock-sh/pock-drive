package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

// corsMiddleware enables cross-origin Bearer API calls so one Pock Drive client
// can connect to multiple self-hosted / peered Pock Drive servers seamlessly.
func (h *Server) isTrustedCredentialOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	// 1. Same origin as configured PublicURL
	if pub := strings.TrimSpace(h.Cfg.PublicURL); pub != "" {
		if pu, err := url.Parse(pub); err == nil && strings.EqualFold(u.Scheme, pu.Scheme) && strings.EqualFold(u.Host, pu.Host) {
			return true
		}
	}
	// 1b. Configured edge WebURL (e.g. Cloudflare Pages/Workers) and its subdomains (custom share hosts)
	if webU := strings.TrimSpace(h.Cfg.WebURL); webU != "" {
		if wu, err := url.Parse(webU); err == nil && strings.EqualFold(u.Scheme, wu.Scheme) {
			wh := strings.ToLower(wu.Hostname())
			oh := strings.ToLower(u.Hostname())
			if strings.EqualFold(u.Host, wu.Host) || (wh != "" && strings.HasSuffix(oh, "."+wh)) {
				return true
			}
			wParts := strings.Split(wh, ".")
			if len(wParts) >= 2 {
				apex := strings.Join(wParts[len(wParts)-2:], ".")
				if oh == apex || strings.HasSuffix(oh, "."+apex) {
					return true
				}
			}
		}
	}
	// 2. Official hosted Pock Drive online client (drive.pock.sh)
	host := strings.ToLower(u.Hostname())
	if strings.EqualFold(u.Scheme, "https") && (host == "drive.pock.sh" || host == "pock.sh") {
		return true
	}
	// 3. Optional extra allowed origins (DRIVE_CORS_ORIGINS="https://a.example.com,https://b.example.com")
	if extra := strings.TrimSpace(os.Getenv("DRIVE_CORS_ORIGINS")); extra != "" {
		for _, raw := range strings.Split(extra, ",") {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			if raw == "*" {
				return true
			}
			if eu, err := url.Parse(raw); err == nil && strings.EqualFold(u.Scheme, eu.Scheme) && strings.EqualFold(u.Host, eu.Host) {
				return true
			}
		}
	}
	// 4. Localhost / 127.0.0.1 (native desktop app & local dev)
	if host == "127.0.0.1" || host == "localhost" || host == "::1" {
		return true
	}
	return false
}

func (h *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Baseline defense-in-depth security headers on every response
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" {
			w.Header().Add("Vary", "Origin")
			if h.isTrustedCredentialOrigin(origin) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, HEAD, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Drive-Request, X-Pock-Peer-ID, X-Pock-Peer-TS, X-Pock-Peer-Nonce, X-Pock-Peer-Sig")
				w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition, Content-Length, ETag")
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			} else if r.Method == http.MethodOptions {
				// Reject untrusted cross-origin preflights cleanly without granting credentials
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Server) wellKnownServerDoc(w http.ResponseWriter, r *http.Request) {
	doc, err := h.S.SignedServerDocument(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=30")
	writeJSON(w, http.StatusOK, doc)
}

func (h *Server) authProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.S.AuthProvidersInfo(r.Context()))
}

func (h *Server) createUserInvite(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	var body struct {
		Role     string `json:"role"`
		Note     string `json:"note"`
		TTLHours int    `json:"ttl_hours"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	inv, err := h.S.CreateUserInvite(r.Context(), a, body.Role, body.Note, body.TTLHours)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, inv)
}

func (h *Server) acceptUserInvite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code     string `json:"code"`
		Username string `json:"username"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	if len(body.Password) < 6 {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "password must be at least 6 characters"})
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u, tok, err := h.S.AcceptUserInvite(r.Context(), body.Code, body.Username, body.Name, hash)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "token": tok})
}

func (h *Server) federationOverview(w http.ResponseWriter, r *http.Request) {
	out, err := h.S.FederationOverview(r.Context(), ActorFrom(r.Context()))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Server) updateServerIdentity(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	var body struct {
		DisplayName string `json:"display_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	if err := h.S.SetServerDisplayName(r.Context(), body.DisplayName); err != nil {
		h.fail(w, r, err)
		return
	}
	doc, err := h.S.SignedServerDocument(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (h *Server) updateMailProvider(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	var cfg core.MailProviderConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	if err := h.S.UpdateMailConfig(r.Context(), cfg); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h.S.AuthProvidersInfo(r.Context()))
}

func (h *Server) createPeerInvite(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	var body struct {
		TTLHours int `json:"ttl_hours"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	inv, err := h.S.CreatePeerInvite(r.Context(), a, body.TTLHours)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, inv)
}

func (h *Server) connectPeerServer(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	var body struct {
		URI        string `json:"uri"`
		Endpoint   string `json:"endpoint_url"`
		InviteCode string `json:"invite_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	target := strings.TrimSpace(body.URI)
	if target == "" {
		target = strings.TrimSpace(body.Endpoint)
	}
	peer, err := h.S.ConnectPeerServer(r.Context(), target, body.InviteCode)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, peer)
}

func (h *Server) registerPeerInbound(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InviteCode string               `json:"invite_code"`
		ServerDoc  *core.ServerDocument `json:"server_doc"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	myDoc, err := h.S.AcceptPeerRegistration(r.Context(), body.InviteCode, body.ServerDoc)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "server_doc": myDoc})
}

func (h *Server) updatePeerServer(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	sid := chi.URLParam(r, "server_id")
	var body struct {
		TrustLevel string `json:"trust_level"`
		QuotaBytes int64  `json:"quota_bytes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	if err := h.S.UpdatePeerServer(r.Context(), sid, body.TrustLevel, body.QuotaBytes); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Server) deletePeerServer(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	if err := h.S.DeletePeerServer(r.Context(), chi.URLParam(r, "server_id")); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Server) federationChallenge(w http.ResponseWriter, r *http.Request) {
	nonce, sid, name, exp, err := h.S.IssueFederationChallenge(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nonce":        nonce,
		"server_id":    sid,
		"display_name": name,
		"expires_at":   exp,
	})
}

func (h *Server) federationAssert(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TargetServerID string `json:"target_server_id"`
		Nonce          string `json:"nonce"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	asrt, err := h.S.MintIdentityAssertion(r.Context(), ActorFrom(r.Context()), body.TargetServerID, body.Nonce)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, asrt)
}

func (h *Server) federationExchange(w http.ResponseWriter, r *http.Request) {
	var asrt core.IdentityAssertion
	if err := json.NewDecoder(r.Body).Decode(&asrt); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid assertion json"})
		return
	}
	tok, u, doc, err := h.S.ExchangeFederationAssertion(r.Context(), &asrt)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":  tok,
		"user":   u,
		"server": doc,
	})
}

func (h *Server) federationDeviceCert(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID         string `json:"device_id"`
		DeviceSignPubKey string `json:"device_sign_pubkey"`
		DeviceKemPubKey  string `json:"device_kem_pubkey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	cert, err := h.S.IssueDeviceCertificate(r.Context(), ActorFrom(r.Context()), body.DeviceID, body.DeviceSignPubKey, body.DeviceKemPubKey)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, cert)
}

func (h *Server) createPeerGrant(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	sid := chi.URLParam(r, "server_id")
	var body struct {
		ScopeType    string `json:"scope_type"`
		PrincipalSub string `json:"principal_sub"`
		FolderID     string `json:"folder_id"`
		Role         string `json:"role"`
		QuotaBytes   int64  `json:"quota_bytes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	g, err := h.S.CreatePeerFolderGrant(r.Context(), sid, body.ScopeType, body.PrincipalSub, body.FolderID, body.Role, body.QuotaBytes)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

func (h *Server) deletePeerGrant(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	if err := h.S.DeletePeerFolderGrant(r.Context(), chi.URLParam(r, "id")); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Server) createMutualBackup(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	var body struct {
		Name           string `json:"name"`
		SourceFolderID string `json:"source_folder_id"`
		PeerServerID   string `json:"peer_server_id"`
		TargetSubdir   string `json:"target_subdir"`
		Encrypted      *bool  `json:"encrypted"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	enc := true
	if body.Encrypted != nil {
		enc = *body.Encrypted
	}
	job, err := h.S.CreateMutualBackup(r.Context(), body.Name, body.SourceFolderID, body.PeerServerID, body.TargetSubdir, enc)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

func (h *Server) runMutualBackup(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	if a.User == nil || a.User.BaseRole != "admin" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "admin required"})
		return
	}
	job, err := h.S.RunMutualBackup(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (h *Server) receivePeerBackup(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024*1024))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	peer, err := h.S.VerifyS2SRequest(r.Context(), r, body)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rel := r.URL.Query().Get("rel")
	saved, err := h.S.ReceivePeerBackupBlob(r.Context(), peer, rel, body)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rel": saved, "bytes": len(body)})
}

func (h *Server) createP2PSession(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	var body struct {
		FileName   string                  `json:"file_name"`
		FileSize   int64                   `json:"file_size"`
		SenderCert *core.DeviceCertificate `json:"sender_cert"`
		OfferSDP   string                  `json:"offer_sdp"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	sess, err := h.S.CreateP2PSession(r.Context(), ActorFrom(r.Context()), body.FileName, body.FileSize, body.SenderCert, body.OfferSDP)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

func (h *Server) getP2PSession(w http.ResponseWriter, r *http.Request) {
	sess, err := h.S.GetP2PSession(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

// p2pSignalBody is the body of both signal routes.
type p2pSignalBody struct {
	AnswerSDP     string                  `json:"answer_sdp"`
	KemCiphertext string                  `json:"kem_ciphertext"`
	IceCandidate  string                  `json:"ice_candidate"`
	Status        string                  `json:"status"`
	ReceiverCert  *core.DeviceCertificate `json:"receiver_cert"`
	ClaimToken    string                  `json:"claim_token"`
}

func (b p2pSignalBody) in() core.P2PSignalIn {
	return core.P2PSignalIn{AnswerSDP: b.AnswerSDP, KemCiphertext: b.KemCiphertext, IceCandidate: b.IceCandidate,
		Status: b.Status, ReceiverCert: b.ReceiverCert, ClaimToken: b.ClaimToken}
}

func (h *Server) signalP2PSession(w http.ResponseWriter, r *http.Request) {
	var body p2pSignalBody
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "invalid json"})
		return
	}
	sess, err := h.S.SignalP2PSession(r.Context(), ActorFrom(r.Context()), chi.URLParam(r, "id"), true, body.in())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}
