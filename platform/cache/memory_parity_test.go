package cache_test

// Parity with the legacy in-process cache (cache.NewMemoryCache behind
// cache.GetOrLoad). A service without Redis, such as dx-dataplane-ogc-go in
// every deployed environment, serves from this path. Delete with the legacy
// cache package (roadmap Phase 6).

import (
	"context"
	"errors"
	"testing"
	"time"

	legacycache "github.com/datakaveri/dx-common-go/cache"
	"github.com/datakaveri/dx-common-go/platform/cache"
)

// loadFn is the shape both GetOrLoads take once the cache and the TTL are
// fixed, so one table of steps can drive either.
type loadFn func(ctx context.Context, key string, load func(context.Context) ([]byte, error)) ([]byte, error)

func legacyMemory(ttl time.Duration) loadFn {
	c := legacycache.NewMemoryCache()
	return func(ctx context.Context, key string, load func(context.Context) ([]byte, error)) ([]byte, error) {
		return legacycache.GetOrLoad(ctx, c, key, ttl, load)
	}
}

func platformMemory(ttl time.Duration) loadFn {
	s := cache.New(cache.NewMemory()).TTL(ttl)
	return func(ctx context.Context, key string, load func(context.Context) ([]byte, error)) ([]byte, error) {
		return cache.GetOrLoad(ctx, s, key, load)
	}
}

// A value is loaded once and then served from the cache, and comes back as it
// went in: a tile, an empty tile and nil stay distinct.
func TestMemoryGetOrLoadServesAsTheLegacyCache(t *testing.T) {
	ctx := context.Background()
	values := map[string][]byte{
		"tile":  {0x1a, 0x02, 0x78, 0x02, 0xff, 0x00},
		"empty": {},
		"nil":   nil,
	}
	for side, getOrLoad := range map[string]loadFn{"legacy": legacyMemory(time.Minute), "platform": platformMemory(time.Minute)} {
		for name, value := range values {
			loads := 0
			load := func(context.Context) ([]byte, error) { loads++; return value, nil }
			for i := range 2 {
				got, err := getOrLoad(ctx, name, load)
				if err != nil || string(got) != string(value) || (got == nil) != (value == nil) {
					t.Errorf("%s %s call %d: %#v %v, want %#v", side, name, i+1, got, err, value)
				}
			}
			if loads != 1 {
				t.Errorf("%s %s: loaded %d times, want once", side, name, loads)
			}
		}
	}
}

// An entry ends with its TTL, and the next call loads again.
func TestMemoryGetOrLoadExpiresAsTheLegacyCache(t *testing.T) {
	ctx := context.Background()
	const ttl = 50 * time.Millisecond
	for side, getOrLoad := range map[string]loadFn{"legacy": legacyMemory(ttl), "platform": platformMemory(ttl)} {
		loads := 0
		load := func(context.Context) ([]byte, error) { loads++; return []byte{1}, nil }
		_, _ = getOrLoad(ctx, "k", load)
		time.Sleep(2 * ttl)
		_, _ = getOrLoad(ctx, "k", load)
		if loads != 2 {
			t.Errorf("%s: loaded %d times across an expiry, want twice", side, loads)
		}
	}
}

// A failed load returns the loader's own error and caches nothing, so the
// next call tries again.
func TestMemoryGetOrLoadPassesLoadErrorsAsTheLegacyCache(t *testing.T) {
	ctx := context.Background()
	errRender := errors.New("render failed")
	for side, getOrLoad := range map[string]loadFn{"legacy": legacyMemory(time.Minute), "platform": platformMemory(time.Minute)} {
		loads := 0
		fail := func(context.Context) ([]byte, error) { loads++; return nil, errRender }
		for i := range 2 {
			if _, err := getOrLoad(ctx, "k", fail); !errors.Is(err, errRender) {
				t.Errorf("%s call %d: %v, want the loader's error", side, i+1, err)
			}
		}
		if loads != 2 {
			t.Errorf("%s: loaded %d times after a failure, want every call to load", side, loads)
		}
	}
}
