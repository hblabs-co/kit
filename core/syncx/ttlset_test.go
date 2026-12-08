package syncx

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type ttlClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *ttlClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *ttlClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestTTLSetAddExpireRemove(t *testing.T) {
	clk := &ttlClock{t: time.Unix(1_800_000_000, 0)}
	s := NewTTLSet(clk.Now)
	if !s.Add("a", time.Minute) {
		t.Fatal("first Add must be new")
	}
	if s.Add("a", time.Hour) {
		t.Fatal("second Add within the ttl must be a duplicate")
	}
	if !s.Has("a") || s.Has("b") {
		t.Fatal("Has is wrong")
	}
	clk.Advance(59 * time.Second)
	if s.Add("a", time.Minute) {
		t.Fatal("a duplicate must not extend or replace the entry")
	}
	clk.Advance(time.Second) // exactly at the expiry: expired
	if s.Has("a") {
		t.Fatal("key must be expired at its expiry time")
	}
	if !s.Add("a", time.Minute) {
		t.Fatal("Add after the expiry must be new")
	}
	s.Remove("a")
	s.Remove("never-there")
	if !s.Add("a", time.Minute) {
		t.Fatal("Add after Remove must be new")
	}
}

func TestTTLSetAddUntilAndPrune(t *testing.T) {
	clk := &ttlClock{t: time.Unix(1_800_000_000, 0)}
	s := NewTTLSet(clk.Now)
	s.AddUntil("short", clk.Now().Add(time.Second))
	s.AddUntil("long", clk.Now().Add(time.Hour))
	if s.AddUntil("long", clk.Now().Add(time.Second)) {
		t.Fatal("AddUntil on a live key must be a duplicate")
	}
	if n := s.Prune(); n != 0 || s.Len() != 2 {
		t.Fatalf("nothing expired yet: pruned %d, len %d", n, s.Len())
	}
	clk.Advance(time.Minute)
	if s.Len() != 2 {
		t.Fatal("expired keys stay until Prune")
	}
	if n := s.Prune(); n != 1 || s.Len() != 1 || !s.Has("long") {
		t.Fatalf("pruned %d, len %d", n, s.Len())
	}
}

func TestTTLSetZeroValue(t *testing.T) {
	var s TTLSet
	if s.Has("x") || s.Len() != 0 || s.Prune() != 0 {
		t.Fatal("empty zero value")
	}
	s.Remove("x")
	if !s.Add("x", time.Hour) || s.Add("x", time.Hour) {
		t.Fatal("zero value must work with the wall clock")
	}
}

func TestTTLSetConcurrentAddHasOneWinner(t *testing.T) {
	var s TTLSet
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.Add("k", time.Hour) {
				wins.Add(1)
			}
			s.Has("k")
			s.Prune()
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d winners, want 1", wins.Load())
	}
}
