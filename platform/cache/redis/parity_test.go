package redis_test

// Parity with the legacy cache and database/redis packages, on a real Redis.
// During a rolling deploy old and new pods share one Redis, so "the same" here
// means the same keys and the same stored bytes, not only the same answers.
// Delete with the legacy packages (roadmap Phase 6).

import (
	"context"
	"errors"
	"testing"
	"time"

	legacycache "github.com/datakaveri/dx-common-go/cache"
	legacyredis "github.com/datakaveri/dx-common-go/database/redis"
	"github.com/datakaveri/dx-common-go/dxtest/containers"
	"github.com/datakaveri/dx-common-go/platform/cache"
	rediscache "github.com/datakaveri/dx-common-go/platform/cache/redis"
)

// openBoth returns the legacy client and a platform store on the same Redis.
func openBoth(t *testing.T) (*legacyredis.Client, *rediscache.Store) {
	t.Helper()
	h := containers.Redis(t)
	store, err := rediscache.Open(context.Background(), rediscache.Config{Addr: h.Addr})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return h.Client, store
}

// openBothClosed returns a legacy client and a platform store that have been
// closed: every command fails as it would with Redis unreachable, without
// stopping the Redis the other tests share.
func openBothClosed(t *testing.T) (*legacyredis.Client, *rediscache.Store) {
	t.Helper()
	h := containers.Redis(t)
	legacy, err := legacyredis.NewClient(legacyredis.Config{Addr: h.Addr})
	if err != nil {
		t.Fatalf("legacy connect: %v", err)
	}
	store, err := rediscache.Open(context.Background(), rediscache.Config{Addr: h.Addr})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_ = legacy.Close()
	_ = store.Close()
	return legacy, store
}

// The values a tile cache holds: a rendered tile, an empty tile (a valid
// answer for a tile with no features) and nil.
var tileValues = map[string][]byte{
	"tile":  {0x1a, 0x02, 0x78, 0x02, 0xff, 0x00},
	"empty": {},
	"nil":   nil,
}

// GetOrLoad must write the same bytes under the same key as the legacy one,
// with an expiry, so an entry written by either side is a hit for the other.
func TestGetOrLoadSharesEntriesWithTheLegacyCache(t *testing.T) {
	legacyClient, store := openBoth(t)
	ctx := context.Background()
	rdb := store.Client()
	const ttl = time.Minute
	legacy := legacyredis.NewCache(legacyClient)
	platform := cache.New(store).TTL(ttl)

	for name, value := range tileValues {
		legacyKey := "parity:tile:legacy:" + name
		platformKey := "parity:tile:platform:" + name
		load := func(context.Context) ([]byte, error) { return value, nil }

		if _, err := legacycache.GetOrLoad(ctx, legacy, legacyKey, ttl, load); err != nil {
			t.Fatalf("%s: legacy load: %v", name, err)
		}
		if _, err := cache.GetOrLoad(ctx, platform, platformKey, load); err != nil {
			t.Fatalf("%s: platform load: %v", name, err)
		}

		// The same bytes under the key the caller gave.
		legacyRaw, err := rdb.Get(ctx, legacyKey).Bytes()
		if err != nil {
			t.Fatalf("%s: legacy entry: %v", name, err)
		}
		platformRaw, err := rdb.Get(ctx, platformKey).Bytes()
		if err != nil {
			t.Fatalf("%s: platform entry under the caller's key: %v", name, err)
		}
		if string(legacyRaw) != string(platformRaw) {
			t.Errorf("%s: stored %q, legacy stored %q", name, platformRaw, legacyRaw)
		}
		for _, key := range []string{legacyKey, platformKey} {
			if d := rdb.PTTL(ctx, key).Val(); d <= 0 || d > ttl {
				t.Errorf("%s: %s expires in %v, want within %v", name, key, d, ttl)
			}
		}

		// Each side reads the other's entry as a hit, without loading.
		mustNotLoad := func(context.Context) ([]byte, error) {
			return nil, errors.New("loaded although the other side had cached the value")
		}
		got, err := cache.GetOrLoad(ctx, platform, legacyKey, mustNotLoad)
		if err != nil || string(got) != string(value) || (got == nil) != (value == nil) {
			t.Errorf("%s: platform read of the legacy entry: %v %v", name, got, err)
		}
		got, err = legacycache.GetOrLoad(ctx, legacy, platformKey, ttl, mustNotLoad)
		if err != nil || string(got) != string(value) || (got == nil) != (value == nil) {
			t.Errorf("%s: legacy read of the platform entry: %v %v", name, got, err)
		}
	}
}

// With Redis gone, both still answer from the loader: an outage costs
// latency, not the endpoint.
func TestGetOrLoadServesFromTheLoaderWhenRedisIsDown(t *testing.T) {
	ctx := context.Background()
	deadLegacy, deadStore := openBothClosed(t)

	want := tileValues["tile"]
	load := func(context.Context) ([]byte, error) { return want, nil }
	got, err := legacycache.GetOrLoad(ctx, legacyredis.NewCache(deadLegacy), "parity:down", time.Minute, load)
	if err != nil || string(got) != string(want) {
		t.Errorf("legacy with Redis down: %v %v", got, err)
	}
	got, err = cache.GetOrLoad(ctx, cache.New(deadStore).TTL(time.Minute), "parity:down", load)
	if err != nil || string(got) != string(want) {
		t.Errorf("platform with Redis down: %v %v", got, err)
	}
}

