// Package blob is the S3 object store: signed browser URLs for bytes, and the
// few server-side calls (multipart bookkeeping, HEAD, delete).
package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

type S3Store struct {
	client  *s3.Client
	presign *s3.PresignClient
	bucket  string
}

type Options struct {
	Endpoint, Region, Bucket, AccessKey, SecretKey string
	PathStyle                                      bool
}

func New(ctx context.Context, o Options) (*S3Store, error) {
	var loadOpts []func(*awsconfig.LoadOptions) error
	loadOpts = append(loadOpts, awsconfig.WithRegion(o.Region))
	if o.AccessKey != "" {
		loadOpts = append(loadOpts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(o.AccessKey, o.SecretKey, "")))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, loadOpts...)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(cfg, func(so *s3.Options) {
		if o.Endpoint != "" {
			so.BaseEndpoint = aws.String(o.Endpoint)
		}
		so.UsePathStyle = o.PathStyle
		// RustFS and other S3-compatibles reject the newer default checksums
		// on presigned PUTs; only send them when the operation requires it.
		so.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		so.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &S3Store{client: client, presign: s3.NewPresignClient(client), bucket: o.Bucket}, nil
}

// EnsureBucket creates the bucket when missing (local/dev) and applies the
// CORS rule browsers need for direct uploads from origin.
func (s *S3Store) EnsureBucket(ctx context.Context, origins []string) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &s.bucket})
	if err != nil {
		if _, cerr := s.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &s.bucket}); cerr != nil {
			var owned *types.BucketAlreadyOwnedByYou
			if !errors.As(cerr, &owned) {
				return fmt.Errorf("create bucket: %w", cerr)
			}
		}
	}
	_, err = s.client.PutBucketCors(ctx, &s3.PutBucketCorsInput{
		Bucket: &s.bucket,
		CORSConfiguration: &types.CORSConfiguration{CORSRules: []types.CORSRule{{
			AllowedOrigins: origins,
			AllowedMethods: []string{"GET", "PUT", "HEAD"},
			AllowedHeaders: []string{"*"},
			// Content-Range and Accept-Ranges: readers that fetch byte ranges (rosetta's resolver in a worker,
			// following /api/v1/files/… to here) must see which range came back.
			ExposeHeaders: []string{"ETag", "Content-Range", "Content-Length", "Accept-Ranges"},
			MaxAgeSeconds: aws.Int32(3600),
		}}},
	})
	if err != nil {
		return fmt.Errorf("put bucket cors: %w", err)
	}
	return nil
}

func (s *S3Store) Ping(ctx context.Context) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &s.bucket})
	return err
}

// PresignPut returns a URL the browser PUTs a whole object to.
func (s *S3Store) PresignPut(ctx context.Context, key, contentType string, size int64, ttl time.Duration) (string, error) {
	req, err := s.presign.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:        &s.bucket,
		Key:           &key,
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(size),
		IfNoneMatch:   aws.String("*"),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", err
	}
	return req.URL, nil
}

func (s *S3Store) CreateMultipart(ctx context.Context, key, contentType string) (string, error) {
	out, err := s.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: &s.bucket, Key: &key, ContentType: aws.String(contentType),
	})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.UploadId), nil
}

func (s *S3Store) PresignPart(ctx context.Context, key, uploadID string, part int32, ttl time.Duration) (string, error) {
	req, err := s.presign.PresignUploadPart(ctx, &s3.UploadPartInput{
		Bucket: &s.bucket, Key: &key, UploadId: &uploadID, PartNumber: aws.Int32(part),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", err
	}
	return req.URL, nil
}

type Part struct {
	Number int32  `json:"number"`
	ETag   string `json:"etag"`
	Size   int64  `json:"size,omitempty"`
}

// ErrNoUpload means the multipart upload is gone: completed or aborted.
var ErrNoUpload = errors.New("multipart upload not found")

// ListParts returns every part storage holds for an upload, in order.
func (s *S3Store) ListParts(ctx context.Context, key, uploadID string) ([]Part, error) {
	var out []Part
	var marker *string
	for {
		page, err := s.client.ListParts(ctx, &s3.ListPartsInput{
			Bucket: &s.bucket, Key: &key, UploadId: &uploadID, PartNumberMarker: marker, MaxParts: aws.Int32(1000),
		})
		if err != nil {
			var apiErr smithy.APIError
			if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchUpload" {
				return nil, ErrNoUpload
			}
			return nil, err
		}
		for _, p := range page.Parts {
			out = append(out, Part{Number: aws.ToInt32(p.PartNumber), ETag: aws.ToString(p.ETag), Size: aws.ToInt64(p.Size)})
		}
		if !aws.ToBool(page.IsTruncated) || page.NextPartNumberMarker == nil || aws.ToString(page.NextPartNumberMarker) == aws.ToString(marker) {
			return out, nil
		}
		marker = page.NextPartNumberMarker
	}
}

func (s *S3Store) CompleteMultipart(ctx context.Context, key, uploadID string, parts []Part) error {
	cp := make([]types.CompletedPart, len(parts))
	for i, p := range parts {
		cp[i] = types.CompletedPart{PartNumber: aws.Int32(p.Number), ETag: aws.String(p.ETag)}
	}
	_, err := s.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &s.bucket, Key: &key, UploadId: &uploadID,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: cp},
	})
	return err
}

