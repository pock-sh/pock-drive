package blob

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// TestTieringLive runs the real S3 Tiering against a bucket. Nothing else
// exercises that code, so run it with the drive's own IAM user before the
// feature is switched on (docs/archive-tiers.md, rollout):
//
//	DRIVE_LIVE_S3_BUCKET=<bucket> DRIVE_S3_REGION=ap-southeast-2 \
//	  DRIVE_S3_ACCESS_KEY=... DRIVE_S3_SECRET_KEY=... \
//	  go test -count=1 -run TestTieringLive -v ./internal/blob/
//
// DRIVE_S3_ENDPOINT / DRIVE_S3_PATH_STYLE are read as the API reads them;
// without keys the default AWS credential chain is used. DRIVE_LIVE_S3_BIG=1
// adds an object just over 5 GiB (multipart upload, then a multipart copy).
// Everything it writes is under tiering-live-test/ and deleted at the end
// (on a versioned bucket the old versions go with the noncurrent rule).
func TestTieringLive(t *testing.T) {
	bucket := os.Getenv("DRIVE_LIVE_S3_BUCKET")
	if bucket == "" {
		t.Skip("DRIVE_LIVE_S3_BUCKET not set")
	}
	region := os.Getenv("DRIVE_S3_REGION")
	if region == "" {
		region = "ap-southeast-2"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	st, err := New(ctx, Options{Endpoint: os.Getenv("DRIVE_S3_ENDPOINT"), Region: region, Bucket: bucket,
		AccessKey: os.Getenv("DRIVE_S3_ACCESS_KEY"), SecretKey: os.Getenv("DRIVE_S3_SECRET_KEY"),
		PathStyle: os.Getenv("DRIVE_S3_PATH_STYLE") == "true"})
	if err != nil {
		t.Fatal(err)
	}
	tr := st.Tiering()
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	prefix := "tiering-live-test/" + hex.EncodeToString(id) + "/"
	var created []string
	t.Cleanup(func() {
		for _, k := range created {
			if err := st.Delete(context.Background(), k); err != nil {
				t.Errorf("clean up %s: %v", k, err)
			}
		}
	})
	head := func(key string) *s3.HeadObjectOutput {
		t.Helper()
		out, err := st.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &bucket, Key: &key})
		if err != nil {
			t.Fatalf("head %s: %v", key, err)
		}
		return out
	}
	put := func(key string, class types.StorageClass) {
		t.Helper()
		body := bytes.Repeat([]byte("drive tiering live test\n"), 8<<10) // ~192 KB
		if _, err := st.client.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: &key, Body: bytes.NewReader(body),
			ContentLength: aws.Int64(int64(len(body))), StorageClass: class}); err != nil {
			t.Fatalf("upload %s: %v", key, err)
		}
		created = append(created, key)
	}
	// standard checks the calls on an object in STANDARD.
	standard := func(key string) {
		t.Helper()
		if err := tr.Mark(ctx, key, "archive"); err != nil {
			t.Fatalf("Mark: %v", err)
		}
		if h := head(key); aws.ToInt32(h.TagCount) != 1 {
			t.Fatalf("tag count after Mark: %d", aws.ToInt32(h.TagCount))
		}
		if s, err := tr.State(ctx, key, Mark{}); err != nil || s.Class != ClassStandard || s.Restoring || s.RestoreExpires != nil {
			t.Fatalf("State: %+v %v", s, err)
		}
		if err := tr.Unmark(ctx, key); err != nil {
			t.Fatalf("Unmark: %v", err)
		}
		if h := head(key); aws.ToInt32(h.TagCount) != 0 {
			t.Fatalf("tag count after Unmark: %d", aws.ToInt32(h.TagCount))
		}
		before := head(key)
		if err := tr.ToStandard(ctx, key); err != nil {
			t.Fatalf("ToStandard: %v", err)
		}
		after := head(key)
		if aws.ToString(after.ETag) != aws.ToString(before.ETag) || !aws.ToTime(after.LastModified).Equal(aws.ToTime(before.LastModified)) ||
			aws.ToString(after.VersionId) != aws.ToString(before.VersionId) {
			t.Fatalf("ToStandard copied a STANDARD object: %v/%v → %v/%v", before.ETag, before.LastModified, after.ETag, after.LastModified)
		}
		if err := tr.Restore(ctx, key, 1, "standard"); !errors.Is(err, ErrNotReadable) {
			t.Fatalf("Restore on STANDARD: %v, want ErrNotReadable", err)
		}
	}

	t.Run("small", func(t *testing.T) {
		key := prefix + "small.bin"
		put(key, types.StorageClassStandard)
		standard(key)
	})

	t.Run("missing", func(t *testing.T) {
		key := prefix + "never-written.bin"
		if err := tr.Mark(ctx, key, "deep"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Mark: %v", err)
		}
		if _, err := tr.State(ctx, key, Mark{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("State: %v", err)
		}
		if err := tr.Unmark(ctx, key); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Unmark: %v", err)
		}
		// Deleted (a delete marker on a versioned bucket): missing as well.
		gone := prefix + "deleted.bin"
		put(gone, types.StorageClassStandard)
		if err := st.Delete(ctx, gone); err != nil {
			t.Fatal(err)
		}
		if err := tr.Mark(ctx, gone, "deep"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Mark on a deleted key: %v", err)
		}
		if _, err := tr.State(ctx, gone, Mark{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("State on a deleted key: %v", err)
		}
	})

	t.Run("archive_class_back", func(t *testing.T) {
		// An object already in GLACIER_IR (written there directly): moving it
		// back copies it into STANDARD.
		key := prefix + "ir.bin"
		put(key, types.StorageClassGlacierIr)
		if s, err := tr.State(ctx, key, Mark{}); err != nil || s.Class != ClassArchive {
			t.Fatalf("State: %+v %v", s, err)
		}
		if err := tr.ToStandard(ctx, key); err != nil {
			t.Fatalf("ToStandard: %v", err)
		}
		if s, err := tr.State(ctx, key, Mark{}); err != nil || s.Class != ClassStandard {
			t.Fatalf("State after ToStandard: %+v %v", s, err)
		}
	})

	t.Run("big", func(t *testing.T) {
		if os.Getenv("DRIVE_LIVE_S3_BIG") != "1" {
			t.Skip("DRIVE_LIVE_S3_BIG not set")
		}
		key := prefix + "big.bin"
		const part = 128 << 20
		const parts = 41 // 5.125 GiB, just over the single-copy limit
		buf := bytes.Repeat([]byte{0x5a}, part)
		mp, err := st.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &bucket, Key: &key,
			StorageClass: types.StorageClassGlacierIr})
		if err != nil {
			t.Fatal(err)
		}
		var done []types.CompletedPart
		for i := int32(1); i <= parts; i++ {
			n := i
			out, err := st.client.UploadPart(ctx, &s3.UploadPartInput{Bucket: &bucket, Key: &key, UploadId: mp.UploadId,
				PartNumber: &n, Body: bytes.NewReader(buf), ContentLength: aws.Int64(part)})
			if err != nil {
				_, _ = st.client.AbortMultipartUpload(context.Background(), &s3.AbortMultipartUploadInput{Bucket: &bucket, Key: &key, UploadId: mp.UploadId})
				t.Fatalf("part %d: %v", n, err)
			}
			done = append(done, types.CompletedPart{ETag: out.ETag, PartNumber: &n})
		}
		if _, err := st.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: &bucket, Key: &key, UploadId: mp.UploadId,
			MultipartUpload: &types.CompletedMultipartUpload{Parts: done}}); err != nil {
			t.Fatal(err)
		}
		created = append(created, key)
		if size := aws.ToInt64(head(key).ContentLength); size <= copyLimit {
			t.Fatalf("size %d is not over the single-copy limit", size)
		}
		// GLACIER_IR → STANDARD through the multipart copy, then the usual calls.
		if err := tr.ToStandard(ctx, key); err != nil {
			t.Fatalf("ToStandard (multipart copy): %v", err)
		}
		if h := head(key); aws.ToInt64(h.ContentLength) != part*parts || (h.StorageClass != "" && h.StorageClass != types.StorageClassStandard) {
			t.Fatalf("after copy: %d bytes, class %q", aws.ToInt64(h.ContentLength), h.StorageClass)
		}
		standard(key)
	})
}
