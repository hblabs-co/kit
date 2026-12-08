// Package bustest is the conformance suite of bus.Bus. Every driver runs it
// from its own test:
//
//	func TestConformance(t *testing.T) {
//		bustest.Run(t, func(t *testing.T) bus.Bus { return membus.New() })
//	}
//
// The suite closes each bus it is given. Subjects carry a random root, so
// several runs can share one server.
package bustest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/bus"
)

const wait = 10 * time.Second

// Run executes the whole suite. newBus is called once per subtest.
func Run(t *testing.T, newBus func(t *testing.T) bus.Bus) {
	t.Helper()
	tests := []struct {
		name string
		fn   func(t *testing.T, b bus.Bus, root string)
	}{
		{"PublishSubscribe", testPubSub},
		{"Wildcards", testWildcards},
		{"FanOut", testFanOut},
		{"Ordering", testOrdering},
		{"HandlerIsSerial", testSerial},
		{"Unsubscribe", testUnsubscribe},
		{"SlowSubscriber", testSlowSubscriber},
		{"PayloadIsCopied", testPayload},
		{"Ping", testPing},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := newBus(t)
			defer func() {
				if err := b.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()
			var r [6]byte
			_, _ = rand.Read(r[:])
			tc.fn(t, b, "bt"+hex.EncodeToString(r[:]))
		})
	}
}

var ctx = context.Background()

type received struct {
	subject string
	data    string
}

// collector is a handler that records what it gets.
type collector struct {
	mu   sync.Mutex
	msgs []received
}

func (c *collector) handle(subject string, data []byte) {
	c.mu.Lock()
	c.msgs = append(c.msgs, received{subject, string(data)})
	c.mu.Unlock()
}

func (c *collector) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.msgs)
}

func (c *collector) snapshot() []received {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]received(nil), c.msgs...)
}

