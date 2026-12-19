package cache_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/cache"
)

func TestMemoryGetOrLoadCachesDistinctValues(t *testing.T) {
	ctx := context.Background()
	s := cache.New(cache.NewMemory()).TTL(time.Minute)
	values := map[string][]byte{
		"tile":  {0x1a, 0x02, 0x78, 0x02, 0xff, 0x00},
		"empty": {},
		"nil":   nil,
	}
	for name, value := range values {
		loads := 0
		load := func(context.Context) ([]byte, error) { loads++; return value, nil }
		for i := range 2 {
			got, err := cache.GetOrLoad(ctx, s, name, load)
			if err != nil || string(got) != string(value) || (got == nil) != (value == nil) {
				t.Errorf("%s call %d: %#v %v, want %#v", name, i+1, got, err, value)
			}
		}
		if loads != 1 {
			t.Errorf("%s: loaded %d times, want once", name, loads)
		}
	}
}

func TestMemoryGetOrLoadExpires(t *testing.T) {
	ctx := context.Background()
	const ttl = 50 * time.Millisecond
	s := cache.New(cache.NewMemory()).TTL(ttl)
	loads := 0
	load := func(context.Context) ([]byte, error) { loads++; return []byte{1}, nil }
	_, _ = cache.GetOrLoad(ctx, s, "k", load)
	time.Sleep(2 * ttl)
	_, _ = cache.GetOrLoad(ctx, s, "k", load)
	if loads != 2 {
		t.Errorf("loaded %d times across an expiry, want twice", loads)
	}
}

func TestMemoryGetOrLoadPassesLoadErrors(t *testing.T) {
	ctx := context.Background()
	s := cache.New(cache.NewMemory()).TTL(time.Minute)
	errRender := errors.New("render failed")
	loads := 0
	fail := func(context.Context) ([]byte, error) { loads++; return nil, errRender }
	for i := range 2 {
		if _, err := cache.GetOrLoad(ctx, s, "k", fail); !errors.Is(err, errRender) {
			t.Errorf("call %d: %v, want the loader's error", i+1, err)
		}
	}
	if loads != 2 {
		t.Errorf("loaded %d times after a failure, want every call to load", loads)
	}
}
