package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"

	"github.com/google/uuid"
)

// The one way a database request's body is read, over HTTP and MCP alike
// (docs/databases.md, "Limits and configuration"): DecodeDatabaseRequest.
// Nothing reads or decodes a database body before it:
//
//   - The raw bytes are capped first (DatabaseLimits.BodyBytes): a larger
//     body is refused (413 request_too_large) after reading at most one
//     byte past the cap, before anything is decoded.
//   - Params and param sets stay json.RawMessage (the request types say
//     so), so nothing becomes Go maps before core's MaxParamsBytes check
//     and the job-size arithmetic (databases_ops.go).
//   - The items decoding would put in Go slices are counted before decoding
//     (DatabaseLimits.maxListItems): a body of a million empty objects is
//     refused, not expanded into a million structs.
//   - The caller's right on the node is checked before the slot is taken
//     (DatabaseAccess): a caller without access never holds a slot.
//   - It is decoded holding the request's slot (DBSlot), so concurrent
//     decoding is bounded by the gates as the work is.

// ErrRequestTooLarge: a database request body over the cap (413).
var ErrRequestTooLarge = errors.New("request_too_large")

// DBSlot is the gate a request's body is decoded under: its kind's own.
type DBSlot int

const (
	// DBSlotNone: no slot (a body with no list in it: settings).
	DBSlotNone DBSlot = iota
	// DBSlotRead: a read slot (DRIVE_DATABASES_READS): query, rows.
	DBSlotRead
	// DBSlotWrite: a copy slot (DRIVE_DATABASES_COPIES): transactions,
	// edits, migrations, statements, create.
	DBSlotWrite
)

// DBRight is the right on its node a database request needs: the same
// check its work starts with, made before its body takes a slot
// (DatabaseAccess).
type DBRight int

const (
	// DBRightNone: nothing checked before the body (a request with no slot).
	DBRightNone DBRight = iota
	// DBRightRead: read the database (query, rows).
	DBRightRead
	// DBRightWrite: edit it (transactions).
	DBRightWrite
	// DBRightManage: the database-manage right (statements, migrations).
	DBRightManage
	// DBRightUpload: upload to the folder (create).
	DBRightUpload
	// DBRightEditRows: read it and edit its rows under some setting (edits;
	// whether its settings allow it comes with the work).
	DBRightEditRows
)

// dbEditRowsRight is what DatabaseEdits needs before it reads the
// database's settings: read, and write or the manage right (DBCan.EditRows
// under the most open setting).
func dbEditRowsRight(a Actor, c Can) bool {
	return c.Read && (c.Write || dbManageRight(a, c))
}

// DatabaseAccess checks a's right on node id: what the request's own work
// checks first (dbRequire, or the folder for a create).
func (s *Service) DatabaseAccess(ctx context.Context, a Actor, id uuid.UUID, right DBRight) error {
	var err error
	switch right {
	case DBRightRead:
		_, err = s.dbRequire(ctx, a, id, func(c Can) bool { return c.Read })
	case DBRightWrite:
		_, err = s.dbRequire(ctx, a, id, func(c Can) bool { return c.Write })
	case DBRightManage:
		_, err = s.dbRequire(ctx, a, id, func(c Can) bool { return dbManageRight(a, c) })
	case DBRightEditRows:
		_, err = s.dbRequire(ctx, a, id, func(c Can) bool { return dbEditRowsRight(a, c) })
	case DBRightUpload:
		if err = s.dbOn(); err == nil {
			_, err = s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Upload })
		}
	}
	return err
}

// dbBodyRoom is what a body holds besides its params: SQL (a query, a
// migration or schema script), registered statements, and the JSON around
// them.
const dbBodyRoom = 768 << 10

// dbBodyMax is the cap's ceiling: 1 MiB, the HTTP API's body limit.
const dbBodyMax = 1 << 20

// BodyBytes is the most a database request body may hold:
// DRIVE_DATABASES_MAX_PARAMS_BYTES plus 768 KiB of room (SQL, statements,
// the JSON envelope), at most 1 MiB. With the default 256 KiB of params it
// is 1 MiB exactly; a smaller params limit lowers it. A SQL text or script
// (at most 1 MiB on its own) shares the body with everything else.
func (l DatabaseLimits) BodyBytes() int64 {
	p := l.MaxParamsBytes
	if p <= 0 {
		p = DefaultDatabaseLimits().MaxParamsBytes
	}
	return min(int64(dbBodyMax), int64(p)+dbBodyRoom)
}

// dbListRoom: list items a registry (statements, operations, their steps,
// params and principals) may add beyond a transaction's or an edit list's.
const dbListRoom = 10_000

// maxListItems bounds the items one body may decode into Go slices (and
// maps): a transaction's calls (max_statements) and param sets
// (max_bulk), or an edit list, plus dbListRoom. At ~100 bytes a decoded
// item that is about 1.5 MiB however the body is shaped.
func (l DatabaseLimits) maxListItems() int {
	def := DefaultDatabaseLimits()
	st, bulk := l.MaxStatements, l.MaxBulk
	if st <= 0 {
		st = def.MaxStatements
	}
	if bulk <= 0 {
		bulk = def.MaxBulk
	}
	return st + max(bulk, max(st, 500)) + dbListRoom
}

