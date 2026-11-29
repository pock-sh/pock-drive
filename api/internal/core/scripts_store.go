package core

// Workstream F1: drive.store (spec S-18). What a binding's runs remember
// between runs. A value a tainted run writes is marked beyond and read back
// only by tainted runs (scripts_taint.go; review A, store laundering).
//
// between runs: JSON values under short keys, per binding, within quotas.
// Right `store`, no scope. A run with a person may change it only if the
// person could leave a file in the bound folder (Write there), unless the
// script holds drive.write_beyond_caller on the binding; reading it needs
// nothing more than the run. No events (R1, R3: a store write is seen by
// no one but later runs of the binding and admins). Admins read and clear
// it (ScriptStore, ClearScriptStoreKey).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pock-sh/pock-drive/api/internal/scriptexec"
)

func init() {
	registerOp("drive.store.get", opStoreGet, nil)
	registerOp("drive.store.set", opStoreSet, planStoreSet)
	registerOp("drive.store.delete", opStoreDelete, planStoreDelete)
	registerOp("drive.store.list", opStoreList, nil)
}

const (
	storeMaxKeys  = 128
	storeMaxBytes = 256 << 10
	storeMaxValue = 64 << 10
)

var storeKey = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,100}$`)

var (
	errStoreKey    = hostErr(scriptexec.CodeInvalid, "a key is 1 to 100 letters, digits or _ . : / -")
	errStoreNobind = hostErr(scriptexec.CodeUnavailable, "this run has no binding to remember things for")
)

// storeEntry is one remembered value. In a preview, a planned set (value)
// or delete (value nil).
type storeEntry struct {
	value     json.RawMessage
	size      int
	updatedAt time.Time
}

// previewStores: what each preview has planned to remember, by run, seen
// by its later drive.store reads (spec S-19). An entry goes when its host
// does.
var previewStores sync.Map // run id -> *previewStore

type previewStore struct {
	mu   sync.Mutex
	keys map[string]*storeEntry
}

func (h *scriptHost) plannedStore() *previewStore {
	if v, ok := previewStores.Load(h.run); ok {
		return v.(*previewStore)
	}
	p := &previewStore{keys: map[string]*storeEntry{}}
	if v, loaded := previewStores.LoadOrStore(h.run, p); loaded {
		return v.(*previewStore)
	}
	runtime.AddCleanup(h, func(id uuid.UUID) { previewStores.Delete(id) }, h.run)
	return p
}

func (h *scriptHost) storeBinding() (uuid.UUID, *scriptexec.HostError) {
	if h.as.Cause == nil || h.as.Cause.BindingID == nil {
		return uuid.Nil, errStoreNobind
	}
	return *h.as.Cause.BindingID, nil
}

func argStoreKey(a []json.RawMessage) (string, *scriptexec.HostError) {
	var k string
	if len(a) < 1 || json.Unmarshal(a[0], &k) != nil || !storeKey.MatchString(k) {
		return "", errStoreKey
	}
	return k, nil
}

// storeRows: the binding's remembered values, by key (and in a preview,
// what it planned over them).
func (h *scriptHost) storeRows(ctx context.Context, binding uuid.UUID, prefix string, values bool) (map[string]*storeEntry, error) {
	col := "NULL::jsonb"
	if values {
		col = "value"
	}
	rows, err := h.s.DB.Query(ctx, `SELECT key, `+col+`, size, updated_at FROM script_store WHERE binding_id = $1 AND starts_with(key, $2)
		AND (NOT beyond OR $3)`, binding, prefix, h.tainted)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*storeEntry{}
	for rows.Next() {
		var k string
		var en storeEntry
		var v []byte
		if err := rows.Scan(&k, &v, &en.size, &en.updatedAt); err != nil {
			return nil, err
		}
		en.value = v
		out[k] = &en
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if h.preview {
		p := h.plannedStore()
		p.mu.Lock()
		defer p.mu.Unlock()
		for k, en := range p.keys {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			if en.value == nil {
				delete(out, k)
			} else {
				out[k] = en
			}
		}
	}
	return out, nil
}

func opStoreGet(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	binding, herr := h.storeBinding()
	if herr != nil {
		return nil, herr
	}
	k, herr := argStoreKey(e.Args)
	if herr != nil {
		return nil, herr
	}
	if h.preview {
		p := h.plannedStore()
		p.mu.Lock()
		en, ok := p.keys[k]
		p.mu.Unlock()
		if ok {
			if en.value == nil {
				return []any{nil}, nil
			}
			return []any{en.value}, nil
		}
	}
	var v []byte
	err := h.s.DB.QueryRow(ctx, `SELECT value FROM script_store WHERE binding_id = $1 AND key = $2 AND (NOT beyond OR $3)`, binding, k, h.tainted).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return []any{nil}, nil
	}
	if err != nil {
		return nil, h.fail(err)
	}
	return []any{json.RawMessage(v)}, nil
}

func opStoreList(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	binding, herr := h.storeBinding()
	if herr != nil {
		return nil, herr
	}
	var o struct {
		Prefix string `json:"prefix"`
	}
	if len(e.Args) > 0 && string(e.Args[0]) != "null" {
		dec := json.NewDecoder(bytes.NewReader(e.Args[0]))
		dec.DisallowUnknownFields()
		if dec.Decode(&o) != nil || len(o.Prefix) > 100 {
			return nil, hostErr(scriptexec.CodeInvalid, "options are { prefix }")
		}
	}
	rows, err := h.storeRows(ctx, binding, o.Prefix, false)
	if err != nil {
		return nil, h.fail(err)
	}
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []any{}
	for _, k := range keys {
		out = append(out, map[string]any{"key": k, "size": rows[k].size, "updated_at": rows[k].updatedAt})
	}
	return []any{out}, nil
}

// storeWritable: the person running it could leave a file in the bound
// folder (spec S-18), unless the script may write beyond them there.
func (h *scriptHost) storeWritable(ctx context.Context) *scriptexec.HostError {
	ok, err := h.callerCould(ctx, h.anchor, func(c Can) bool { return c.Write }, []string{})
	if err != nil {
		return h.fail(err)
	}
	if !ok {
		return errNotHere("change what this script remembers here")
	}
	return nil
}

// storeValue: the value to remember, as stored (compact JSON).
func storeValue(a []json.RawMessage) (json.RawMessage, *scriptexec.HostError) {
	if len(a) < 2 || string(a[1]) == "null" {
		return nil, hostErr(scriptexec.CodeInvalid, "a value is needed (drive.store.delete forgets one)")
	}
	var b bytes.Buffer
	if err := json.Compact(&b, a[1]); err != nil {
		return nil, hostErr(scriptexec.CodeInvalid, "the value can't be remembered")
	}
	if b.Len() > storeMaxValue {
		return nil, hostErr(scriptexec.CodeQuota, "a remembered value is at most 64 KiB")
	}
	return b.Bytes(), nil
}

var errStoreFull = hostErr(scriptexec.CodeQuota, "this binding remembers at most 128 keys and 256 KiB")

// storeFits: with key set to size, the binding stays within its quotas.
func storeFits(rows map[string]*storeEntry, key string, size int) bool {
	n, total := 0, 0
	for k, en := range rows {
		if k == key {
			continue
		}
		n++
		total += en.size
	}
	return n+1 <= storeMaxKeys && total+size <= storeMaxBytes
}

type storeSet struct {
	binding uuid.UUID
	key     string
	value   json.RawMessage
}

func (h *scriptHost) checkStoreSet(ctx context.Context, e *OpEnv) (*storeSet, *scriptexec.HostError) {
	binding, herr := h.storeBinding()
	if herr != nil {
		return nil, herr
	}
	k, herr := argStoreKey(e.Args)
	if herr != nil {
		return nil, herr
	}
	v, herr := storeValue(e.Args)
	if herr != nil {
		return nil, herr
	}
	if herr := h.storeWritable(ctx); herr != nil {
		return nil, herr
	}
	return &storeSet{binding, k, v}, nil
}

func opStoreSet(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	c, herr := h.checkStoreSet(ctx, e)
	if herr != nil {
		return nil, herr
	}
	full := false
	err := pgx.BeginFunc(ctx, h.s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('script-store:' || $1::text, 0))`, c.binding); err != nil {
			return err
		}
		var n, total int
		// The quota as this run sees the store: a value it can't read
		// back (beyond, scripts_taint.go) isn't counted, so a refusal says
		// nothing of it.
		if err := tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(size), 0) FROM script_store WHERE binding_id = $1 AND key <> $2 AND (NOT beyond OR $3)`,
			c.binding, c.key, h.tainted).Scan(&n, &total); err != nil {
			return err
		}
		if n+1 > storeMaxKeys || total+len(c.value) > storeMaxBytes {
			full = true
			return nil
		}
		_, err := tx.Exec(ctx, `INSERT INTO script_store (binding_id, key, value, size, updated_by_run, beyond) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (binding_id, key) DO UPDATE SET value = excluded.value, size = excluded.size,
			updated_by_run = excluded.updated_by_run, updated_at = now(), beyond = excluded.beyond`, c.binding, c.key, []byte(c.value), len(c.value), h.run, h.tainted)
		return err
	})
	if err != nil {
		return nil, h.fail(err)
	}
	if full {
		return nil, errStoreFull
	}
	return []any{true}, nil
}

func planStoreSet(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	c, herr := h.checkStoreSet(ctx, e)
	if herr != nil {
		return nil, herr
	}
	rows, err := h.storeRows(ctx, c.binding, "", false)
	if err != nil {
		return nil, h.fail(err)
	}
	if !storeFits(rows, c.key, len(c.value)) {
		return nil, errStoreFull
	}
	p := h.plannedStore()
	p.mu.Lock()
	p.keys[c.key] = &storeEntry{value: c.value, size: len(c.value), updatedAt: time.Now()}
	p.mu.Unlock()
	e.Plan(PlanItem{Summary: "Remember a value under “" + c.key + "”"}, "")
	return []any{true}, nil
}

func (h *scriptHost) checkStoreDelete(ctx context.Context, e *OpEnv) (uuid.UUID, string, *scriptexec.HostError) {
	binding, herr := h.storeBinding()
	if herr != nil {
		return uuid.Nil, "", herr
	}
	k, herr := argStoreKey(e.Args)
	if herr != nil {
		return uuid.Nil, "", herr
	}
	if herr := h.storeWritable(ctx); herr != nil {
		return uuid.Nil, "", herr
	}
	return binding, k, nil
}

func opStoreDelete(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	binding, k, herr := h.checkStoreDelete(ctx, e)
	if herr != nil {
		return nil, herr
	}
	tag, err := h.s.DB.Exec(ctx, `DELETE FROM script_store WHERE binding_id = $1 AND key = $2 AND (NOT beyond OR $3)`, binding, k, h.tainted)
	if err != nil {
		return nil, h.fail(err)
	}
	return []any{tag.RowsAffected() > 0}, nil
}

func planStoreDelete(ctx context.Context, e *OpEnv) ([]any, *scriptexec.HostError) {
	h := e.H
	binding, k, herr := h.checkStoreDelete(ctx, e)
	if herr != nil {
		return nil, herr
	}
	rows, err := h.storeRows(ctx, binding, k, false)
	if err != nil {
		return nil, h.fail(err)
	}
	_, existed := rows[k]
	p := h.plannedStore()
	p.mu.Lock()
	p.keys[k] = &storeEntry{}
	p.mu.Unlock()
	e.Plan(PlanItem{Summary: "Forget the value under “" + k + "”"}, "")
	return []any{existed}, nil
}

// ---- admins ----

// ScriptStoreEntry is one remembered value, as an admin reads it.
type ScriptStoreEntry struct {
	Key          string          `json:"key"`
	Size         int             `json:"size"`
	UpdatedAt    time.Time       `json:"updated_at"`
	UpdatedByRun *uuid.UUID      `json:"updated_by_run"`
	Value        json.RawMessage `json:"value"`
	// Beyond: written by a tainted run; only tainted runs read it back.
	Beyond bool `json:"beyond"`
}

// ScriptStoreOut is a binding's store: its keys and the quota.
type ScriptStoreOut struct {
	Keys  []ScriptStoreEntry `json:"keys"`
	Total int                `json:"total"`
	Limit int                `json:"limit"`
}

func (s *Service) scriptBindingExists(ctx context.Context, id uuid.UUID) error {
	var ok bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM script_bindings WHERE id = $1)`, id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// ScriptStore is what a binding's runs remember (admins only).
