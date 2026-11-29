package blob

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/smithy-go"
)

// S3 storage classes the drive moves objects between.
const (
	ClassStandard = "STANDARD"
	ClassArchive  = "GLACIER_IR"
	ClassDeep     = "DEEP_ARCHIVE"
)

// ClassFor is the storage class a tier lives in; "" for an unknown tier.
func ClassFor(tier string) string {
	switch tier {
	case "archive":
		return ClassArchive
	case "deep":
		return ClassDeep
	}
	return ""
}

// ErrorCode names the class of a storage error, so a caller can tell storage
// failing the same way every time (a misconfigured bucket) from scattered
// failures: the S3 error code when there is one (AccessDenied, ...), else
// "timeout", else the innermost error's type.
func ErrorCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	for u := errors.Unwrap(err); u != nil; u = errors.Unwrap(err) {
		err = u
	}
	return fmt.Sprintf("%T", err)
}

// ErrNotReadable means the object is archived and has not been restored.
var ErrNotReadable = errors.New("blob: object is archived and not restored")

// needsCopy reports whether an object in this class must be copied to reach
// STANDARD (an empty class means STANDARD).
func needsCopy(class string) bool { return class != "" && class != ClassStandard }

// Mark is what the drive believes about an object (its object_tiers row).
type Mark struct {
	Tier               string
	SetAt              time.Time
	RestoreRequestedAt *time.Time
	RestoreDays        int
}

// ObjectState is what storage says about an object.
type ObjectState struct {
	Class          string     // STANDARD when storage reports none
	Restoring      bool       // a restore is in progress
	RestoreExpires *time.Time // set when a restored copy is readable
}

// Tiering is the storage side of archive tiers: a tag the bucket's lifecycle
// rules act on, the object's real class and restore state, and the calls that
// bring an object back.
type Tiering interface {
	// Mark tags the object with its tier (idempotent).
	Mark(ctx context.Context, key, tier string) error
	// Unmark removes the tier tag (idempotent).
	Unmark(ctx context.Context, key string) error
	// State reports the object's class and restore status; ErrNotFound when
	// the object is gone. m is what the drive believes (emulation only).
	State(ctx context.Context, key string, m Mark) (ObjectState, error)
	// Restore asks for a temporary readable copy; "already in progress" is
	// success. ErrNotReadable means the object is not in a class that needs a
	// restore; callers treat that as "nothing to restore".
	Restore(ctx context.Context, key string, days int, speed string) error
	// ToStandard moves the object back to STANDARD for good (a no-op when it
	// already is). ErrNotReadable when it is archived and not yet restored.
	ToStandard(ctx context.Context, key string) error
}

// parseRestore reads an x-amz-restore header value.
func parseRestore(h string) (restoring bool, expires *time.Time) {
	if strings.Contains(h, `ongoing-request="true"`) {
		return true, nil
	}
	if !strings.Contains(h, `ongoing-request="false"`) {
		return false, nil
	}
	const k = `expiry-date="`
	i := strings.Index(h, k)
	if i < 0 {
		return false, nil
	}
	rest := h[i+len(k):]
	j := strings.Index(rest, `"`)
	if j < 0 {
		return false, nil
	}
	t, err := time.Parse(time.RFC1123, rest[:j])
	if err != nil {
		return false, nil
	}
	t = t.UTC()
	return false, &t
}

// copyRanges splits size bytes into "bytes=a-b" ranges of at most part bytes.
func copyRanges(size, part int64) []string {
	var out []string
	for off := int64(0); off < size; off += part {
		end := off + part - 1
		if end > size-1 {
			end = size - 1
		}
		out = append(out, fmt.Sprintf("bytes=%d-%d", off, end))
	}
	return out
}
