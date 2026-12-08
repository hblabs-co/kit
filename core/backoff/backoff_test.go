package backoff

import (
	"testing"
	"time"
)

func TestDelay(t *testing.T) {
	p := Policy{Min: 5 * time.Second, Max: 5 * time.Minute}
	want := []time.Duration{5, 10, 20, 40, 80, 160, 300, 300}
	for i, w := range want {
		if got := p.Delay(i); got != w*time.Second {
			t.Errorf("Delay(%d) = %v, want %v", i, got, w*time.Second)
		}
	}
	if got := p.Delay(-3); got != 5*time.Second {
		t.Errorf("negative attempt: %v", got)
	}
	if got := p.Delay(10_000); got != 5*time.Minute {
		t.Errorf("huge attempt: %v", got)
	}
	if got := (Policy{Min: time.Second}).Delay(200); got <= 0 {
		t.Errorf("uncapped policy overflowed: %v", got)
	}
	if got := (Policy{}).Delay(3); got != 0 {
		t.Errorf("zero policy: %v", got)
	}
}

func TestJitterAndCounter(t *testing.T) {
	for i := 0; i < 1000; i++ {
		if d := Jitter(time.Second); d < 500*time.Millisecond || d > time.Second {
			t.Fatalf("Jitter out of range: %v", d)
		}
	}
	if Jitter(1) != 1 || Jitter(0) != 0 {
		t.Fatal("tiny durations pass through")
	}
	c := Counter{Policy: Policy{Min: time.Second, Max: 4 * time.Second}}
	got := []time.Duration{c.Next(), c.Next(), c.Next(), c.Next()}
	if got[0] != time.Second || got[1] != 2*time.Second || got[2] != 4*time.Second || got[3] != 4*time.Second {
		t.Fatalf("Counter: %v", got)
	}
	c.Reset()
	if c.Next() != time.Second {
		t.Fatal("Reset did not start over")
	}
}
