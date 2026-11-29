package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// post sends one request through the webhook client and returns the error.
func webhookPost(t *testing.T, pol WebhookPolicy, target string) (*http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	return webhookClient(pol).Do(req)
}

// The guard runs when the connection is made, on the address actually
// dialled, so a name that resolves (or later re-resolves) to an internal
// address is refused too.
func TestWebhookDialRefusesInternalTargets(t *testing.T) {
	pol := WebhookPolicy{AllowHTTP: true}
	for _, target := range []string{
		"http://10.1.2.3:9/",          // RFC 1918
		"http://172.16.5.4:9/",        // RFC 1918
		"http://192.168.10.1:9/",      // RFC 1918
		"http://100.64.0.10:9/",       // CGNAT (cluster pod and service ranges)
		"http://169.254.169.254:9/",   // cloud metadata
		"http://127.0.0.1:9/",         // loopback outside local dev
		"http://localhost:9/",         // a name that resolves to loopback
		"http://0.0.0.0:9/",           // unspecified
		"http://[::1]:9/",             // IPv6 loopback
		"http://[fd00:ec2::254]:9/",   // IPv6 ULA (cloud metadata over IPv6)
		"http://[::ffff:10.1.2.3]:9/", // IPv4-mapped private address
	} {
		resp, err := webhookPost(t, pol, target)
		if err == nil {
			resp.Body.Close()
			t.Errorf("%s: delivered, want refused", target)
			continue
		}
		if !strings.Contains(err.Error(), "is not allowed") {
			t.Errorf("%s: %v, want refused by the dial guard", target, err)
		}
	}
}

// Redirects are never followed, so a public receiver can't bounce a
// delivery to an internal address.
func TestWebhookClientDoesNotFollowRedirects(t *testing.T) {
	hits := 0
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "http://10.1.2.3:9/internal", http.StatusTemporaryRedirect)
	}))
	defer recv.Close()
	resp, err := webhookPost(t, WebhookPolicy{AllowHTTP: true, AllowLoopback: true}, recv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect || hits != 1 {
		t.Fatalf("status %d after %d hits, want the redirect returned unfollowed", resp.StatusCode, hits)
	}
}

func TestWebhookAddrAllowed(t *testing.T) {
	prod, dev := WebhookPolicy{}, WebhookPolicy{AllowHTTP: true, AllowLoopback: true}
	for _, c := range []struct {
		addr      string
		prod, dev bool
	}{
		{"93.184.215.14", true, true},
		{"2606:4700::6810:84e5", true, true},
		{"127.0.0.1", false, true},
		{"::1", false, true},
		{"10.0.0.1", false, false},
		{"100.100.1.1", false, false},
		{"169.254.169.254", false, false},
		{"fd12:3456::1", false, false},
		{"fe80::1", false, false},
		{"::ffff:192.168.1.1", false, false},
		{"64:ff9b::a00:1", false, false}, // NAT64 to 10.0.0.1
		{"255.255.255.255", false, false},
	} {
		ip := netip.MustParseAddr(c.addr)
		if got := webhookAddrAllowed(ip, prod) == nil; got != c.prod {
			t.Errorf("%s in production: allowed %v, want %v", c.addr, got, c.prod)
		}
		if got := webhookAddrAllowed(ip, dev) == nil; got != c.dev {
			t.Errorf("%s in local dev: allowed %v, want %v", c.addr, got, c.dev)
		}
	}
}

// Local dev may still deliver to loopback.
func TestWebhookDialAllowsLoopbackInLocalDev(t *testing.T) {
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer recv.Close()
	resp, err := webhookPost(t, WebhookPolicy{AllowHTTP: true, AllowLoopback: true}, recv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}
