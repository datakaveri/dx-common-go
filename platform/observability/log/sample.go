package log

import (
	"log/slog"
	"sync/atomic"
	"time"
)

// Sampling constants: zap's production defaults, which every JSON service
// logger ran with before slog. Keeping them means the move to slog changes no
// service's log volume.
const (
	sampleTick       = time.Second
	sampleFirst      = 100 // per tick, per level and message: always written
	sampleThereafter = 100 // after that: every 100th
	sampleBuckets    = 4096
	sampleLevels     = 4 // debug, info, warn, error
)

// sampler bounds how often one message can be written per second, so a hot
// loop failing the same way does not flood the log store. It counts per
// (level, message) bucket in fixed arrays with atomics: lock-free, and memory
// that does not grow with the number of distinct messages. Two messages that
// hash to one bucket share a budget, as in zap.
type sampler struct {
	counts [sampleLevels][sampleBuckets]counter
}

type counter struct {
	resetAt atomic.Int64
	n       atomic.Uint64
}

func newSampler() *sampler { return &sampler{} }

// allow reports whether a record with this level and message is written.
func (s *sampler) allow(l slog.Level, msg string, t time.Time) bool {
	if t.IsZero() {
		t = time.Now()
	}
	h := fnv32aString(msg)
	c := &s.counts[levelIndex(l)][h%sampleBuckets]
	n := c.incCheckReset(t)
	return n <= sampleFirst || (n-sampleFirst)%sampleThereafter == 0
}

// fnv32aString computes FNV-1a 32-bit without allocating a hash.Hash32 or
// copying msg into a []byte slice on the hot path.
func fnv32aString(s string) uint32 {
	const (
		offset32 = 2166136261
		prime32  = 16777619
	)
	var h uint32 = offset32
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= prime32
	}
	return h
}

func levelIndex(l slog.Level) int {
	switch {
	case l < slog.LevelInfo:
		return 0
	case l < slog.LevelWarn:
		return 1
	case l < slog.LevelError:
		return 2
	default:
		return 3
	}
}

// incCheckReset counts one record, starting a new window when the current one
// has passed. Only the goroutine that wins CompareAndSwap resets c.n, so a
// racing loser cannot overwrite the new window's counter back to 1.
func (c *counter) incCheckReset(t time.Time) uint64 {
	now := t.UnixNano()
	resetAt := c.resetAt.Load()
	if resetAt > now {
		return c.n.Add(1)
	}
	if c.resetAt.CompareAndSwap(resetAt, now+sampleTick.Nanoseconds()) {
		c.n.Store(1)
		return 1
	}
	return c.n.Add(1)
}
