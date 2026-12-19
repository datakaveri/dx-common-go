// Package s3 is the S3-compatible storage.Store driver: Amazon S3, MinIO, and
// anything else that speaks the S3 API.
//
// Most services do not import it directly: the stack's storage component opens
// it from configuration (`stack: storage: s3` or `minio`), and the service sees
// only storage.Store. It is exported so a service that needs S3-specific
// operations beyond storage.Store (delimiter hierarchy listing via ListLevel,
// or multipart uploads), or a custom profile, can use *Store directly.
//
// It wraps the internal S3 client so the AWS SDK appears only in internal
// dependencies and never in any platform package's exported API.
//
// Layer: L3 (driver).
package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	legacy "github.com/datakaveri/dx-common-go/drivers/s3/internal/s3"

	"github.com/datakaveri/dx-common-go/platform/storage"
)

// Config is the connection configuration. The keys match the older
// storage/s3 package, so an existing deployment's settings bind unchanged.
type Config struct {
	// Endpoint is the server address, e.g. "minio:9000" or a full URL. Empty
	// means Amazon S3 itself.
	Endpoint string `mapstructure:"endpoint"`
	// Region is the AWS signing region (defaults to "us-east-1" when empty
	// because the AWS SDK refuses to sign requests without one).
	Region string `mapstructure:"region"`
	// AccessKeyID is the static access key used to sign requests.
	AccessKeyID string `mapstructure:"access_key_id"`
	// SecretAccessKey is the static secret key paired with AccessKeyID.
	SecretAccessKey string `mapstructure:"secret_access_key"`
	// Bucket is the target bucket every Store operation addresses.
	Bucket string `mapstructure:"bucket"`
	// UseSSL selects https when Endpoint has no scheme.
	UseSSL bool `mapstructure:"use_ssl"`
	// ForcePathStyle addresses the bucket as a path ("host/bucket/key")
	// instead of a sub-domain. MinIO needs it.
	ForcePathStyle bool `mapstructure:"force_path_style"`
	// PublicEndpoint is the address presigned URLs name, for a service that
	// reaches the store at an address its users cannot (an in-cluster
	// http://minio:9000 behind a browser-facing host). Empty: presigned URLs
	// use Endpoint. The signature covers the host, so the URL must name the
	// address the client will call. Same key as the older storage/s3 package.
	PublicEndpoint string `mapstructure:"public_endpoint"`
}

// ListResult holds one hierarchy level returned by Store.ListLevel: the
// objects directly under the requested prefix and the sub-prefixes ("folders")
// grouped by delimiter.
type ListResult struct {
	// Objects are the objects directly beneath the requested prefix.
	Objects []storage.Object
	// Prefixes are the common sub-prefixes grouped by the delimiter.
	Prefixes []string
}

// CompletedPart identifies one finished part of a multipart upload passed to
// Store.CompleteMultipartUpload.
type CompletedPart struct {
	// PartNumber is the 1-based sequence number assigned when the part was uploaded.
	PartNumber int32
	// ETag is the version marker returned by S3 when the part was uploaded.
	ETag string
}

// MultipartUpload describes an in-progress multipart upload returned by
// Store.ListMultipartUploads.
type MultipartUpload struct {
	// Key is the target object key that will be created when the upload completes.
	Key string
	// UploadID is the backend-assigned identifier for this multipart upload.
	UploadID string
	// Initiated is the timestamp when the multipart upload was started.
	Initiated time.Time
}

// Store implements storage.Store over an S3-compatible backend and exposes
// S3-specific hierarchy listing (ListLevel) and multipart upload operations.
type Store struct {
	c *legacy.Client
}

var _ storage.Store = (*Store)(nil)

// Open builds the store. It does not dial: call Check to verify the bucket is
// reachable (the stack does, at start-up).
func Open(cfg Config) (*Store, error) {
	if cfg.Region == "" {
		// The AWS SDK refuses to sign without a region, and MinIO ignores it.
		cfg.Region = "us-east-1"
	}
	c, err := legacy.NewClient(legacy.Config{
		Endpoint: cfg.Endpoint, Region: cfg.Region,
		AccessKeyID: cfg.AccessKeyID, SecretAccessKey: cfg.SecretAccessKey,
		Bucket: cfg.Bucket, UseSSL: cfg.UseSSL, ForcePathStyle: cfg.ForcePathStyle,
		PublicEndpoint: cfg.PublicEndpoint,
	})
	if err != nil {
		return nil, err
	}
	return &Store{c: c}, nil
}

// Put implements storage.Store. A body of unknown size (-1) is read into
// memory first, because the S3 API needs the length up front.
func (s *Store) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if size < 0 {
		b, err := io.ReadAll(r)
		if err != nil {
			return fmt.Errorf("storage/s3: read body for %q: %w", key, err)
		}
		r, size = bytes.NewReader(b), int64(len(b))
	}
	return mapErr(s.c.PutObject(ctx, key, contentType, r, size))
}

// Get implements storage.Store.
func (s *Store) Get(ctx context.Context, key string) (io.ReadCloser, storage.Object, error) {
	rc, info, err := s.c.GetObject(ctx, key)
	return rc, object(info), mapErr(err)
}

// GetRange implements storage.Store.
func (s *Store) GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, storage.Object, error) {
	rc, info, err := s.c.GetObjectRange(ctx, key, offset, length)
	return rc, object(info), mapErr(err)
}

// Stat implements storage.Store.
func (s *Store) Stat(ctx context.Context, key string) (storage.Object, error) {
	info, err := s.c.HeadObject(ctx, key)
	return object(info), mapErr(err)
}

