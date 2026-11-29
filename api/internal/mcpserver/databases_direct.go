package mcpserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pock-sh/pock-drive/api/internal/core"
)

// A database tool's answer carries a database's content, made by a worker
// as final JSON under the reply cap (docs/databases.md, "Memory and time").
// Through the SDK it would be held as a string, then encoded again with
// HTML escaping (a "<" becomes six bytes), whole, before a byte is sent.
// So a POST that is one tools/call of a database tool is answered here:
// core writes the answer once, compact, through an escaping writer (a JSON
// string's escapes: at most two bytes a byte, since the answer is JSON
// already and holds no raw control characters but newlines) straight into
// the response. Everything else goes to the SDK unchanged.

// DBWriteWindow bounds writing a database answer, from its first byte (the
// HTTP API's too): its slots are held until it is written.
var DBWriteWindow = 10 * time.Second

// rpcEnvelope is the room a tools/call request takes around its arguments
// (jsonrpc, an id of at most 256 bytes, method, the tool's name, _meta).
// A database tool call's whole body is at most the database body cap
// (core.DatabaseLimits.BodyBytes) plus this, read before it is decoded.
const rpcEnvelope = 16 << 10

type rpcCall struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"params"`
}

// directDB answers database tool calls itself (see above); next is the SDK.
// It reads at most the cap (plus one byte) of a POST before decoding any of
// it. A body over the cap is decoded by no one here: if it names a database
// tool (in the part read, or in the rest up to the SDK's own limit, which
// the SDK would read anyway) it is refused, 413; any other tool's call,
// which may be larger, goes on to the SDK. A database tool call that
// reaches the SDK all the same (a batch, an id not taken here) is answered
// by dbSwitch before its arguments are decoded. The arguments of a call
// answered here are read by core.DecodeDatabaseRequest under the tool's
// slot (addDBTool).
func (t *tools) directDB(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d := t.s.Databases
		if r.Method != http.MethodPost || d == nil || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		limit := d.Limits.BodyBytes() + rpcEnvelope
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			http.Error(w, "reading the request: "+err.Error(), http.StatusBadRequest)
			return
		}
		if int64(len(body)) > limit {
			if !namesDBTool(body) {
				// The name may come after the arguments: read on, up to the
				// SDK's own limit (which it reads anyway), and look again, so
				// that no database tool call over the cap reaches the SDK
				// (which holds a body several times over while parsing it).
				rest, err := io.ReadAll(io.LimitReader(r.Body, mcp.DefaultMaxRequestBodyBytes+1-int64(len(body))))
				if err != nil {
					http.Error(w, "reading the request: "+err.Error(), http.StatusBadRequest)
					return
				}
				body = append(body, rest...)
			}
			if namesDBTool(body) {
				http.Error(w, fmt.Sprintf("a database tool call is limited to %d bytes", limit), http.StatusRequestEntityTooLarge)
				return
			}
			if int64(len(body)) > mcp.DefaultMaxRequestBodyBytes {
				// As the SDK answers it, without its reading it again.
				http.Error(w, fmt.Sprintf("request body exceeds %d bytes", mcp.DefaultMaxRequestBodyBytes), http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(body), r.Body), r.Body}
			next.ServeHTTP(w, r)
			return
		}
		var call rpcCall
		if t := bytes.TrimSpace(body); len(t) == 0 || t[0] != '{' || json.Unmarshal(t, &call) != nil ||
			call.Method != "tools/call" || !strings.HasPrefix(call.Params.Name, dbToolPrefix) || !validID(call.ID) {
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
			next.ServeHTTP(w, r)
			return
		}
		run, ok := t.direct[call.Params.Name]
		if !ok {
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
			return
		}
		body = nil
		info := auth.TokenInfoFromContext(r.Context())
		var a core.Actor
		if info != nil {
			a, ok = info.Extra["actor"].(core.Actor)
		}
		if info == nil || !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		a.Channel = "mcp"
		v, err := run(r.Context(), a, call.Params.Arguments)
		writeToolResult(w, call.ID, v, err)
	})
}

// namesDBTool reports whether b (JSON, possibly cut short) holds a string
// starting "database_": a quote not after a backslash opens a string in
// JSON text (one inside a string is escaped), so this finds a database
// tool's name wherever it is in the part read, and text that merely
// mentions one inside a longer string does not count unless it starts it.
func namesDBTool(b []byte) bool {
	needle := []byte(`"` + dbToolPrefix)
	for i := 0; ; {
		j := bytes.Index(b[i:], needle)
		if j < 0 {
			return false
		}
		if j += i; j == 0 || b[j-1] != '\\' {
			return true
		}
		i = j + 1
	}
}

// validID: a JSON-RPC request id, a string or a number (a notification has
// none and is not a call).
func validID(id json.RawMessage) bool {
	id = bytes.TrimSpace(id)
	if len(id) == 0 || len(id) > 256 {
		return false
	}
	return id[0] == '"' || id[0] == '-' || (id[0] >= '0' && id[0] <= '9')
}

// writeToolResult writes the JSON-RPC response of a tool call: the answer
// (or the error, as a tool error the model can read) as the text of one
// text content, escaped as it streams.
func writeToolResult(w http.ResponseWriter, id json.RawMessage, v any, err error) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(DBWriteWindow))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	bw := bufio.NewWriterSize(w, 32<<10)
	bw.WriteString(`{"jsonrpc":"2.0","id":`)
	bw.Write(bytes.TrimSpace(id))
	bw.WriteString(`,"result":{"content":[{"type":"text","text":"`)
	esc := &jsonString{w: bw}
	if err != nil {
		io.WriteString(esc, errorText(err))
	} else if werr := core.AsJSONWriter(v).WriteJSON(esc); werr != nil {
		// Mid-answer: the text so far is cut, and says so.
		io.WriteString(esc, "\n(the answer could not be written: "+werr.Error()+")")
	}
	bw.WriteString(`"}]`)
	if err != nil {
		bw.WriteString(`,"isError":true`)
	}
	bw.WriteString("}}\n")
	_ = bw.Flush()
}

// jsonString writes what it is given as the inside of a JSON string.
type jsonString struct{ w *bufio.Writer }

const hexDigits = "0123456789abcdef"

func (e *jsonString) Write(p []byte) (int, error) {
	start := 0
	for i, c := range p {
		var esc string
		switch {
		case c == '"':
			esc = `\"`
		case c == '\\':
			esc = `\\`
		case c == '\n':
			esc = `\n`
		case c == '\r':
			esc = `\r`
		case c == '\t':
			esc = `\t`
		case c < 0x20:
			esc = `\u00` + string(hexDigits[c>>4]) + string(hexDigits[c&0xf])
		default:
			continue
		}
		e.w.Write(p[start:i])
		e.w.WriteString(esc)
		start = i + 1
	}
	if _, err := e.w.Write(p[start:]); err != nil {
		return start, err
	}
	return len(p), nil
}
