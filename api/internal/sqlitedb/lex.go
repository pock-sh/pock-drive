//go:build !js

package sqlitedb

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// MarshalJSON writes a BLOB as {"$blob": base64}.
func (b Blob) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"$blob": base64.StdEncoding.EncodeToString(b)})
}

type tokKind int

const (
	tWord tokKind = iota
	tString
	tIdent // quoted identifier
	tParam
	tPunct
)

type token struct {
	kind tokKind
	text string
}

// lex splits SQL into tokens, dropping whitespace and comments. It knows
// only what the drive needs: where strings, quoted identifiers, comments
// and parameters are.
func lex(s string) ([]token, error) {
	var out []token
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				i = len(s)
			} else {
				i += end + 4
			}
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for {
				if j >= len(s) {
					return nil, errors.New("unterminated quote")
				}
				if s[j] == c {
					if j+1 < len(s) && s[j+1] == c {
						j += 2
						continue
					}
					break
				}
				j++
			}
			k := tString
			if c != '\'' {
				k = tIdent
			}
			out = append(out, token{k, s[i : j+1]})
			i = j + 1
		case c == '[':
			end := strings.IndexByte(s[i:], ']')
			if end < 0 {
				return nil, errors.New("unterminated [identifier]")
			}
			out = append(out, token{tIdent, s[i : i+end+1]})
			i += end + 1
		case c == '?':
			j := i + 1
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			out = append(out, token{tParam, s[i:j]})
			i = j
		case (c == ':' || c == '@' || c == '$') && i+1 < len(s) && isIdentChar(s[i+1]):
			j := i + 1
			for j < len(s) && isIdentChar(s[j]) {
				j++
			}
			out = append(out, token{tParam, s[i:j]})
			i = j
		case isIdentChar(c):
			j := i
			for j < len(s) && isIdentChar(s[j]) {
				j++
			}
			out = append(out, token{tWord, s[i:j]})
			i = j
		default:
			out = append(out, token{tPunct, s[i : i+1]})
			i++
		}
	}
	return out, nil
}

func isIdentChar(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// ParamNames lists a statement's named parameters (without the prefix), in
// order of first use. Positional parameters (?, ?NNN) are refused: values
// bind by name.
func ParamNames(query string) ([]string, error) {
	toks, err := lex(query)
	if err != nil {
		return nil, &SQLError{Msg: err.Error()}
	}
	seen := map[string]bool{}
	var out []string
	for _, t := range toks {
		if t.kind != tParam {
			continue
		}
		if t.text[0] == '?' {
			return nil, &SQLError{Msg: "use named parameters (:name), not ?"}
		}
		n := t.text[1:]
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}

// CheckReadOnly refuses anything but one SELECT-like statement. The
// authorizer and the read-only connection enforce the rest; this keeps
// VACUUM (which the authorizer never sees) out.
func CheckReadOnly(query string) error {
	stmts, err := SplitScript(query)
	if err != nil {
		return err
	}
	if len(stmts) != 1 {
		return &SQLError{Msg: "send exactly one statement"}
	}
	toks, _ := lex(stmts[0])
	switch strings.ToUpper(toks[0].text) {
	case "SELECT", "WITH", "VALUES", "EXPLAIN", "PRAGMA":
		return nil
	}
	return &SQLError{Msg: "queries are read-only: start with SELECT, WITH, VALUES, EXPLAIN or PRAGMA"}
}

// SplitScript cuts a script into statements where SQLite itself says one
// is complete (sqlite3_complete, so trigger bodies stay whole). Empty
// statements and comments are dropped.
func SplitScript(s string) ([]string, error) {
	tls := libc.NewTLS()
	defer tls.Close()
	complete := func(chunk string) (bool, error) {
		p, err := libc.CString(chunk)
		if err != nil {
			return false, err
		}
		defer libc.Xfree(tls, p)
		return sqlite3.Xsqlite3_complete(tls, p) != 0, nil
	}
	var out []string
	keep := func(chunk string) {
		if toks, err := lex(chunk); err == nil && len(toks) > 0 && !(len(toks) == 1 && toks[0].text == ";") {
			out = append(out, strings.TrimSpace(chunk))
		}
	}
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] != ';' {
			continue
		}
		ok, err := complete(s[start : i+1])
		if err != nil {
			return nil, err
		}
		if ok {
			keep(s[start : i+1])
			start = i + 1
		}
	}
	rest := s[start:]
	toks, err := lex(rest)
	if err != nil {
		return nil, &SQLError{Msg: err.Error()}
	}
	if len(toks) > 0 {
		ok, err := complete(rest + ";")
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, &SQLError{Msg: "incomplete statement at the end"}
		}
		keep(rest)
	}
	if len(out) == 0 {
		return nil, &SQLError{Msg: "no SQL statement"}
	}
	return out, nil
}

// IsTransactionControl reports a script's own BEGIN/COMMIT/END, which the
// drive drops: it runs every script inside its own transaction.
func IsTransactionControl(stmt string) bool {
	toks, err := lex(stmt)
	if err != nil || len(toks) == 0 {
		return false
	}
	switch strings.ToUpper(toks[0].text) {
	case "BEGIN", "COMMIT", "END":
		for _, t := range toks[1:] {
			switch strings.ToUpper(t.text) {
			case "DEFERRED", "IMMEDIATE", "EXCLUSIVE", "TRANSACTION", ";":
			default:
				return false
			}
		}
		return true
	}
	return false
}

// QuoteIdent quotes an identifier the drive has already checked against
// the schema.
func QuoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// QuoteString quotes a string literal.
func QuoteString(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `''`) + `'`
}

// SingleStatement checks a named statement is exactly one statement.
func SingleStatement(query string) error {
	stmts, err := SplitScript(query)
	if err != nil {
		return err
	}
	if len(stmts) != 1 {
		return &SQLError{Msg: fmt.Sprintf("a named statement is one statement, not %d", len(stmts))}
	}
	if IsTransactionControl(stmts[0]) {
		return &SQLError{Msg: "a named statement can't control the transaction"}
	}
	return nil
}

// EncodeJSON is json.Marshal without HTML escaping: a "<" in a value stays
// one byte, not six ("<"). What a database answers is JSON for
// clients, never HTML, and is counted at this, its real size.
func EncodeJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
