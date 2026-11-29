package blob

import (
	"context"
	"io"
	"net/http"
	"time"
)

// Store is the pluggable object storage backend (local disk or S3-compatible).
type Store interface {
	EnsureBucket(ctx context.Context, origins []string) error
	Ping(ctx context.Context) error
	PresignPut(ctx context.Context, key, contentType string, size int64, ttl time.Duration) (string, error)
	CreateMultipart(ctx context.Context, key, contentType string) (string, error)
	PresignPart(ctx context.Context, key, uploadID string, part int32, ttl time.Duration) (string, error)
	UploadPart(ctx context.Context, key, uploadID string, part int32, body []byte) (string, error)
	ListParts(ctx context.Context, key, uploadID string) ([]Part, error)
	CompleteMultipart(ctx context.Context, key, uploadID string, parts []Part) error
	AbortMultipart(ctx context.Context, key, uploadID string) error
	Size(ctx context.Context, key string) (int64, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	OpenRange(ctx context.Context, key, rng string) (*Ranged, error)
	PresignGet(ctx context.Context, key, filename, contentType, disposition string, ttl time.Duration) (string, error)
	PutSmall(ctx context.Context, key, contentType string, body []byte) error
	PutReader(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64) error
	Copy(ctx context.Context, src, dst string, size int64) error
	Delete(ctx context.Context, key string) error
}

// SignedHandler is optionally implemented by backends (like DiskStore) that
// serve their own signed upload/download URLs through the API HTTP server.
type SignedHandler interface {
	HTTPHandler() http.Handler
}
