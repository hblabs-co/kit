package adminauth

import (
	"context"
	"sync"
	"time"
)

// NonceStore remembers which login links have been used. Use records
// nonce until exp and reports whether this was its first use; a
// second call with the same nonce before exp must return false.
// Implementations must be safe for concurrent use.
//
// A store shared by every replica (Mongo, Redis, SQL with a unique
// key) makes links single-use across a fleet; MemoryNonces does so
// for one process.
type NonceStore interface {
	Use(ctx context.Context, nonce string, exp time.Time) (firstUse bool, err error)
}

// MemoryNonces is an in-process NonceStore. Expired entries are
// dropped as new ones arrive. A restart forgets used nonces, so a
// link used shortly before a restart could be used once more until
// it expires (at most the link TTL); use a persistent store when
// that matters.
type MemoryNonces struct {
	mu   sync.Mutex
	used map[string]time.Time
	now  func() time.Time
}

// NewMemoryNonces returns an empty MemoryNonces.
func NewMemoryNonces() *MemoryNonces {
	return &MemoryNonces{used: map[string]time.Time{}, now: time.Now}
}

// Use implements NonceStore.
func (m *MemoryNonces) Use(_ context.Context, nonce string, exp time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for k, e := range m.used {
		if !now.Before(e) {
			delete(m.used, k)
		}
	}
	if _, seen := m.used[nonce]; seen {
		return false, nil
	}
	m.used[nonce] = exp
	return true, nil
}
