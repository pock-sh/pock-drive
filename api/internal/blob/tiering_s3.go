package blob

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

const (
	// copyLimit is the largest object a single CopyObject can move.
	copyLimit = 5 << 30
	// copyPart is the multipart copy part size.
	copyPart = 512 << 20
)

type s3Tiering struct{ s *S3Store }

// Tiering is the real S3 implementation.
func (s *S3Store) Tiering() Tiering { return s3Tiering{s} }

// notFound: the key has no current object. On a versioned bucket a key whose
// current version is a delete marker answers MethodNotAllowed (405) to
// tagging, head, restore and copy calls rather than NoSuchKey, so that counts
// as missing too (the drive drops the row instead of retrying it forever).
func notFound(err error) bool {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NotFound", "NoSuchKey", "MethodNotAllowed":
			return true
		}
	}
	return false
}

func (t s3Tiering) Mark(ctx context.Context, key, tier string) error {
	_, err := t.s.client.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{
		Bucket: &t.s.bucket, Key: &key,
		Tagging: &types.Tagging{TagSet: []types.Tag{{Key: aws.String("drive-tier"), Value: aws.String(tier)}}},
	})
	if err != nil && notFound(err) {
		return ErrNotFound
	}
	return err
}

func (t s3Tiering) Unmark(ctx context.Context, key string) error {
	_, err := t.s.client.DeleteObjectTagging(ctx, &s3.DeleteObjectTaggingInput{Bucket: &t.s.bucket, Key: &key})
	if err != nil && notFound(err) {
		return ErrNotFound
	}
	return err
}

func (t s3Tiering) State(ctx context.Context, key string, _ Mark) (ObjectState, error) {
	out, err := t.s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &t.s.bucket, Key: &key})
	if err != nil {
		if notFound(err) {
			return ObjectState{}, ErrNotFound
		}
		return ObjectState{}, err
	}
	st := ObjectState{Class: ClassStandard}
	if out.StorageClass != "" {
		st.Class = string(out.StorageClass)
	}
	st.Restoring, st.RestoreExpires = parseRestore(aws.ToString(out.Restore))
	return st, nil
}

func (t s3Tiering) Restore(ctx context.Context, key string, days int, speed string) error {
	tier := types.TierStandard
	if speed == "bulk" || speed == "Bulk" {
		tier = types.TierBulk
	}
	_, err := t.s.client.RestoreObject(ctx, &s3.RestoreObjectInput{
		Bucket: &t.s.bucket, Key: &key,
		RestoreRequest: &types.RestoreRequest{
			Days:                 aws.Int32(int32(days)),
			GlacierJobParameters: &types.GlacierJobParameters{Tier: tier},
		},
	})
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && apiErr.ErrorCode() == "RestoreAlreadyInProgress" {
			return nil
		}
		if invalidState(err) {
			return ErrNotReadable
		}
		if notFound(err) {
			return ErrNotFound
		}
	}
	return err
}

// copySource is the CopySource value for a key: bucket/key, url-escaped.
func copySource(bucket, key string) string {
	return bucket + "/" + strings.ReplaceAll(strings.ReplaceAll(url.PathEscape(key), "%2F", "/"), "+", "%2B")
}

func invalidState(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == "InvalidObjectState"
}

// ToStandard copies the object onto itself in STANDARD. It neither pins the
// source to a version id nor deletes superseded versions: the drive's IAM user
// has no *Version permissions by design, and the bucket's 30-day
// noncurrent-version rule removes the old copy.
func (t s3Tiering) ToStandard(ctx context.Context, key string) (err error) {
	defer func() {
		switch {
		case err == nil, errors.Is(err, ErrNotFound):
		case invalidState(err):
			err = ErrNotReadable
		case notFound(err):
			err = ErrNotFound // gone, or a delete marker, by the time of the copy
		}
	}()
	if err := t.Unmark(ctx, key); err != nil {
		return err
	}
	head, err := t.s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &t.s.bucket, Key: &key})
	if err != nil {
		if notFound(err) {
			return ErrNotFound
		}
		return err
	}
	if !needsCopy(string(head.StorageClass)) {
		return nil
	}
	src := copySource(t.s.bucket, key)
	size := aws.ToInt64(head.ContentLength)
	if size <= copyLimit {
		_, err = t.s.client.CopyObject(ctx, &s3.CopyObjectInput{
			Bucket: &t.s.bucket, Key: &key, CopySource: &src,
			StorageClass:      types.StorageClassStandard,
			MetadataDirective: types.MetadataDirectiveCopy,
			TaggingDirective:  types.TaggingDirectiveReplace,
		})
		return err
	}
	return t.multipartCopy(ctx, key, src, size, copyPart, head.ContentType)
}

// multipartCopy copies src (a CopySource) to key in parts of part bytes.
func (t s3Tiering) multipartCopy(ctx context.Context, key, src string, size, part int64, contentType *string) (err error) {
	mp, err := t.s.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: &t.s.bucket, Key: &key, ContentType: contentType,
		StorageClass: types.StorageClassStandard,
	})
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// The caller's context may be what failed; abort regardless.
			_, _ = t.s.client.AbortMultipartUpload(context.WithoutCancel(ctx),
				&s3.AbortMultipartUploadInput{Bucket: &t.s.bucket, Key: &key, UploadId: mp.UploadId})
		}
	}()
	var parts []types.CompletedPart
	for i, rng := range copyRanges(size, part) {
		n := int32(i + 1)
		out, perr := t.s.client.UploadPartCopy(ctx, &s3.UploadPartCopyInput{
			Bucket: &t.s.bucket, Key: &key, UploadId: mp.UploadId,
			CopySource: &src, CopySourceRange: aws.String(rng), PartNumber: &n,
		})
		if perr != nil {
			return perr
		}
		if out.CopyPartResult == nil {
			return fmt.Errorf("blob: copy part %d returned no result", n)
		}
		parts = append(parts, types.CompletedPart{ETag: out.CopyPartResult.ETag, PartNumber: &n})
	}
	_, err = t.s.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &t.s.bucket, Key: &key, UploadId: mp.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	return err
}
