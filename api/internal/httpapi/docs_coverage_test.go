package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/pock-sh/pock-drive/api/internal/config"
	"github.com/pock-sh/pock-drive/api/internal/core"
	"github.com/pock-sh/pock-drive/api/internal/metrics"
)

// docs/*.md is the one description of the API: the web app renders it at
// /docs and agents read it raw (/llms.txt). These tests keep it honest
// against the router: every route needs an endpoint line in the docs, and
// every endpoint line in the docs needs a route.
//
// An endpoint line is either a code span holding a method and a path,
// `GET /api/v1/nodes/{id}`, or a table row whose first cell is the method and
// whose second is the path in a code span: | GET | `/api/v1/me` | … |.
// Parameter names need not match the router's; a query string is ignored; a
// router wildcard (/files/{folder}/*) matches one or more segments.

// undocumented lists routes that are deliberately absent from the docs.
var undocumented = map[string]string{
	"GET /metrics": "Prometheus scrape, reachable only inside the cluster",
}

// elsewhere lists path prefixes the docs mention that belong to other
// services (an external access service's API), not to this router.
var elsewhere = []string{
	"/api/service-access/", // an external access service, not this drive
}

const methods = `GET|HEAD|POST|PUT|PATCH|DELETE|PROPFIND|PROPPATCH|MKCOL|COPY|MOVE|LOCK|UNLOCK|OPTIONS`

var (
	endpointSpan = regexp.MustCompile("`((?:" + methods + ")(?:\\s*[,/]\\s*(?:" + methods + "))*)\\s+(/[^`\\s]*)[^`]*`")
	endpointRow  = regexp.MustCompile("^\\|\\s*((?:" + methods + ")(?:\\s*[,/]\\s*(?:" + methods + "))*)\\s*\\|\\s*`(/[^`\\s]*)[^`]*`")
	methodRE     = regexp.MustCompile(`[A-Z]+`)
)

// segments splits a path into its shape: no query, {param} as "{}", "…" and
// "*" as a trailing "*" (the rest of the path).
func segments(p string) []string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	var out []string
	for _, s := range strings.Split(p, "/") {
		switch {
		case s == "*" || strings.HasSuffix(s, "…}") || strings.HasSuffix(s, "...}") || s == "…":
			out = append(out, "*")
		case strings.HasPrefix(s, "{"):
			out = append(out, "{}")
		default:
			out = append(out, s)
		}
	}
	return out
}

// matches says whether a documented path (doc) names the route pattern
// (route). Documenting a route needs its parameters written as parameters;
// an example URL with a value in their place (…/derivatives/frame-42) still
// names a route that exists (example).
func matches(route, doc []string, example ...bool) bool {
	lenient := len(example) > 0 && example[0]
	for i, r := range route {
		if r == "*" {
			return len(doc) > i // one or more segments, documented any way
		}
		if i >= len(doc) {
			return false
		}
		if doc[i] == "*" {
			return false
		}
		if r != "{}" && r != doc[i] {
			return false
		}
		if r == "{}" && doc[i] != "{}" && !lenient {
			return false // a documented literal where the route has a parameter: a different route
		}
	}
	return len(doc) == len(route)
}

type route struct {
	method string // "ANY" for r.Handle
	path   string
	segs   []string
}

func (r route) String() string { return r.method + " " + r.path }

func routeTable(t *testing.T) []route {
	t.Helper()
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	// Features behind a switch are on, so their routes must be documented too
	// (databases: DRIVE_DATABASES=1).
	h := &Server{S: &core.Service{Databases: &core.Databases{}}, Cfg: config.Config{AuthMode: "dev"}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics: metrics.New(), MCP: ok}
	router, isMux := h.Router().(chi.Routes)
	if !isMux {
		t.Fatal("Router() is not a chi router")
	}
	byPath := map[string][]string{}
	var order []string
	err := chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		path = strings.TrimSuffix(path, "/")
		if path == "" {
			path = "/"
		}
		if _, seen := byPath[path]; !seen {
			order = append(order, path)
		}
		if !slices.Contains(byPath[path], method) {
			byPath[path] = append(byPath[path], method)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var out []route
	for _, p := range order {
		ms := byPath[p]
		if len(ms) >= 9 { // r.Handle answers every method: the path is the endpoint
			out = append(out, route{"ANY", p, segments(p)})
			continue
		}
		for _, m := range ms {
			out = append(out, route{m, p, segments(p)})
		}
	}
	return out
}

type docEndpoint struct {
	method, path, where string
	segs                []string
}

func docEndpoints(t *testing.T) []docEndpoint {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "docs", "*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no docs found: %v", err)
	}
	var out []docEndpoint
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		fence := false
		for i, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				fence = !fence
				continue
			}
			if fence {
				continue
			}
			where := filepath.Base(f) + ":" + strconv.Itoa(i+1)
			add := func(ms, path string) {
				for _, m := range methodRE.FindAllString(ms, -1) {
					out = append(out, docEndpoint{m, path, where, segments(path)})
				}
			}
			for _, m := range endpointSpan.FindAllStringSubmatch(line, -1) {
				add(m[1], m[2])
			}
			if m := endpointRow.FindStringSubmatch(line); m != nil {
				add(m[1], m[2])
			}
		}
	}
	return out
}