// Store.Allow and the legacy Allow count in one counter under the caller's key
// and give the same decisions, so during a rolling deploy old and new
// gateway pods still share one quota.
func TestAllowSharesTheCounterWithTheLegacyLimiter(t *testing.T) {
	legacyClient, store := openBoth(t)
	ctx := context.Background()
	const key, limit = "parity:allow:shared", 3
	const window = time.Minute

	// Alternate old and new, as pods behind one load balancer would.
	want := []bool{true, true, true, false, false, false}
	for i, w := range want {
		var ok bool
		var err error
		if i%2 == 0 {
			ok, err = legacyredis.Allow(ctx, legacyClient, key, limit, window)
		} else {
			ok, err = store.Allow(ctx, key, limit, window)
		}
		if err != nil || ok != w {
			t.Fatalf("call %d: allowed=%v err=%v, want allowed=%v", i+1, ok, err, w)
		}
	}
	rdb := store.Client()
	if n := rdb.Get(ctx, key).Val(); n != "6" {
		t.Errorf("counter %q after 6 calls, want \"6\"", n)
	}
	// Armed once, on the first hit: later calls do not push the window out.
	if d := rdb.PTTL(ctx, key).Val(); d <= 0 || d > window {
		t.Errorf("window expires in %v, want within %v", d, window)
	}
}

// Each limiter on its own gives the same decisions for the same calls,
// including across a window rollover.
func TestAllowDecidesAsTheLegacyLimiter(t *testing.T) {
	legacyClient, store := openBoth(t)
	ctx := context.Background()
	const limit = 2
	// One second is the shortest window: the driver rounds a shorter EXPIRE
	// up to one second, for the legacy limiter and Store.Allow alike.
	const window = time.Second

	run := func(key string, allow func(context.Context, string, int, time.Duration) (bool, error)) []bool {
		var out []bool
		for range 3 {
			ok, err := allow(ctx, key, limit, window)
			if err != nil {
				t.Fatalf("%s: %v", key, err)
			}
			out = append(out, ok)
		}
		time.Sleep(window + window/2) // the window ends
		ok, err := allow(ctx, key, limit, window)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		return append(out, ok)
	}
	legacy := run("parity:allow:legacy", func(ctx context.Context, k string, l int, w time.Duration) (bool, error) {
		return legacyredis.Allow(ctx, legacyClient, k, l, w)
	})
	platform := run("parity:allow:platform", store.Allow)

	want := []bool{true, true, false, true}
	for i := range want {
		if legacy[i] != want[i] || platform[i] != want[i] {
			t.Fatalf("decisions: legacy %v, platform %v, want %v", legacy, platform, want)
		}
	}
}

// With Redis gone, both refuse and report the error.
func TestAllowRefusesAsTheLegacyLimiterWhenRedisIsDown(t *testing.T) {
	ctx := context.Background()
	deadLegacy, deadStore := openBothClosed(t)

	if ok, err := legacyredis.Allow(ctx, deadLegacy, "parity:allow:down", 3, time.Minute); ok || err == nil {
		t.Errorf("legacy with Redis down: allowed=%v err=%v, want refused with an error", ok, err)
	}
	if ok, err := deadStore.Allow(ctx, "parity:allow:down", 3, time.Minute); ok || err == nil {
		t.Errorf("platform with Redis down: allowed=%v err=%v, want refused with an error", ok, err)
	}
}

// The one deliberate difference. The legacy limiter set the expiry in a second
// round trip; if that one was lost, the counter had no expiry and blocked the
// key for good. Store.Allow arms any counter that has none, so the key frees
// up at the end of the window.
func TestAllowArmsACounterTheLegacyLimiterLeftWithoutExpiry(t *testing.T) {
	legacyClient, store := openBoth(t)
	ctx := context.Background()
	rdb := store.Client()
	const window = time.Minute

	for _, side := range []string{"legacy", "platform"} {
		key := "parity:allow:stuck:" + side
		if err := rdb.Set(ctx, key, 5, 0).Err(); err != nil { // a counter whose EXPIRE was lost
			t.Fatal(err)
		}
		if side == "legacy" {
			_, _ = legacyredis.Allow(ctx, legacyClient, key, 3, window)
		} else {
			_, _ = store.Allow(ctx, key, 3, window)
		}
		d := rdb.PTTL(ctx, key).Val()
		switch side {
		case "legacy":
			if d >= 0 {
				t.Errorf("legacy armed the stuck counter (%v); the difference this test records is gone", d)
			}
		case "platform":
			if d <= 0 || d > window {
				t.Errorf("platform left the stuck counter with expiry %v, want within %v", d, window)
			}
		}
	}
}
