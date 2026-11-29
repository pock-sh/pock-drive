//go:build js

package sqlitedb

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type Mode int

const (
	Read Mode = iota
	Write
	Manage
)

func (m Mode) String() string {
	switch m {
	case Read:
		return "read"
	case Write:
		return "write"
	}
	return "manage"
}

type Limits struct {
	MaxBytes       int64
	Statement      time.Duration
	MaxRows        int
	MaxResultBytes int
	MaxValue       int
}

const DefaultMaxValue = 8 << 20

var (
	ErrNotDatabase    = errors.New("not a SQLite database")
	ErrTimeout        = errors.New("statement timed out")
	ErrFull           = errors.New("database is full")
	ErrNoMemory       = errors.New("the statement needed more memory than allowed")
	ErrTooBig         = errors.New("a string or BLOB is over the value size limit")
	ErrResultTooLarge = errors.New("one row is larger than the result size limit")
	ErrUnsupportedJS  = errors.New("per-file sqlite databases are unavailable in browser wasm")
)

type SQLError struct{ Msg string }

func (e *SQLError) Error() string { return e.Msg }

var Magic = []byte("SQLite format 3\x00")

type Blobs int

const (
	BlobsBase64 Blobs = iota
	BlobsSize
)

type Blob []byte

type BlobSize struct {
	Size int `json:"$blob_size"`
}

type Result struct {
	Columns         []string `json:"columns,omitempty"`
	Rows            [][]any  `json:"rows,omitempty"`
	Truncated       bool     `json:"truncated,omitempty"`
	Changes         int64    `json:"changes"`
	LastInsertRowID int64    `json:"last_insert_rowid"`
	Bytes           int      `json:"-"`
	JSON            []byte   `json:"-"`
	Count           int      `json:"-"`
}

type DB struct{}

func IsSQLite(_ string) bool                                                { return false }
func SetHeapLimit(_, _ int64) error                                         { return nil }
func MemoryUsed() int64                                                     { return 0 }
func MemoryHighwater() int64                                                { return 0 }
func HeapLimit() int64                                                      { return 0 }
func Open(_ context.Context, _ string, _ Mode, _ Limits, _ bool) (*DB, error) { return nil, ErrUnsupportedJS }
func (d *DB) Close() error                                                  { return nil }
func (d *DB) SetJSONRows(_ bool)                                            {}
func (d *DB) SetMaxResultBytes(_ int)                                       {}
func (d *DB) SetMaxRows(_ int)                                              {}
func (d *DB) Virtual(_ string) bool                                         { return false }
func (d *DB) Begin(_ context.Context) error                                 { return ErrUnsupportedJS }
func (d *DB) Commit(_ context.Context) error                                { return ErrUnsupportedJS }
func (d *DB) QuickCheck(_ context.Context) error                            { return ErrUnsupportedJS }
func (d *DB) Check(_ context.Context, _ string) error                       { return ErrUnsupportedJS }
func (d *DB) Init(_ context.Context) error                                  { return ErrUnsupportedJS }
func (d *DB) Select(_ context.Context, _ string, _ ...any) (*Result, error) { return nil, ErrUnsupportedJS }
func (d *DB) Query(_ context.Context, _ string, _ map[string]any, _ Blobs) (*Result, error) {
	return nil, ErrUnsupportedJS
}
func (d *DB) Exec(_ context.Context, _ string, _ map[string]any) (*Result, error) {
	return nil, ErrUnsupportedJS
}

func ParamNames(_ string) ([]string, error)    { return nil, nil }
func CheckReadOnly(_ string) error             { return nil }
func SplitScript(s string) ([]string, error)   { return []string{s}, nil }
func IsTransactionControl(_ string) bool       { return false }
func QuoteIdent(name string) string            { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }
func QuoteString(s string) string              { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
func SingleStatement(_ string) error           { return nil }
func EncodeJSON(v any) ([]byte, error)         { return json.Marshal(v) }
