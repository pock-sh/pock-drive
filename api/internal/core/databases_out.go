package core

// Answers that carry a database's content (docs/databases.md, "Memory and
// time"). The drive never decodes what a database file holds: the worker
// renders it as final JSON (sqlexec, reply.go) under one reply cap, and
// these types write the drive's own small head (ids, versions, settings)
// and splice the worker's bytes in, straight to the writer. Encoding one of
// them with encoding/json would decode and re-escape those bytes (a
// json.RawMessage is compacted and HTML-escaped: "<" becomes six bytes), so
// MarshalJSON refuses: callers use WriteJSON.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// JSONWriter is an answer that writes itself.
type JSONWriter interface {
	WriteJSON(w io.Writer) error
}

var errUseWriteJSON = errors.New("core: a database answer is written with WriteJSON, not encoding/json")

// writeSpliced writes the object head (JSON of the drive's own fields)
// with members (worker-made object members, `"a":…,"b":…`) added at its
// end, then a newline.
func writeSpliced(w io.Writer, head any, members ...[]byte) error {
	var hb bytes.Buffer
	enc := json.NewEncoder(&hb)
	enc.SetEscapeHTML(false) // as the worker's part: "<" is one byte
	if err := enc.Encode(head); err != nil {
		return err
	}
	h := bytes.TrimSuffix(hb.Bytes(), []byte("\n"))
	if len(h) < 2 || h[len(h)-1] != '}' {
		return errors.New("core: a spliced head must be an object")
	}
	if _, err := w.Write(h[:len(h)-1]); err != nil {
		return err
	}
	first := len(h) == 2
	for _, m := range members {
		if len(m) == 0 {
			continue
		}
		if !first {
			if _, err := io.WriteString(w, ","); err != nil {
				return err
			}
		}
		first = false
		if _, err := w.Write(m); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, "}\n")
	return err
}

// member is `"name":` followed by raw (or empty when raw is).
func member(name string, raw []byte, empty string) []byte {
	if len(raw) == 0 {
		raw = []byte(empty)
	}
	out := make([]byte, 0, len(name)+3+len(raw))
	out = append(out, '"')
	out = append(out, name...)
	out = append(out, '"', ':')
	return append(out, raw...)
}

// WriteJSON: the head, then the worker's columns, rows and truncated.
func (o *DBQueryOut) WriteJSON(w io.Writer) error {
	return writeSpliced(w, struct {
		VersionID any `json:"version_id"`
		Limit     int `json:"limit"`
	}{o.VersionID, o.Limit}, o.Out)
}

func (o *DBQueryOut) MarshalJSON() ([]byte, error) { return nil, errUseWriteJSON }

// WriteJSON: the head, then the worker's table, columns, keys, rows, total.
func (o *DBRowsOut) WriteJSON(w io.Writer) error {
	return writeSpliced(w, struct {
		VersionID any `json:"version_id"`
		Offset    int `json:"offset"`
		Limit     int `json:"limit"`
	}{o.VersionID, o.Offset, o.Limit}, o.Out)
}

func (o *DBRowsOut) MarshalJSON() ([]byte, error) { return nil, errUseWriteJSON }

// dbInfoHead is DBInfo without its methods (the head encodes itself).
type dbInfoHead DBInfo

// WriteJSON: the drive's fields, then the worker's tables, user_version
// and application_id.
func (o *DBInfo) WriteJSON(w io.Writer) error {
	return writeSpliced(w, (*dbInfoHead)(o), o.Out)
}

func (o *DBInfo) MarshalJSON() ([]byte, error) { return nil, errUseWriteJSON }

type dbCommitHead DBCommit

// WriteJSON: the commit, then its statements as the worker made them (or
// as they were stored, for a replay).
func (c *DBCommit) WriteJSON(w io.Writer) error {
	return writeSpliced(w, (*dbCommitHead)(c), member("statements", c.Statements, "[]"))
}

func (c *DBCommit) MarshalJSON() ([]byte, error) { return nil, errUseWriteJSON }

// plainJSON is any other answer (no database content), written compact.
type plainJSON struct{ v any }

func (p plainJSON) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(p.v)
}

// AsJSONWriter is v as a JSONWriter: itself if it writes itself.
func AsJSONWriter(v any) JSONWriter {
	if jw, ok := v.(JSONWriter); ok {
		return jw
	}
	return plainJSON{v}
}
