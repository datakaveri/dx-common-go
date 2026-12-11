package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// Memory is an in-process Store, for tests and for running a service on a
// laptop with no object store (`stack: storage: memory`). Objects are lost when
// the process exits.
type Memory struct {
	mu      sync.RWMutex
	objects map[string]memObject
	now     func() time.Time
}

type memObject struct {
	data []byte
	meta Object
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{objects: make(map[string]memObject), now: time.Now}
}

var _ Store = (*Memory)(nil)

// Put implements Store.
func (m *Memory) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if err := validKey(key); err != nil {
		return err
	}
	var src io.Reader = r
	if size >= 0 {
		src = io.LimitReader(r, size)
	}
	data, err := io.ReadAll(src)
	if err != nil {
		return fmt.Errorf("storage: read body for %q: %w", key, err)
	}
	if size >= 0 && int64(len(data)) != size {
		return fmt.Errorf("storage: body for %q has %d bytes, declared %d", key, len(data), size)
	}
	sum := sha256.Sum256(data)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = memObject{data: data, meta: Object{
		Key: key, Size: int64(len(data)), ContentType: contentType,
		ETag: hex.EncodeToString(sum[:8]), Modified: m.now(),
	}}
	return nil
}

// Get implements Store.
func (m *Memory) Get(ctx context.Context, key string) (io.ReadCloser, Object, error) {
	return m.GetRange(ctx, key, 0, 0)
}

// GetRange implements Store.
func (m *Memory) GetRange(_ context.Context, key string, offset, length int64) (io.ReadCloser, Object, error) {
	m.mu.RLock()
	o, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return nil, Object{}, fmt.Errorf("%w: %q", ErrNotFound, key)
	}
	data := o.data
	if offset < 0 || offset > int64(len(data)) {
		return nil, Object{}, fmt.Errorf("storage: range offset %d outside %q (%d bytes)", offset, key, len(data))
	}
	data = data[offset:]
	if length > 0 && length < int64(len(data)) {
		data = data[:length]
	}
	return io.NopCloser(bytes.NewReader(data)), o.meta, nil
}

// Stat implements Store.
func (m *Memory) Stat(_ context.Context, key string) (Object, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.objects[key]
	if !ok {
		return Object{}, fmt.Errorf("%w: %q", ErrNotFound, key)
	}
	return o.meta, nil
}

// Delete implements Store.
func (m *Memory) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

// Copy implements Store.
func (m *Memory) Copy(_ context.Context, src, dst string) error {
	if err := validKey(dst); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[src]
	if !ok {
		return fmt.Errorf("%w: %q", ErrNotFound, src)
	}
	o.meta.Key = dst
	o.meta.Modified = m.now()
	m.objects[dst] = o
	return nil
}

// List implements Store.
func (m *Memory) List(_ context.Context, prefix string) ([]Object, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Object
	for k, o := range m.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, o.meta)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// PresignGet is not possible without a server to answer the URL.
func (m *Memory) PresignGet(context.Context, string, time.Duration) (string, error) {
	return "", ErrUnsupported
}

// PresignPut is not possible without a server to answer the URL.
func (m *Memory) PresignPut(context.Context, string, string, time.Duration) (string, error) {
	return "", ErrUnsupported
}

// Check implements Store; memory is always reachable.
func (m *Memory) Check(context.Context) error { return nil }

// Close implements Store. The objects stay readable: closing a test double
// must not make a later assertion fail for an unrelated reason.
func (m *Memory) Close() error { return nil }

func validKey(key string) error {
	if key == "" {
		return fmt.Errorf("storage: empty key")
	}
	return nil
}