func (s *Service) ScriptStore(ctx context.Context, a Actor, binding uuid.UUID) (*ScriptStoreOut, error) {
	if err := s.scriptAdmin(a); err != nil {
		return nil, err
	}
	if err := s.scriptBindingExists(ctx, binding); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT key, size, updated_at, updated_by_run, value, beyond FROM script_store WHERE binding_id = $1 ORDER BY key`, binding)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &ScriptStoreOut{Keys: []ScriptStoreEntry{}, Limit: storeMaxBytes}
	for rows.Next() {
		var en ScriptStoreEntry
		var v []byte
		if err := rows.Scan(&en.Key, &en.Size, &en.UpdatedAt, &en.UpdatedByRun, &v, &en.Beyond); err != nil {
			return nil, err
		}
		en.Value = v
		out.Total += en.Size
		out.Keys = append(out.Keys, en)
	}
	return out, rows.Err()
}

// ClearScriptStoreKey forgets one remembered value (admins only); a key
// that isn't there is not_found.
func (s *Service) ClearScriptStoreKey(ctx context.Context, a Actor, binding uuid.UUID, key string) error {
	if err := s.scriptAdmin(a); err != nil {
		return err
	}
	if !storeKey.MatchString(key) {
		return ErrNotFound
	}
	tag, err := s.DB.Exec(ctx, `DELETE FROM script_store WHERE binding_id = $1 AND key = $2`, binding, key)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
