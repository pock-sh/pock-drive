package e2e

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sync"
	"testing"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// A read-only token's 8 MiB database bodies, four at a time, over HTTP
// (declared and streamed) and MCP: every one is refused with 413 before
// it is decoded, the database unknown and no slot taken, and the API's
// heap hardly moves (before the cap, one such MCP body took the API from
// 55 to 432 MiB; two at once killed the pod).
func TestDatabaseRequestCap(t *testing.T) {
	e := dbSetup(t, core.DatabaseLimits{})
	ch := e.as(member)
	tok := ch.expect(201, "POST", "/api/v1/tokens", map[string]any{"name": "cap", "read_only": true})["token"].(string)
	const missing = "00000000-0000-0000-0000-000000000001"
	fill := func(prefix, suffix string) []byte {
		var b bytes.Buffer
		b.WriteString(prefix)
		for b.Len() < 8<<20-len(suffix)-3 {
			b.WriteString(`{},`)
		}
		b.WriteString(`{}` + suffix)
		return b.Bytes()
	}
	mcpBody := fill(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"database_query","arguments":{"id":"`+missing+`","sql":"select 1","params":{"p":[`, `]}}}}`)
	httpBody := fill(`{"sql":"select 1","params":{"p":[`, `]}}`)
	type shot struct {
		name, path string
		body       []byte
		streamed   bool
	}
	shots := []shot{
		{"mcp", "/mcp", mcpBody, false},
		{"mcp streamed", "/mcp", mcpBody, true},
		{"http", "/api/v1/nodes/" + missing + "/database/query", httpBody, false},
		{"http streamed", "/api/v1/nodes/" + missing + "/database/query", httpBody, true},
	}
	hc := e.anon().http
	for _, s := range shots {
		var m0, m1, m2 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		var wg sync.WaitGroup
		codes := make([]string, 4)
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var body io.Reader = bytes.NewReader(s.body)
				if s.streamed {
					body = io.MultiReader(body) // no length: sent chunked
				}
				req, _ := http.NewRequestWithContext(e.ctx, http.MethodPost, e.ts.URL+s.path, body)
				req.Header.Set("Authorization", "Bearer "+tok)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				resp, err := hc.Do(req)
				if err != nil {
					codes[i] = "error " + err.Error()
					return
				}
				head, _ := io.ReadAll(io.LimitReader(resp.Body, 160))
				resp.Body.Close()
				codes[i] = fmt.Sprintf("%d %s", resp.StatusCode, bytes.TrimSpace(head))
			}()
		}
		wg.Wait()
		runtime.ReadMemStats(&m1)
		runtime.GC()
		runtime.ReadMemStats(&m2)
		total := int64(m1.TotalAlloc - m0.TotalAlloc)
		t.Logf("%s, 4 x %d MiB: %q; allocated %d MiB in all (client included), live %+d MiB after",
			s.name, len(s.body)>>20, codes[0], total>>20, (int64(m2.HeapAlloc)-int64(m0.HeapAlloc))>>20)
		for _, c := range codes {
			if len(c) < 3 || c[:3] != "413" {
				t.Errorf("%s: %s, want 413", s.name, c)
			}
		}
		// The client's own copies count too; the server reads at most the
		// cap of each (1 MiB, about 2 MiB allocated reading it).
		if total > 48<<20 {
			t.Errorf("%s: %d MiB allocated for four refused bodies", s.name, total>>20)
		}
	}
}