func (s *S3Store) AbortMultipart(ctx context.Context, key, uploadID string) error {
	_, err := s.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: &s.bucket, Key: &key, UploadId: &uploadID,
	})
	return err
}

// Size returns the object's length, or ErrNotFound.
func (s *S3Store) Size(ctx context.Context, key string) (int64, error) {
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && (apiErr.ErrorCode() == "NotFound" || apiErr.ErrorCode() == "NoSuchKey") {
			return 0, ErrNotFound
		}
		return 0, err
	}
	return aws.ToInt64(out.ContentLength), nil
}

var ErrNotFound = errors.New("object not found")

// Open streams an object (server-side reads such as zip downloads).
func (s *S3Store) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

// Ranged is an object read, whole or one byte range.
type Ranged struct {
	Body         io.ReadCloser
	Length       int64  // bytes in Body
	ContentRange string // "bytes a-b/total" for a range read, else ""
}

// OpenRange streams an object or one HTTP byte range of it ("bytes=a-b").
func (s *S3Store) OpenRange(ctx context.Context, key, rng string) (*Ranged, error) {
	in := &s3.GetObjectInput{Bucket: &s.bucket, Key: &key}
	if rng != "" {
		in.Range = &rng
	}
	out, err := s.client.GetObject(ctx, in)
	if err != nil {
		return nil, err
	}
	r := &Ranged{Body: out.Body}
	if out.ContentLength != nil {
		r.Length = *out.ContentLength
	}
	if out.ContentRange != nil {
		r.ContentRange = *out.ContentRange
	}
	return r, nil
}

// PresignGet returns a short-lived download URL. disposition is "inline" or
// "attachment"; the filename is RFC 5987 encoded.
func (s *S3Store) PresignGet(ctx context.Context, key, filename, contentType, disposition string, ttl time.Duration) (string, error) {
	if disposition != "attachment" {
		disposition = "inline"
	}
	cd := ContentDisposition(disposition, filename)
	in := &s3.GetObjectInput{
		Bucket:                     &s.bucket,
		Key:                        &key,
		ResponseContentDisposition: aws.String(cd),
	}
	if contentType != "" {
		in.ResponseContentType = aws.String(safeInlineType(contentType, disposition))
	}
	req, err := s.presign.PresignGetObject(ctx, in, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", err
	}
	return req.URL, nil
}

// ContentDisposition is the header value for a file name, with an ASCII
// fallback and the RFC 5987 UTF-8 form.
func ContentDisposition(disposition, filename string) string {
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, disposition, asciiFallback(filename), url.PathEscape(filename))
}

func (s *S3Store) PutSmall(ctx context.Context, key, contentType string, body []byte) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &s.bucket, Key: &key, ContentType: aws.String(contentType),
		Body: strings.NewReader(string(body)), ContentLength: aws.Int64(int64(len(body))),
	})
	return err
}

// PutReader uploads size bytes from body in one request, streaming them
// (the object is never all in memory). body must be seekable so the
// request can be signed and retried.
func (s *S3Store) PutReader(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &s.bucket, Key: &key, ContentType: aws.String(contentType),
		Body: body, ContentLength: aws.Int64(size),
	})
	return err
}

// CopyMultipartAbove and CopyPartSize shape Copy: S3 copies an object of up
// to 5 GiB in one call, a larger one only part by part. Tests lower them to
// exercise the part path with small objects.
var (
	CopyMultipartAbove int64 = copyLimit
	CopyPartSize       int64 = copyPart
)

// Copy duplicates the object at src to the new key dst without the bytes
// leaving storage (CopyObject, or UploadPartCopy above CopyMultipartAbove).
// The copy is in the default storage class.
func (s *S3Store) Copy(ctx context.Context, src, dst string, size int64) error {
	source := copySource(s.bucket, src)
	if size <= CopyMultipartAbove {
		_, err := s.client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: &s.bucket, Key: &dst, CopySource: &source,
			StorageClass: types.StorageClassStandard, MetadataDirective: types.MetadataDirectiveCopy})
		return err
	}
	head, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: &src})
	if err != nil {
		return err
	}
	return s3Tiering{s}.multipartCopy(ctx, dst, source, size, CopyPartSize, head.ContentType)
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: &key})
	return err
}

// Active content (HTML, SVG, JS) is never served inline with its real type:
// even on the storage origin it would run script on a page users trust.
func safeInlineType(ct, disposition string) string {
	if disposition == "attachment" {
		return ct
	}
	lc := strings.ToLower(ct)
	for _, bad := range []string{"html", "svg", "javascript", "xml", "xhtml"} {
		if strings.Contains(lc, bad) {
			return "text/plain; charset=utf-8"
		}
	}
	return ct
}

func asciiFallback(name string) string {
	b := make([]byte, 0, len(name))
	for _, r := range name {
		switch {
		case r == '"' || r == '\\':
			b = append(b, '_')
		case r < 0x20 || r > 0x7e:
			b = append(b, '_')
		default:
			b = append(b, byte(r))
		}
	}
	return string(b)
}
