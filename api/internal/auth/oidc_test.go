package auth

import (
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"

	"golang.org/x/oauth2"
)

// The login cookie Begin sets must come back on the callback, or every
// sign-in fails with "sign-in expired" (it was scoped to /auth/ once).
func TestLoginCookieReachesCallback(t *testing.T) {
	o := &OIDC{secret: []byte("test"), conf: oauth2.Config{ClientID: "c",
		Endpoint: oauth2.Endpoint{AuthURL: "https://idp.example/authorize"}, RedirectURL: "https://drive.example" + callbackPath + "callback"}}
	w := httptest.NewRecorder()
	o.Begin(w, httptest.NewRequest("GET", "https://drive.example/auth/login?next=/x", nil))

	jar, _ := cookiejar.New(nil)
	jar.SetCookies(&url.URL{Scheme: "https", Host: "drive.example", Path: "/auth/login"}, w.Result().Cookies())
	cb, _ := url.Parse(o.conf.RedirectURL)
	var found *http.Cookie
	for _, c := range jar.Cookies(cb) {
		if c.Name == loginCookie {
			found = c
		}
	}
	if found == nil {
		t.Fatalf("login cookie not sent to %s", cb)
	}
	if p, ok := o.open(found.Value); !ok || p.Return != "/x" {
		t.Fatalf("login cookie unreadable: %+v %v", p, ok)
	}
}

// Browsers drop tab, CR and LF inside a URL, so a return path carrying any
// control character could turn into a protocol-relative redirect.
func TestSafeReturn(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "/",
		"/":                      "/",
		"/files/x?y=1#z":         "/files/x?y=1#z",
		"/n/café":                "/n/café",
		"x":                      "/",
		"https://evil.example/x": "/",
		"//evil.example/x":       "/",
		"/\\evil.example/x":      "/",
		"/\t/evil.example/x":     "/",
		"/\r\n/evil.example/x":   "/",
		"/\n/evil.example":       "/",
		"/a\x00b":                "/",
		"/a\x1fb":                "/",
		"/\x7f/evil.example":     "/",
		"/files/\tx":             "/",
	} {
		if got := SafeReturn(in); got != want {
			t.Errorf("SafeReturn(%q) = %q, want %q", in, got, want)
		}
	}
}
