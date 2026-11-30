package adminauth

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryNonces(t *testing.T) {
	m := NewMemoryNonces()
	base := time.Now()
	m.now = func() time.Time { return base }
	ctx := context.Background()
	exp := base.Add(time.Minute)

	if ok, err := m.Use(ctx, "a", exp); !ok || err != nil {
		t.Fatalf("first use = %v, %v", ok, err)
	}
	if ok, _ := m.Use(ctx, "a", exp); ok {
		t.Error("second use allowed")
	}
	if ok, _ := m.Use(ctx, "b", exp); !ok {
		t.Error("other nonce refused")
	}
	// After expiry the entries are swept.
	m.now = func() time.Time { return base.Add(2 * time.Minute) }
	_, _ = m.Use(ctx, "c", base.Add(3*time.Minute))
	if len(m.used) != 1 {
		t.Errorf("entries after sweep = %d, want 1", len(m.used))
	}
}

func TestMemoryNonces_Concurrent(t *testing.T) {
	m := NewMemoryNonces()
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := m.Use(context.Background(), "same", time.Now().Add(time.Minute)); ok {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Errorf("first uses = %d, want 1", wins.Load())
	}
}

type brokenNonces struct{}

func (brokenNonces) Use(context.Context, string, time.Time) (bool, error) {
	return false, context.DeadlineExceeded
}

func TestMagicLink_NonceStoreError(t *testing.T) {
	f := newML(t)
	f.login(admin)
	f.ml.Nonces = brokenNonces{}
	if rec := f.auth(f.lastLink(t)); rec.Code != 503 || cookieFrom(rec, DefaultCookie) != nil {
		t.Errorf("got %d", rec.Code)
	}
}