// Delete implements storage.Store.
func (s *Store) Delete(ctx context.Context, key string) error {
	return mapErr(s.c.DeleteObject(ctx, key))
}

// Copy implements storage.Store.
func (s *Store) Copy(ctx context.Context, src, dst string) error {
	return mapErr(s.c.CopyObject(ctx, src, dst))
}

// List implements storage.Store.
func (s *Store) List(ctx context.Context, prefix string) ([]storage.Object, error) {
	infos, err := s.c.ListObjects(ctx, prefix)
	if err != nil {
		return nil, mapErr(err)
	}
	return objects(infos), nil
}

// ListLevel lists one hierarchy level under prefix, paginating internally:
// the objects directly beneath it and the common prefixes delimiter groups the
// rest into. An empty delimiter defaults to "/".
func (s *Store) ListLevel(ctx context.Context, prefix, delimiter string) (ListResult, error) {
	infos, prefixes, err := s.c.ListLevel(ctx, prefix, delimiter)
	if err != nil {
		return ListResult{}, mapErr(err)
	}
	return ListResult{
		Objects:  objects(infos),
		Prefixes: prefixes,
	}, nil
}

// PresignGet implements storage.Store.
func (s *Store) PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error) {
	u, err := s.c.PresignGetURL(ctx, key, expiry)
	return u, mapErr(err)
}

// PresignPut implements storage.Store.
func (s *Store) PresignPut(ctx context.Context, key, contentType string, expiry time.Duration) (string, error) {
	u, err := s.c.PresignPutURL(ctx, key, contentType, expiry)
	return u, mapErr(err)
}

// InitiateMultipartUpload starts a multipart upload for key and returns its
// backend-assigned upload ID. Callers must either complete or abort the upload
// so uncompleted parts do not linger in the bucket.
func (s *Store) InitiateMultipartUpload(ctx context.Context, key, contentType string) (string, error) {
	id, err := s.c.InitiateMultipartUpload(ctx, key, contentType)
	return id, mapErr(err)
}

// UploadPart uploads one part of an in-progress multipart upload and returns
// its ETag. Pass size >= 0 when known so the body streams directly without
// buffering; a negative size is buffered in memory first so S3 can sign the
// request length.
func (s *Store) UploadPart(ctx context.Context, key, uploadID string, partNumber int32, body io.Reader, size int64) (string, error) {
	if size < 0 {
		b, err := io.ReadAll(body)
		if err != nil {
			return "", fmt.Errorf("storage/s3: read part %d for %q: %w", partNumber, key, err)
		}
		body, size = bytes.NewReader(b), int64(len(b))
	}
	etag, err := s.c.UploadPart(ctx, key, uploadID, partNumber, body, size)
	return etag, mapErr(err)
}

// PresignUploadPart returns a time-limited URL for uploading one part of an
// in-progress multipart upload directly from a client, using PublicEndpoint when
// configured.
func (s *Store) PresignUploadPart(ctx context.Context, key, uploadID string, partNumber int32, expiry time.Duration) (string, error) {
	u, err := s.c.PresignUploadPart(ctx, key, uploadID, partNumber, expiry)
	return u, mapErr(err)
}

// CompleteMultipartUpload assembles the uploaded parts into the final object at
// key.
func (s *Store) CompleteMultipartUpload(ctx context.Context, key, uploadID string, parts []CompletedPart) error {
	legacyParts := make([]legacy.CompletedPart, len(parts))
	for i, p := range parts {
		legacyParts[i] = legacy.CompletedPart{
			PartNumber: p.PartNumber,
			ETag:       p.ETag,
		}
	}
	return mapErr(s.c.CompleteMultipartUpload(ctx, key, uploadID, legacyParts))
}

// AbortMultipartUpload cancels an in-progress multipart upload and discards
// its uploaded parts.
func (s *Store) AbortMultipartUpload(ctx context.Context, key, uploadID string) error {
	return mapErr(s.c.AbortMultipartUpload(ctx, key, uploadID))
}

// ListMultipartUploads returns all in-progress multipart uploads in the bucket,
// paginating internally.
func (s *Store) ListMultipartUploads(ctx context.Context) ([]MultipartUpload, error) {
	uploads, err := s.c.ListMultipartUploads(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]MultipartUpload, 0, len(uploads))
	for _, u := range uploads {
		out = append(out, MultipartUpload{
			Key:       u.Key,
			UploadID:  u.UploadID,
			Initiated: u.Initiated,
		})
	}
	return out, nil
}

// Check implements storage.Store: the bucket must exist and be accessible.
func (s *Store) Check(ctx context.Context) error {
	return mapErr(s.c.HealthCheck(ctx))
}

// Close implements storage.Store. The S3 client holds no connection that
// needs releasing.
func (s *Store) Close() error { return nil }

func object(info *legacy.ObjectInfo) storage.Object {
	if info == nil {
		return storage.Object{}
	}
	return storage.Object{
		Key: info.Key, Size: info.Size, ContentType: info.ContentType,
		ETag: info.ETag, Modified: info.LastModified,
	}
}

func objects(infos []legacy.ObjectInfo) []storage.Object {
	out := make([]storage.Object, 0, len(infos))
	for i := range infos {
		out = append(out, object(&infos[i]))
	}
	return out
}

// mapErr turns the backend's not-found responses ("no such key", "not found",
// "no such upload") into storage.ErrNotFound, keeping the original error in the
// chain for the log.
func mapErr(err error) error {
	if err != nil && legacy.IsNotFound(err) {
		return errors.Join(storage.ErrNotFound, err)
	}
	return err
}
