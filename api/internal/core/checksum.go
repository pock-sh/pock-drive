package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"

	"github.com/google/uuid"

	"github.com/pock-sh/pock-drive/api/internal/blob"
)

// A client's SHA-256 at upload complete (versions.claimed_sha256 and
// checksum_state, migration 0082).
//
// Storage can't attest it: uploads are presigned PUTs without checksum
// headers (the S3 store refuses them on presigned requests), so storage holds
// no SHA-256 of its own to compare. Instead:
//   - A single-PUT upload (at most ChecksumVerifyMax) is read back in full
//     before it is published. Its object can't change after the PUT
//     (If-None-Match: *). A match is "verified" and becomes the version's
//     sha256; a mismatch is 422 checksum_mismatch and nothing is published.
//   - A multipart upload is published "claimed"; the worker's extract, which
//     reads every byte anyway, sets "verified" or "mismatch" and emits
//     file.checksum_verified / file.checksum_mismatch.
// A claim alone never becomes sha256, so the upload pre-check (which trusts
// only sha256) can't be fooled into "present" by a client's say-so.

// ChecksumVerifyMax is the largest upload checked at complete: every
// single-PUT upload.
const ChecksumVerifyMax = singleUploadMax

// ErrChecksum: the bytes stored don't have the SHA-256 the client sent.
var ErrChecksum = errors.New("checksum_mismatch")

// ClaimUploadChecksum records (and, when it can, checks) the SHA-256 a
// client sends with complete, before the upload is published.
func (s *Service) ClaimUploadChecksum(ctx context.Context, a Actor, uploadID uuid.UUID, sum string) error {
	if _, ok := s.hostGetUpload(a, uploadID); ok {
		return nil
	}
	sum = strings.ToLower(strings.TrimSpace(sum))
	if b, err := hex.DecodeString(sum); err != nil || len(b) != sha256.Size {
		return &Error{Code: ErrInvalid, Msg: "sha256 must be 64 hex digits", Extra: map[string]any{"field": "sha256"}}
	}
	p, status, err := s.loadUpload(ctx, s.DB, a, uploadID)
	if err != nil {
		return err
	}
	if status != "pending" {
		return nil // completing twice is safe; complete answers as before
	}
	if p.multipartID != nil || p.size > ChecksumVerifyMax {
		_, err := s.DB.Exec(ctx, `UPDATE versions SET claimed_sha256 = $2, checksum_state = 'claimed'
			WHERE id = $1 AND status = 'pending'`, uploadID, sum)
		return err
	}
	got, ok, err := s.objectSHA256(ctx, p.key, p.size)
	if err != nil || !ok {
		return err // not uploaded (yet) or the wrong size: complete says which
	}
	if got != sum {
		if _, err := s.DB.Exec(ctx, `UPDATE versions SET claimed_sha256 = $2, checksum_state = 'mismatch'
			WHERE id = $1 AND status = 'pending'`, uploadID, sum); err != nil {
			return err
		}
		return &Error{Code: ErrChecksum, Msg: "the uploaded bytes don't have the SHA-256 you sent; nothing was published. Delete this upload and start again",
			Extra: map[string]any{"field": "sha256", "stored_sha256": got}}
	}
	_, err = s.DB.Exec(ctx, `UPDATE versions SET claimed_sha256 = $2, checksum_state = 'verified', sha256 = $2
		WHERE id = $1 AND status = 'pending'`, uploadID, sum)
	return err
}

// objectSHA256 reads an object of the expected size and hashes it; ok is
// false when it isn't stored or is another size.
func (s *Service) objectSHA256(ctx context.Context, key string, size int64) (string, bool, error) {
	rc, err := s.Blob.Open(ctx, key)
	if errors.Is(err, blob.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer rc.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(rc, size+1))
	if err != nil {
		return "", false, err
	}
	if n != size {
		return "", false, nil
	}
	return hex.EncodeToString(h.Sum(nil)), true, nil
}
