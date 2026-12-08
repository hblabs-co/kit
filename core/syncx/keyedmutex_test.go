package syncx

import (
	"sync"
	"testing"
)

func TestKeyedMutex(t *testing.T) {
	var km KeyedMutex
	counts := map[string]int{}
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		key := []string{"a", "b", "c"}[i%3]
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock := km.Lock(key)
			defer unlock()
			if key == "a" {
				counts[key]++ // unsynchronized on purpose: the race detector checks the lock
			}
		}()
	}
	wg.Wait()
	if counts["a"] != 67 {
		t.Fatalf("a ran %d times, want 67", counts["a"])
	}
	if km.Len() != 0 {
		t.Fatalf("%d keys left behind", km.Len())
	}

	// Different keys do not block each other.
	unlockA := km.Lock("a")
	unlockB := km.Lock("b")
	if km.Len() != 2 {
		t.Fatalf("Len = %d, want 2", km.Len())
	}
	unlockA()
	unlockB()
}
