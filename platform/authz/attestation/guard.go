package attestation

import (
	"fmt"
	"sync"
	"time"
)

const (
	memoryGuardSweepInterval = 64
	memoryGuardMaxEntries    = 65536
)

// MemoryGuard is an in-process ReplayGuard for tests and single-replica dev. A
// data plane across replicas uses a shared store (e.g. Redis SETNX) instead.
type MemoryGuard struct {
	mu     sync.Mutex
	seen   map[string]time.Time
	writes int
	now    func() time.Time
}

// NewMemoryGuard builds an empty guard using the wall clock.
func NewMemoryGuard() *MemoryGuard { return NewMemoryGuardWithClock(time.Now) }

// NewMemoryGuardWithClock builds a guard with an injectable clock, so a test can
// prune consistently with the verifier's clock.
func NewMemoryGuardWithClock(clock func() time.Time) *MemoryGuard {
	if clock == nil {
		clock = time.Now
	}
	return &MemoryGuard{seen: map[string]time.Time{}, now: clock}
}

// Use consumes a jti, returning false if it was already used. Expired entries
// are pruned on read hit, periodically every 64 writes, and whenever the map
// approaches memoryGuardMaxEntries so memory stays bounded.
func (g *MemoryGuard) Use(jti string, exp time.Time) (bool, error) {
	if jti == "" {
		return false, fmt.Errorf("attestation: empty jti")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if prevExp, ok := g.seen[jti]; ok {
		if !now.After(prevExp) {
			return false, nil
		}
		delete(g.seen, jti)
	}
	g.writes++
	if g.writes >= memoryGuardSweepInterval || len(g.seen) >= memoryGuardMaxEntries {
		g.writes = 0
		for k, e := range g.seen {
			if now.After(e) {
				delete(g.seen, k)
			}
		}
	}
	if len(g.seen) >= memoryGuardMaxEntries {
		return false, fmt.Errorf("attestation: replay cache full")
	}
	g.seen[jti] = exp
	return true, nil
}
