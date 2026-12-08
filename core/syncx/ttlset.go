package syncx

import (
	"sync"
	"time"
)

// TTLSet is a set of keys that expire, for idempotency checks: "have I seen
// this delivery id, this nonce, this event in the last N minutes?". It is
// safe for concurrent use and the zero value is ready to use with time.Now.
//
// Expired keys are ignored by every method but stay in memory until Prune
// runs; call Prune from a periodic task when the key space is unbounded.
type TTLSet struct {
	mu  sync.Mutex
	m   map[string]time.Time // key -> expiry
	now func() time.Time
}

// NewTTLSet returns a set that reads the time from now (nil = time.Now).
// Tests pass a fake clock.
func NewTTLSet(now func() time.Time) *TTLSet {
	return &TTLSet{now: now}
}

func (s *TTLSet) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Add inserts key for ttl and reports whether it was new. False means the
// key is already present and not expired; its expiry is left untouched. The
// check and the insert are one atomic step, so of several concurrent callers
// with the same key exactly one gets true.
//
//	if !seen.Add(deliveryID, time.Hour) {
//	    return // duplicate
//	}
func (s *TTLSet) Add(key string, ttl time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(key, s.clock().Add(ttl))
}

// AddUntil is Add with an absolute expiry: the key counts as present while
// the clock is before expires.
func (s *TTLSet) AddUntil(key string, expires time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(key, expires)
}

func (s *TTLSet) add(key string, expires time.Time) bool {
	now := s.clock()
	if exp, ok := s.m[key]; ok && now.Before(exp) {
		return false
	}
	if s.m == nil {
		s.m = map[string]time.Time{}
	}
	s.m[key] = expires
	return true
}

// Has reports whether key is present and not expired.
func (s *TTLSet) Has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.m[key]
	return ok && s.clock().Before(exp)
}

// Remove forgets key, so that the next Add succeeds. Use it when the work
// guarded by Add failed and a redelivery should be handled again.
func (s *TTLSet) Remove(key string) {
	s.mu.Lock()
	delete(s.m, key)
	s.mu.Unlock()
}

// Prune drops the expired keys and returns how many it removed.
func (s *TTLSet) Prune() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, n := s.clock(), 0
	for k, exp := range s.m {
		if !now.Before(exp) {
			delete(s.m, k)
			n++
		}
	}
	return n
}

// Len returns the number of keys held in memory, expired ones that were not
// pruned yet included.
func (s *TTLSet) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}
