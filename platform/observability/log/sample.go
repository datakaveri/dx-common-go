package log

import (
	"hash/fnv"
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
// (level, message) bucket in fixed arrays with atomics: no allocation, no
// lock, and memory that does not grow with the number of distinct messages.
// Two messages that hash to one bucket share a budget, as in zap.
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
	h := fnv.New32a()
	_, _ = h.Write([]byte(msg))
	c := &s.counts[levelIndex(l)][h.Sum32()%sampleBuckets]
	n := c.incCheckReset(t)
	return n <= sampleFirst || (n-sampleFirst)%sampleThereafter == 0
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
// has passed. When two goroutines race to start the window, the loser just
// counts into it.
func (c *counter) incCheckReset(t time.Time) uint64 {
	now := t.UnixNano()
	resetAt := c.resetAt.Load()
	if resetAt > now {
		return c.n.Add(1)
	}
	c.n.Store(1)
	if !c.resetAt.CompareAndSwap(resetAt, now+sampleTick.Nanoseconds()) {
		return c.n.Add(1)
	}
	return 1
}