func ours(path string) bool {
	for _, p := range elsewhere {
		if strings.HasPrefix(path, p) {
			return false
		}
	}
	for _, p := range []string{"/api/", "/mcp", "/dav", "/auth/", "/auth/", "/healthz", "/readyz", "/metrics"} {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

func covers(d docEndpoint, r route) bool {
	if r.method != "ANY" && d.method != r.method {
		return false
	}
	return matches(r.segs, d.segs)
}

func TestEveryRouteIsDocumented(t *testing.T) {
	routes, docs := routeTable(t), docEndpoints(t)
	var missing []string
	for _, r := range routes {
		if _, skip := undocumented[r.String()]; skip {
			continue
		}
		found := slices.ContainsFunc(docs, func(d docEndpoint) bool { return covers(d, r) })
		if !found && r.method == http.MethodHead {
			// HEAD answers like GET without the body; a documented GET covers it.
			get := r
			get.method = http.MethodGet
			found = slices.ContainsFunc(docs, func(d docEndpoint) bool { return covers(d, get) })
		}
		if !found {
			missing = append(missing, r.String())
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("%d routes have no endpoint line in docs/*.md. Document each in the right section of docs/api.md\n"+
			"as a table row (| GET | `/api/v1/…` | … |) or a code span (`GET /api/v1/…`):\n  %s",
			len(missing), strings.Join(missing, "\n  "))
	}
}

func TestEveryDocumentedEndpointExists(t *testing.T) {
	routes, docs := routeTable(t), docEndpoints(t)
	var gone []string
	seen := map[string]bool{}
	for _, d := range docs {
		if !ours(d.path) {
			continue
		}
		if slices.ContainsFunc(routes, func(r route) bool {
			return (r.method == "ANY" || d.method == r.method) && matches(r.segs, d.segs, true)
		}) {
			continue
		}
		key := d.method + " " + d.path
		if seen[key] {
			continue
		}
		seen[key] = true
		gone = append(gone, key+"  ("+d.where+")")
	}
	sort.Strings(gone)
	if len(gone) > 0 {
		t.Errorf("%d endpoint lines in docs/*.md match no route (fix the path or method, or drop the line):\n  %s",
			len(gone), strings.Join(gone, "\n  "))
	}
}

func TestDocsCoverageMatcher(t *testing.T) {
	cases := []struct {
		route, doc string
		want       bool
	}{
		{"/api/v1/nodes/{id}", "/api/v1/nodes/{node_id}", true},
		{"/api/v1/nodes/{id}", "/api/v1/nodes/{id}/children", false},
		{"/api/v1/files/{folder}/*", "/api/v1/files/{folder}/{path…}", true},
		{"/api/v1/files/{folder}/*", "/api/v1/files/{folder}", false},
		{"/api/v1/files/{folder}/*", "/api/v1/files/n/{folder}/{path…}", false}, // /files/n/… is its own route
		{"/api/v1/saved-searches/{id}", "/api/v1/saved-searches/pins", false},
		{"/api/v1/search", "/api/v1/search?q=plans", true},
	}
	for _, c := range cases {
		if got := matches(segments(c.route), segments(c.doc)); got != c.want {
			t.Errorf("matches(%q, %q) = %v, want %v", c.route, c.doc, got, c.want)
		}
	}
	// An example URL names the route that serves it, but doesn't document it.
	route, example := segments("/api/v1/nodes/{id}/derivatives/{kind}"), segments("/api/v1/nodes/{id}/derivatives/frame-42")
	if !matches(route, example, true) || matches(route, example) {
		t.Error("an example URL should exist (lenient) without documenting the route (strict)")
	}
}