// DBBodyTooLarge is the refusal of a body over limit bytes.
func DBBodyTooLarge(limit int64) error {
	return errf(ErrRequestTooLarge, fmt.Sprintf("the request is over %d bytes, the limit for a database request", limit))
}

// DecodeDatabaseRequest reads a database request's body (an HTTP body, or
// an MCP tool call's arguments) into v, which must keep params and param
// sets as json.RawMessage. See above for the order of its checks. While
// DRIVE_DATABASES is off it reads nothing and answers 404.
//
// access checks the caller's right on the request's node (DatabaseAccess)
// before a slot is taken, so a caller without access never holds one: it
// runs after the body is read and capped (its bytes are bounded already)
// and before the slot, the list count and the decoding (which stay under
// the slot). It is skipped when there is no slot to take; the work checks
// the right again in any case.
func (s *Service) DecodeDatabaseRequest(ctx context.Context, a Actor, slot DBSlot, access func(context.Context) error, body io.Reader, v any) error {
	if err := s.dbOn(); err != nil {
		return err
	}
	d := s.Databases
	limit := d.Limits.BodyBytes()
	var raw []byte
	if body != nil {
		b, err := io.ReadAll(io.LimitReader(body, limit+1))
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return DBBodyTooLarge(limit)
			}
			return errf(ErrInvalid, "reading the request: "+err.Error())
		}
		if int64(len(b)) > limit {
			return DBBodyTooLarge(limit)
		}
		raw = bytes.TrimSpace(b)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil // no body: v keeps its zero value
	}
	// A Databases not made by NewDatabases (unit tests) has no gates.
	var gate *dbGate
	switch slot {
	case DBSlotRead:
		gate = d.reads
	case DBSlotWrite:
		gate = d.copies
	}
	if gate != nil {
		if access != nil {
			if err := access(ctx); err != nil {
				return err
			}
		}
		// The request's own slot from here on (take): the work after
		// decoding reuses it rather than queueing again.
		release, err := gate.take(ctx, dbActorKey(a))
		if err != nil {
			return err
		}
		defer release()
	}
	if n := d.Limits.maxListItems(); dbListItemsOver(raw, reflect.TypeOf(v), n) {
		return errf(ErrRequestTooLarge, fmt.Sprintf("the request has over %d list items, the limit for a database request", n))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errf(ErrInvalid, "invalid JSON body: "+err.Error())
	}
	return nil
}

var (
	rawMessageType   = reflect.TypeFor[json.RawMessage]()
	errDBListTooLong = errors.New("too many list items")
)

// dbListItemsOver walks raw alongside t (what it decodes into) and reports
// whether decoding would put more than n items into Go slices and maps.
// Values that decode as json.RawMessage, unknown fields and values of the
// wrong type are skipped: decoding does not expand them either. It does
// not judge the JSON: a malformed body is the decoder's to refuse.
func dbListItemsOver(raw []byte, t reflect.Type, n int) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	left := n
	return errors.Is(dbWalk(dec, t, &left), errDBListTooLong)
}

func dbWalk(dec *json.Decoder, t reflect.Type, left *int) error {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == rawMessageType {
		return dbSkip(dec)
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil // a scalar
	}
	item := func() error {
		if *left--; *left < 0 {
			return errDBListTooLong
		}
		return nil
	}
	switch d {
	case '[':
		var elem reflect.Type // nil: not decoded into a slice
		if t != nil {
			switch t.Kind() {
			case reflect.Slice, reflect.Array:
				elem = t.Elem()
			case reflect.Interface:
				elem = t
			}
		}
		for dec.More() {
			if elem == nil {
				if err := dbSkip(dec); err != nil {
					return err
				}
				continue
			}
			if err := item(); err != nil {
				return err
			}
			if err := dbWalk(dec, elem, left); err != nil {
				return err
			}
		}
	case '{':
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return err
			}
			key, _ := k.(string)
			var ft reflect.Type
			if t != nil {
				switch t.Kind() {
				case reflect.Struct:
					ft = dbField(t, key)
				case reflect.Map:
					ft = t.Elem()
				case reflect.Interface:
					ft = t
				}
				if ft != nil && t.Kind() != reflect.Struct {
					if err := item(); err != nil {
						return err
					}
				}
			}
			if ft == nil {
				err = dbSkip(dec)
			} else {
				err = dbWalk(dec, ft, left)
			}
			if err != nil {
				return err
			}
		}
	}
	_, err = dec.Token() // the closing delimiter
	return err
}

// dbField is the type of t's field that key decodes into (as
// encoding/json matches it: the exact name, else case-insensitively), or
// nil for none.
func dbField(t reflect.Type, key string) reflect.Type {
	var fold reflect.Type
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name := f.Name
		if tag, ok := f.Tag.Lookup("json"); ok {
			tn, _, _ := strings.Cut(tag, ",")
			if tn == "-" {
				continue
			}
			if tn != "" {
				name = tn
			}
		}
		if name == key {
			return f.Type
		}
		if fold == nil && strings.EqualFold(name, key) {
			fold = f.Type
		}
	}
	return fold
}

// dbSkip passes over one value.
func dbSkip(dec *json.Decoder) error {
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			if d == '{' || d == '[' {
				depth++
			} else {
				depth--
			}
		}
		if depth == 0 {
			return nil
		}
	}
}
