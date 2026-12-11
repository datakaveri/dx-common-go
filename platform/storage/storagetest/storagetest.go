// Package storagetest is the conformance test for storage.Store drivers.
//
// A driver passes it to show it behaves like every other driver, so a service
// can switch backends by configuration alone:
//
//	func TestConformance(t *testing.T) {
//		storagetest.Run(t, func(t *testing.T) storage.Store { return openTestStore(t) })
//	}
//
// newStore must return an empty store (or one whose keys cannot collide with
// the "storagetest/" prefix the suite writes under).
package storagetest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/storage"
)

// Run executes the conformance suite against stores built by newStore.
func Run(t *testing.T, newStore func(t *testing.T) storage.Store) {
	t.Helper()
	ctx := context.Background()

	t.Run("PutGetStat", func(t *testing.T) {
		s := newStore(t)
		body := []byte("hello, storage")
		if err := s.Put(ctx, "storagetest/a.txt", bytes.NewReader(body), int64(len(body)), "text/plain"); err != nil {
			t.Fatalf("Put: %v", err)
		}
		r, obj, err := s.Get(ctx, "storagetest/a.txt")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		got, _ := io.ReadAll(r)
		_ = r.Close()
		if !bytes.Equal(got, body) {
			t.Errorf("Get body = %q, want %q", got, body)
		}
		if obj.Key != "storagetest/a.txt" {
			t.Errorf("Get object key = %q", obj.Key)
		}
		st, err := s.Stat(ctx, "storagetest/a.txt")
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if st.Size != int64(len(body)) {
			t.Errorf("Stat size = %d, want %d", st.Size, len(body))
		}
		if st.ContentType != "text/plain" {
			t.Errorf("Stat content type = %q, want text/plain", st.ContentType)
		}
		if st.ETag == "" {
			t.Error("Stat returned no ETag")
		}
	})

	t.Run("MissingIsErrNotFound", func(t *testing.T) {
		s := newStore(t)
		if _, _, err := s.Get(ctx, "storagetest/missing"); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Get missing: err = %v, want ErrNotFound", err)
		}
		if _, err := s.Stat(ctx, "storagetest/missing"); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Stat missing: err = %v, want ErrNotFound", err)
		}
		if err := s.Delete(ctx, "storagetest/missing"); err != nil {
			t.Errorf("Delete missing: %v, want nil", err)
		}
	})

	t.Run("GetRange", func(t *testing.T) {
		s := newStore(t)
		put(ctx, t, s, "storagetest/range", "0123456789")
		if got := read(ctx, t, s, "storagetest/range", 2, 3); got != "234" {
			t.Errorf("range 2+3 = %q, want 234", got)
		}
		if got := read(ctx, t, s, "storagetest/range", 7, 0); got != "789" {
			t.Errorf("range 7+rest = %q, want 789", got)
		}
	})

	t.Run("CopyDeleteList", func(t *testing.T) {
		s := newStore(t)
		put(ctx, t, s, "storagetest/dir/one", "1")
		put(ctx, t, s, "storagetest/dir/two", "2")
		put(ctx, t, s, "storagetest/other", "x")
		if err := s.Copy(ctx, "storagetest/dir/one", "storagetest/dir/three"); err != nil {
			t.Fatalf("Copy: %v", err)
		}
		if got := read(ctx, t, s, "storagetest/dir/three", 0, 0); got != "1" {
			t.Errorf("copied body = %q, want 1", got)
		}
		if err := s.Delete(ctx, "storagetest/dir/two"); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		objs, err := s.List(ctx, "storagetest/dir/")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		var keys []string
		for _, o := range objs {
			keys = append(keys, o.Key)
		}
		if strings.Join(keys, ",") != "storagetest/dir/one,storagetest/dir/three" {
			t.Errorf("List = %v, want one,three in key order", keys)
		}
	})

	t.Run("Check", func(t *testing.T) {
		if err := newStore(t).Check(ctx); err != nil {
			t.Errorf("Check: %v", err)
		}
	})
}

func put(ctx context.Context, t *testing.T, s storage.Store, key, body string) {
	t.Helper()
	if err := s.Put(ctx, key, strings.NewReader(body), int64(len(body)), ""); err != nil {
		t.Fatalf("Put %s: %v", key, err)
	}
}

func read(ctx context.Context, t *testing.T, s storage.Store, key string, offset, length int64) string {
	t.Helper()
	r, _, err := s.GetRange(ctx, key, offset, length)
	if err != nil {
		t.Fatalf("GetRange %s: %v", key, err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	return string(b)
}
