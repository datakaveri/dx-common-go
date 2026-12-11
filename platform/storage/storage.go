// Package storage is the platform's object storage: files and blobs kept
// outside the database, addressed by a key such as "invoices/2026/42.pdf".
//
// Services depend on this package, never on a storage driver. Whether the
// objects live in MinIO, Amazon S3, or in memory during a test is decided by
// configuration (`stack: storage: minio`), not by the code that stores them:
//
//	store := app.Storage()
//	if err := store.Put(ctx, "avatars/u1.png", file, size, "image/png"); err != nil { … }
//	r, obj, err := store.Get(ctx, "avatars/u1.png")
//	if errors.Is(err, storage.ErrNotFound) { … }
//
// One Store is bound to one bucket. Keys are opaque: the store attaches no
// meaning to "/", except that List and a presigned URL use the key as given.
//
// Layer: L1 (port). Standard library only, so importing it costs a service
// nothing; the drivers (platform/storage/s3, the in-memory Memory) carry the
// dependencies.
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

// ErrNotFound reports that no object exists under the key.
var ErrNotFound = errors.New("storage: object not found")

// ErrUnsupported reports that the backend cannot do this operation at all —
// for example, an in-memory store cannot issue a presigned URL. It is never
// returned for a temporary failure.
var ErrUnsupported = errors.New("storage: operation not supported by this backend")

// Object describes one stored object, without its body.
type Object struct {
	Key         string
	Size        int64
	ContentType string
	// ETag is the backend's version marker. It changes when the content does;
	// its format is backend-specific, so compare it only for equality.
	ETag     string
	Modified time.Time
}

// Store reads and writes objects in one bucket.
//
// Every method is safe for concurrent use.
type Store interface {
	// Put stores size bytes read from r under key, replacing any existing
	// object. size may be -1 when unknown; a backend that needs the length
	// then buffers the body, so pass it whenever it is known.
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	// Get streams the object. The caller must close the reader. A missing key
	// is ErrNotFound.
	Get(ctx context.Context, key string) (io.ReadCloser, Object, error)
	// GetRange streams length bytes starting at offset, so a preview never
	// pulls a large object into memory. length <= 0 reads to the end.
	GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, Object, error)
	// Stat returns an object's metadata without its body; ErrNotFound when
	// absent.
	Stat(ctx context.Context, key string) (Object, error)
	// Delete removes the object. Deleting an absent key is not an error.
	Delete(ctx context.Context, key string) error
	// Copy copies src to dst within the bucket.
	Copy(ctx context.Context, src, dst string) error
	// List returns every object whose key starts with prefix, in key order.
	List(ctx context.Context, prefix string) ([]Object, error)
	// PresignGet returns a URL that lets anyone holding it download the
	// object until expiry, without the service's credentials.
	PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error)
	// PresignPut returns a URL that lets anyone holding it upload the object
	// until expiry.
	PresignPut(ctx context.Context, key, contentType string, expiry time.Duration) (string, error)
	// Check reports whether the backend is reachable and the bucket usable;
	// it backs the readiness probe.
	Check(ctx context.Context) error
	// Close releases the store's resources.
	Close() error
}
