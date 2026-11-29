package httpapi

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/pock-sh/pock-drive/api/internal/auth"
	"github.com/pock-sh/pock-drive/api/internal/core"
)

func (h *Server) cookieSecure() bool {
	return strings.HasPrefix(strings.ToLower(h.Cfg.PublicURL), "https://")
}

func (h *Server) setSession(w http.ResponseWriter, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.cookieSecure(),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(h.Cfg.SessionLifetime.Seconds()),
	})
}

func (h *Server) login(w http.ResponseWriter, r *http.Request) {
	if h.OIDC == nil {
		http.Error(w, "OIDC sign-in is not configured", http.StatusNotFound)
		return
	}
	h.OIDC.Begin(w, r)
}

func (h *Server) localLogin(w http.ResponseWriter, r *http.Request) {
	if h.Cfg.AuthMode != "local" && h.Cfg.AuthMode != "dev" {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "password sign-in is not enabled"})
		return
	}
	var in struct {
		Identifier string `json:"identifier"`
		Username   string `json:"username"`
		Email      string `json:"email"`
		Password   string `json:"password"`
		IssueToken bool   `json:"issue_token"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	ident := strings.TrimSpace(in.Identifier)
	if ident == "" {
		ident = strings.TrimSpace(in.Username)
	}
	if ident == "" {
		ident = strings.TrimSpace(in.Email)
	}
	if ident == "" || in.Password == "" {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: "username and password are required"})
		return
	}
	u, hash, err := h.S.LocalCredentials(r.Context(), ident)
	if err != nil {
		auth.DummyVerify(in.Password)
		h.fail(w, r, &core.Error{Code: core.ErrUnauthorized, Msg: "invalid username or password"})
		return
	}
	if !auth.VerifyPassword(in.Password, hash) {
		h.fail(w, r, &core.Error{Code: core.ErrUnauthorized, Msg: "invalid username or password"})
		return
	}
	if u.DisabledAt != nil {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "this account has been disabled"})
		return
	}
	h.S.TouchLastSeen(r.Context(), u.ID)
	tok, err := h.S.CreateSession(r.Context(), core.Actor{User: u, Channel: "web", IP: clientIP(r), Agent: r.UserAgent()}, u, h.Cfg.SessionLifetime)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.setSession(w, tok)
	resp := map[string]any{"user": u}
	if in.IssueToken {
		if btok, berr := h.S.IssueLoginBearerToken(r.Context(), u.ID, "Multi-server client"); berr == nil {
			resp["token"] = btok
		}
		if doc, derr := h.S.SignedServerDocument(r.Context()); derr == nil {
			resp["server"] = doc
		}
	}
	writeJSON(w, 200, resp)
}

func (h *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	var in struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	_, hash, err := h.S.LocalCredentials(r.Context(), a.User.Email)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if hash != "" && !auth.VerifyPassword(in.CurrentPassword, hash) {
		h.fail(w, r, &core.Error{Code: core.ErrUnauthorized, Msg: "current password is incorrect"})
		return
	}
	nextHash, err := auth.HashPassword(in.NewPassword)
	if err != nil {
		h.fail(w, r, &core.Error{Code: core.ErrInvalid, Msg: err.Error()})
		return
	}
	if err := h.S.SetPasswordHash(r.Context(), a.User.ID, nextHash); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) callback(w http.ResponseWriter, r *http.Request) {
	if h.OIDC == nil {
		http.Error(w, "OIDC sign-in is not configured", http.StatusNotFound)
		return
	}
	signinError := func(msg string) {
		http.Redirect(w, r, "/signin?error="+url.QueryEscape(msg), http.StatusFound)
	}
	cl, next, err := h.OIDC.Finish(w, r)
	if err != nil {
		signinError(err.Error())
		return
	}
	email := strings.ToLower(strings.TrimSpace(cl.Email))
	if email == "" {
		signinError("Your identity provider did not return an email address.")
		return
	}
	name := strings.TrimSpace(cl.Name)
	if name == "" {
		name = email
	}
	role := "member"
	if len(h.Cfg.StaffDomains) > 0 && !h.S.StaffEmail(email) {
		role = "guest"
	}
	u, err := h.S.SignInIdentity(r.Context(), core.Identity{
		Subject:  "oidc:" + cl.Subject,
		Email:    email,
		Name:     name,
		IsStaff:  role != "guest",
		BaseRole: role,
	})
	if err != nil {
		h.Log.Error("sign in failed", "err", err)
		signinError("Sign-in failed; try again.")
		return
	}
	if u.DisabledAt != nil {
		signinError("Your account is disabled. Ask an admin.")
		return
	}
	tok, err := h.S.CreateSession(r.Context(), core.Actor{User: u, Channel: "web", IP: clientIP(r), Agent: r.UserAgent()}, u, h.Cfg.SessionLifetime)
	if err != nil {
		h.Log.Error("create session failed", "err", err)
		signinError("Sign-in failed; try again.")
		return
	}
	h.setSession(w, tok)
	http.Redirect(w, r, auth.SafeReturn(next), http.StatusFound)
}

func (h *Server) devUsers(w http.ResponseWriter, r *http.Request) {
	if h.Dev == nil {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	us, err := h.S.ListUsers(r.Context(), "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var allowed []core.User
	for _, u := range us {
		if ok, _ := h.Dev.Allowed(r.Context(), &u); ok && u.DisabledAt == nil {
			allowed = append(allowed, u)
		}
	}
	writeJSON(w, 200, map[string]any{"items": allowed})
}

func (h *Server) devLogin(w http.ResponseWriter, r *http.Request) {
	if h.Dev == nil {
		h.fail(w, r, core.ErrNotFound)
		return
	}
	var in struct {
		UserID string `json:"user_id"`
		Email  string `json:"email"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, r, err)
		return
	}
	us, err := h.S.ListUsers(r.Context(), "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var picked *core.User
	for i := range us {
		if (in.UserID != "" && us[i].ID.String() == in.UserID) || (in.Email != "" && strings.EqualFold(us[i].Email, in.Email)) {
			picked = &us[i]
			break
		}
	}
	if picked == nil {
		h.fail(w, r, &core.Error{Code: core.ErrNotFound, Msg: "no such dev user"})
		return
	}
	if ok, _ := h.Dev.Allowed(r.Context(), picked); !ok || picked.DisabledAt != nil {
		h.fail(w, r, &core.Error{Code: core.ErrForbidden, Msg: "this person has no drive access"})
		return
	}
	tok, err := h.S.CreateSession(r.Context(), core.Actor{User: picked, Channel: "web", IP: clientIP(r), Agent: r.UserAgent()}, picked, h.Cfg.SessionLifetime)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.setSession(w, tok)
	writeJSON(w, 200, map[string]any{"user": picked})
}

func (h *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = h.S.DeleteSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: h.cookieSecure(), SameSite: http.SameSiteLaxMode})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Server) me(w http.ResponseWriter, r *http.Request) {
	a := ActorFrom(r.Context())
	u := *a.User
	root, err := h.S.RootID(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"user": u, "root_id": root, "brand": map[string]string{
		"name":     h.brandName(),
		"url":      h.Cfg.BrandURL,
		"mcp_name": h.mcpName(),
	}})
}
