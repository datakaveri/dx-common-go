// Package s3 is the S3-compatible storage.Store driver: Amazon S3, MinIO, and
// anything else that speaks the S3 API.
//
// A service does not import it. The stack's storage component opens it from
// configuration (`stack: storage: s3` or `minio`), and the service sees only
// storage.Store. It is exported so a service in the middle of migrating, or a
// custom profile, can open one directly.
//
// It wraps the older storage/s3 client for now (roadmap Phase 4 moves that
// code here), so the AWS SDK appears in this package's dependencies and in no
// platform package's API.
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

	legacy "github.com/datakaveri/dx-common-go/internal/storage/s3"

	"github.com/datakaveri/dx-common-go/platform/storage"
)

// Config is the connection configuration. The keys match the older
// storage/s3 package, so an existing deployment's settings bind unchanged.
type Config struct {
	// Endpoint is the server address, e.g. "minio:9000" or a full URL. Empty
	// means Amazon S3 itself.
	Endpoint        string `mapstructure:"endpoint"`
	Region          string `mapstructure:"region"`
	AccessKeyID     string `mapstructure:"access_key_id"`
	SecretAccessKey string `mapstructure:"secret_access_key"`
	Bucket          string `mapstructure:"bucket"`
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

// Store implements storage.Store over an S3-compatible backend.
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
	return s.c.PutObject(ctx, key, contentType, r, size)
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
func (s *Store) Delete(ctx context.Context, key string) error { return s.c.DeleteObject(ctx, key) }

// Copy implements storage.Store.
func (s *Store) Copy(ctx context.Context, src, dst string) error {
	return mapErr(s.c.CopyObject(ctx, src, dst))
}

// List implements storage.Store.
func (s *Store) List(ctx context.Context, prefix string) ([]storage.Object, error) {
	infos, err := s.c.ListObjects(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := make([]storage.Object, 0, len(infos))
	for i := range infos {
		out = append(out, object(&infos[i]))
	}
	return out, nil
}

// PresignGet implements storage.Store.
func (s *Store) PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return s.c.PresignGetURL(ctx, key, expiry)
}

// PresignPut implements storage.Store.
func (s *Store) PresignPut(ctx context.Context, key, contentType string, expiry time.Duration) (string, error) {
	return s.c.PresignPutURL(ctx, key, contentType, expiry)
}

// Check implements storage.Store: the bucket must exist and be accessible.
func (s *Store) Check(ctx context.Context) error { return s.c.HealthCheck(ctx) }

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

// mapErr turns the backend's "no such key" into storage.ErrNotFound, keeping
// the original error in the chain for the log.
func mapErr(err error) error {
	if err != nil && legacy.IsNotFound(err) {
		return errors.Join(storage.ErrNotFound, err)
	}
	return err
}