func (c *collector) subjects() string {
	var out []string
	for _, m := range c.snapshot() {
		out = append(out, m.subject)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func subscribe(t *testing.T, b bus.Bus, subject string, h func(string, []byte)) bus.Subscription {
	t.Helper()
	sub, err := b.Subscribe(subject, h)
	if err != nil {
		t.Fatalf("Subscribe %s: %v", subject, err)
	}
	return sub
}

func publish(t *testing.T, b bus.Bus, subject, data string) {
	t.Helper()
	if err := b.Publish(ctx, subject, []byte(data)); err != nil {
		t.Fatalf("Publish %s: %v", subject, err)
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// settle gives late deliveries a moment to show up before a "nothing else
// arrived" assertion.
func settle() { time.Sleep(150 * time.Millisecond) }

func testPubSub(t *testing.T, b bus.Bus, root string) {
	var c collector
	subscribe(t, b, root+".jobs.wake", c.handle)
	publish(t, b, root+".jobs.other", "no")
	publish(t, b, root+".jobs", "no")
	publish(t, b, root+".jobs.wake.more", "no")
	publish(t, b, root+".jobs.wake", "yes")
	publish(t, b, root+".jobs.wake", "")
	eventually(t, "two messages", func() bool { return c.len() >= 2 })
	settle()
	got := c.snapshot()
	want := []received{{root + ".jobs.wake", "yes"}, {root + ".jobs.wake", ""}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// Publishing with nobody listening is not an error.
	publish(t, b, root+".nobody.listens", "x")
}

func testWildcards(t *testing.T, b bus.Bus, root string) {
	subjects := []string{"a", "a.b", "a.c", "x.b", "a.b.c", "a.b.c.d", "x.y.c", "b"}
	patterns := []struct {
		pattern string
		want    []string
	}{
		{"a.b", []string{"a.b"}},
		{"*", []string{"a", "b"}},
		{"*.b", []string{"a.b", "x.b"}},
		{"a.*", []string{"a.b", "a.c"}},
		{"*.*", []string{"a.b", "a.c", "x.b"}},
		{"a.>", []string{"a.b", "a.c", "a.b.c", "a.b.c.d"}},
		{">", subjects},
		{"*.>", []string{"a.b", "a.c", "x.b", "a.b.c", "a.b.c.d", "x.y.c"}},
		{"*.*.c", []string{"a.b.c", "x.y.c"}},
		{"a.*.c", []string{"a.b.c"}},
		{"a.*.>", []string{"a.b.c", "a.b.c.d"}},
		{"a.b.c.d.>", nil},
		{"nope.>", nil},
	}
	cols := make([]*collector, len(patterns))
	for i, p := range patterns {
		cols[i] = &collector{}
		subscribe(t, b, root+"."+p.pattern, cols[i].handle)
	}
	for _, s := range subjects {
		publish(t, b, root+"."+s, s)
	}
	for i, p := range patterns {
		eventually(t, "pattern "+p.pattern, func() bool { return cols[i].len() >= len(p.want) })
	}
	settle()
	for i, p := range patterns {
		var want []string
		for _, w := range p.want {
			want = append(want, root+"."+w)
		}
		sort.Strings(want)
		if got := cols[i].subjects(); got != strings.Join(want, " ") {
			t.Errorf("pattern %q:\n got  %s\n want %s", p.pattern, got, strings.Join(want, " "))
		}
		// The handler gets the concrete subject, not the pattern.
		for _, m := range cols[i].snapshot() {
			if m.subject != root+"."+m.data {
				t.Errorf("pattern %q: subject %q with payload %q", p.pattern, m.subject, m.data)
			}
		}
	}
}

func testFanOut(t *testing.T, b bus.Bus, root string) {
	const n = 50
	var c1, c2, c3 collector
	subscribe(t, b, root+".events.w.job-updated", c1.handle)
	subscribe(t, b, root+".events.w.job-updated", c2.handle)
	subscribe(t, b, root+".events.*.*", c3.handle)
	for i := 0; i < n; i++ {
		publish(t, b, root+".events.w.job-updated", strconv.Itoa(i))
	}
	for i, c := range []*collector{&c1, &c2, &c3} {
		eventually(t, fmt.Sprintf("subscriber %d", i+1), func() bool { return c.len() >= n })
	}
	settle()
	for i, c := range []*collector{&c1, &c2, &c3} {
		if c.len() != n {
			t.Errorf("subscriber %d got %d messages, want %d", i+1, c.len(), n)
		}
	}
}

// A burst below the guaranteed buffer size (256) arrives complete and in
// publish order on every subscription, also across subjects of one wildcard.
func testOrdering(t *testing.T, b bus.Bus, root string) {
	const n = 200
	var exact, wild collector
	subscribe(t, b, root+".seq.one", exact.handle)
	subscribe(t, b, root+".seq.*", wild.handle)
	for i := 0; i < n; i++ {
		subject := root + ".seq.one"
		if i%2 == 1 {
			subject = root + ".seq.two"
		}
		publish(t, b, subject, strconv.Itoa(i))
	}
	eventually(t, "exact subscription", func() bool { return exact.len() >= n/2 })
	eventually(t, "wildcard subscription", func() bool { return wild.len() >= n })
	settle()
	check := func(name string, c *collector, want int) {
		got := c.snapshot()
		if len(got) != want {
			t.Errorf("%s: %d messages, want %d", name, len(got), want)
		}
		last := -1
		for _, m := range got {
			v, _ := strconv.Atoi(m.data)
			if v <= last {
				t.Errorf("%s: %d arrived after %d", name, v, last)
				return
			}
			last = v
		}
	}
	check("exact", &exact, n/2)
	check("wildcard", &wild, n)
}

func testSerial(t *testing.T, b bus.Bus, root string) {
	const n = 100
	var inFlight, overlaps, done atomic.Int64
	subscribe(t, b, root+".serial", func(string, []byte) {
		if inFlight.Add(1) > 1 {
			overlaps.Add(1)
		}
		time.Sleep(200 * time.Microsecond)
		inFlight.Add(-1)
		done.Add(1)
	})
	for i := 0; i < n; i++ {
		publish(t, b, root+".serial", "x")
	}
	eventually(t, "all handled", func() bool { return done.Load() >= n })
	if overlaps.Load() > 0 {
		t.Fatalf("handler ran concurrently %d times", overlaps.Load())
	}
}

func testUnsubscribe(t *testing.T, b bus.Bus, root string) {
	var gone, stays collector
	sub := subscribe(t, b, root+".u", gone.handle)
	subscribe(t, b, root+".u", stays.handle)
	publish(t, b, root+".u", "1")
	eventually(t, "first message", func() bool { return gone.len() == 1 && stays.len() == 1 })

	if err := sub.Unsubscribe(); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	publish(t, b, root+".u", "2")
	publish(t, b, root+".u", "3")
	eventually(t, "remaining subscriber", func() bool { return stays.len() == 3 })
	settle()
	if gone.len() != 1 {
		t.Fatalf("got %d messages after Unsubscribe", gone.len()-1)
	}
	if err := sub.Unsubscribe(); err != nil {
		t.Fatalf("second Unsubscribe: %v", err)
	}

	// Unsubscribing from inside the handler must not deadlock.
	var self bus.Subscription
	ready := make(chan struct{})
	finished := make(chan error, 1)
	self = subscribe(t, b, root+".self", func(string, []byte) {
		<-ready
		finished <- self.Unsubscribe()
	})
	close(ready)
	publish(t, b, root+".self", "x")
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("Unsubscribe in handler: %v", err)
		}
	case <-time.After(wait):
		t.Fatal("Unsubscribe inside the handler blocked")
	}
}

// A subscriber whose handler hangs must not stop Publish, nor the others.
func testSlowSubscriber(t *testing.T, b bus.Bus, root string) {
	const flood = 5000
	release := make(chan struct{})
	var slowGot atomic.Int64
	subscribe(t, b, root+".slow.>", func(string, []byte) {
		<-release
		slowGot.Add(1)
	})
	var fast collector
	subscribe(t, b, root+".fast", fast.handle)

	payload := strings.Repeat("x", 512)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < flood; i++ {
			if err := b.Publish(ctx, root+".slow.flood", []byte(payload)); err != nil {
				t.Errorf("Publish: %v", err)
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(wait):
		t.Fatal("Publish blocked behind a slow subscriber")
	}

	publish(t, b, root+".fast", "still here")
	eventually(t, "fast subscriber", func() bool { return fast.len() == 1 })

	// Once the slow handler runs again it works off what was buffered (at
	// least 256 messages; the rest may have been dropped) and keeps receiving.
	close(release)
	eventually(t, "slow subscriber to drain", func() bool { return slowGot.Load() >= 256 })
	eventually(t, "slow subscriber backlog to clear", func() bool {
		before := slowGot.Load()
		time.Sleep(50 * time.Millisecond)
		return slowGot.Load() == before
	})
	eventually(t, "slow subscriber to receive again", func() bool {
		before := slowGot.Load()
		_ = b.Publish(ctx, root+".slow.again", nil)
		time.Sleep(20 * time.Millisecond)
		return slowGot.Load() > before
	})
}

func testPayload(t *testing.T, b bus.Bus, root string) {
	// Handlers must treat data as read-only (subscribers may share one copy),
	// but the publisher is free to reuse its buffer once Publish returned.
	var c collector
	subscribe(t, b, root+".p", c.handle)
	buf := []byte(`{"type":"job.updated"}`)
	if err := b.Publish(ctx, root+".p", buf); err != nil {
		t.Fatal(err)
	}
	for i := range buf { // the publisher reuses its buffer
		buf[i] = '?'
	}
	if err := b.Publish(ctx, root+".p", nil); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("0123456789abcdef", 4096) // 64 KiB
	publish(t, b, root+".p", big)
	eventually(t, "three messages", func() bool { return c.len() == 3 })
	got := c.snapshot()
	if got[0].data != `{"type":"job.updated"}` {
		t.Fatalf("payload changed after Publish returned: %q", got[0].data)
	}
	if got[1].data != "" {
		t.Fatalf("empty payload arrived as %q", got[1].data)
	}
	if len(got[2].data) != len(big) {
		t.Fatalf("large payload: %d bytes, want %d", len(got[2].data), len(big))
	}
}

func testPing(t *testing.T, b bus.Bus, _ string) {
	if err := b.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}
