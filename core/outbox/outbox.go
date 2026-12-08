// Package outbox is the bounded queue between a producer and a connection
// writer that may be down for a while: frames have a class that says what
// they are worth later, a full outbox drops the least valuable ones first,
// and a keyed frame replaces its queued predecessor.
//
// The writer loop:
//
//	for {
//		it := o.Head()
//		if it == nil {
//			select {
//			case <-o.Wake():
//			case <-ctx.Done():
//				return
//			}
//			continue
//		}
//		if err := write(it.Data); err != nil {
//			return // it stays queued for the next connection
//		}
//		o.Done(it)
//	}
package outbox

import "sync"

// Class says what happens to a frame that cannot be delivered right away.
type Class int

const (
	// Volatile frames are only worth something now (heartbeats,
	// terminal output): they are not queued while disconnected and are the
	// first to go when the outbox is full.
	Volatile Class = iota
	// Buffered frames are kept across a disconnect; when the outbox is full
	// the oldest ones are dropped.
	Buffered
	// Critical frames are never dropped.
	Critical
)

// Item is one queued frame.
type Item struct {
	Data  []byte
	Class Class
	// Key, when not empty, makes Push replace a queued frame with the same
	// key in place.
	Key string
}

// Outbox is safe for concurrent use. Create it with New.
type Outbox struct {
	mu      sync.Mutex
	items   []*Item
	max     int
	dropped int
	wake    chan struct{}
	idle    chan struct{} // closed while empty
}

// New returns an outbox that holds max frames (at least 1) before it drops.
func New(max int) *Outbox {
	if max < 1 {
		max = 1
	}
	idle := make(chan struct{})
	close(idle)
	return &Outbox{max: max, wake: make(chan struct{}, 1), idle: idle}
}

// Push appends it. A non-empty key replaces a queued frame with the same key
// in place (a newer snapshot of the same thing supersedes the older one).
func (o *Outbox) Push(it *Item) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if it.Key != "" {
		for i, old := range o.items {
			if old.Key == it.Key {
				o.items[i] = it
				o.signal()
				return
			}
		}
	}
	if len(o.items) == 0 {
		o.idle = make(chan struct{})
	}
	o.items = append(o.items, it)
	for len(o.items) > o.max {
		if !o.dropOldest(Volatile) && !o.dropOldest(Buffered) {
			break // only critical frames left: grow rather than lose one
		}
	}
	o.signal()
}

func (o *Outbox) dropOldest(c Class) bool {
	for i, it := range o.items {
		if it.Class == c {
			o.items = append(o.items[:i], o.items[i+1:]...)
			o.dropped++
			return true
		}
	}
	return false
}

// Wake receives after a Push; the writer waits on it when Head is nil.
func (o *Outbox) Wake() <-chan struct{} { return o.wake }

func (o *Outbox) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// Head returns the oldest frame without removing it.
func (o *Outbox) Head() *Item {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.items) == 0 {
		return nil
	}
	return o.items[0]
}

// Done removes it after a successful write. It may be gone already.
func (o *Outbox) Done(it *Item) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i, x := range o.items {
		if x == it {
			o.items = append(o.items[:i], o.items[i+1:]...)
			break
		}
	}
	o.closeIdleIfEmpty()
}

// PurgeVolatile forgets frames that make no sense on a later connection.
func (o *Outbox) PurgeVolatile() {
	o.mu.Lock()
	defer o.mu.Unlock()
	kept := o.items[:0]
	for _, it := range o.items {
		if it.Class != Volatile {
			kept = append(kept, it)
		}
	}
	for i := len(kept); i < len(o.items); i++ {
		o.items[i] = nil
	}
	o.items = kept
	o.closeIdleIfEmpty()
}

func (o *Outbox) closeIdleIfEmpty() {
	if len(o.items) == 0 {
		select {
		case <-o.idle:
		default:
			close(o.idle)
		}
	}
}

// Idle returns a channel that is closed while the outbox is empty. Take it
// again after each Push.
func (o *Outbox) Idle() <-chan struct{} {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.idle
}

// Stats reports how many frames wait and how many were dropped so far.
func (o *Outbox) Stats() (queued, dropped int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.items), o.dropped
}
