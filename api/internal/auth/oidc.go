package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OIDC signs people in against any OIDC provider with PKCE,
// state and nonce. The in-flight login lives in a short, signed cookie.
type OIDC struct {
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	conf     oauth2.Config
	secret   []byte
}

type Claims struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified *bool  `json:"email_verified"`
	Name          string `json:"name"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
}

const (
	loginCookie = "drive_login"
	// The cookie must travel with the callback (routes.go), not /auth/login.
	callbackPath = "/auth/"
)

func NewOIDC(ctx context.Context, issuer, clientID, publicURL string, secret []byte) (*OIDC, error) {
	p, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, err
	}
	return &OIDC{
		provider: p,
		verifier: p.Verifier(&oidc.Config{ClientID: clientID}),
		conf: oauth2.Config{ClientID: clientID, Endpoint: p.Endpoint(), RedirectURL: publicURL + callbackPath + "callback",
			Scopes: []string{oidc.ScopeOpenID, "profile", "email"}},
		secret: secret,
	}, nil
}

type pending struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Return   string `json:"r"`
	Expires  int64  `json:"e"`
}

// Begin redirects to the identity provider.
func (o *OIDC) Begin(w http.ResponseWriter, r *http.Request) {
	p := pending{State: oauth2.GenerateVerifier(), Nonce: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(),
		Return: SafeReturn(r.URL.Query().Get("next")), Expires: time.Now().Add(10 * time.Minute).Unix()}
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: o.seal(p), Path: callbackPath, HttpOnly: true, Secure: true,
		SameSite: http.SameSiteLaxMode, MaxAge: 600})
	http.Redirect(w, r, o.conf.AuthCodeURL(p.State, oidc.Nonce(p.Nonce), oauth2.S256ChallengeOption(p.Verifier)), http.StatusFound)
}

// Finish completes the callback and returns the verified claims and where to
// send the browser next.
func (o *OIDC) Finish(w http.ResponseWriter, r *http.Request) (*Claims, string, error) {
	c, err := r.Cookie(loginCookie)
	if err != nil {
		return nil, "", errors.New("sign-in expired; start again")
	}
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Path: callbackPath, MaxAge: -1, HttpOnly: true, Secure: true})
	p, ok := o.open(c.Value)
	if !ok || time.Now().Unix() > p.Expires {
		return nil, "", errors.New("sign-in expired; start again")
	}
	if e := r.URL.Query().Get("error"); e != "" {
		return nil, "", errors.New("sign-in was cancelled")
	}
	if !hmac.Equal([]byte(r.URL.Query().Get("state")), []byte(p.State)) {
		return nil, "", errors.New("sign-in state mismatch")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tok, err := o.conf.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(p.Verifier))
	if err != nil {
		return nil, "", errors.New("could not complete sign-in")
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := o.verifier.Verify(ctx, raw)
	if err != nil || idt.Nonce != p.Nonce {
		return nil, "", errors.New("could not verify sign-in")
	}
	var cl Claims
	if err := idt.Claims(&cl); err != nil {
		return nil, "", err
	}
	if cl.EmailVerified != nil && !*cl.EmailVerified {
		return nil, "", errors.New("your email address isn't verified")
	}
	if cl.Name == "" {
		cl.Name = strings.TrimSpace(cl.GivenName + " " + cl.FamilyName)
	}
	return &cl, p.Return, nil
}

func (o *OIDC) seal(p pending) string {
	b, _ := json.Marshal(p)
	body := base64.RawURLEncoding.EncodeToString(b)
	return body + "." + o.sign(body)
}

func (o *OIDC) open(v string) (pending, bool) {
	var p pending
	body, sig, ok := strings.Cut(v, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(o.sign(body))) {
		return p, false
	}
	b, err := base64.RawURLEncoding.DecodeString(body)
	return p, err == nil && json.Unmarshal(b, &p) == nil
}

func (o *OIDC) sign(s string) string {
	m := hmac.New(sha256.New, o.secret)
	m.Write([]byte("drive-login:" + s))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// SafeReturn keeps post-login redirects on this origin. Any control
// character refuses the path: browsers strip tab, CR and LF from URLs, so
// "/\t/evil.example/x" would become "//evil.example/x" after sign-in.
func SafeReturn(p string) string {
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") ||
		strings.ContainsFunc(p, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
		return "/"
	}
	return p
}
