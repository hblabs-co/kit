// Package sse fans typed values out to HTTP clients as Server-Sent Events.
//
// A Broker keeps one buffered channel per connected client. Publish never
// blocks: a client whose buffer is full is disconnected and is expected to
// reconnect and reload its state. For a signal-only broadcaster without
// payloads see httpx.SSEHub.
package sse

import (
	"bytes"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hblabs-co/kit/core/constants"
)

const (
	// DefaultPing is the default interval of the ": ping" comment line.
	DefaultPing = 20 * time.Second
	// DefaultBuffer is how many values may wait for one slow client before
	// its stream is closed.
	DefaultBuffer = 256
)

// Encoder turns a value into the fields of one event. An empty id or event
// leaves that line out. A nil data skips the value altogether.
type Encoder[T any] func(v T) (id, event string, data []byte)

type client[T any] struct {
	filter func(T) bool
	ch     chan T
	// overflow is closed when the client was too slow.
	overflow chan struct{}
	once     sync.Once
}

// Broker streams published values to every connected client.
// The zero value is not usable: build one with New.
type Broker[T any] struct {
	encode Encoder[T]

	mu      sync.Mutex
	ping    time.Duration
	buffer  int
	clients map[*client[T]]struct{}

	done     chan struct{} // closed by Close: every stream ends
	doneOnce sync.Once
}

// New returns a Broker that writes values with encode, pings every
// DefaultPing and buffers DefaultBuffer values per client.
func New[T any](encode Encoder[T]) *Broker[T] {
	return &Broker[T]{
		encode:  encode,
		ping:    DefaultPing,
		buffer:  DefaultBuffer,
		clients: map[*client[T]]struct{}{},
		done:    make(chan struct{}),
	}
}

// SetPing changes the keep-alive interval of streams opened from now on.
// Zero or less disables the ping.
func (b *Broker[T]) SetPing(d time.Duration) {
	b.mu.Lock()
	b.ping = d
	b.mu.Unlock()
}

// SetBuffer changes how many values may wait for one client, for streams
// opened from now on. Values below one are ignored.
func (b *Broker[T]) SetBuffer(n int) {
	if n < 1 {
		return
	}
	b.mu.Lock()
	b.buffer = n
	b.mu.Unlock()
}

// Publish hands v to every client whose filter accepts it. It never blocks:
// a client with a full buffer is disconnected instead. Filters run inside
// Publish, so they must be quick and must not call the Broker.
func (b *Broker[T]) Publish(v T) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.clients {
		if c.filter != nil && !c.filter(v) {
			continue
		}
		select {
		case c.ch <- v:
		default:
			c.once.Do(func() { close(c.overflow) })
		}
	}
}

// Clients reports how many streams are open.
func (b *Broker[T]) Clients() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.clients)
}

// Close ends every open stream, so that a graceful server shutdown does
// not wait for them. It is safe to call more than once.
func (b *Broker[T]) Close() {
	b.doneOnce.Do(func() { close(b.done) })
}

// Serve streams published values to one client until the client goes away,
// falls too far behind or the Broker is closed. A nil filter accepts every
// value. The response is 200 with a ": connected" comment as first line.
func (b *Broker[T]) Serve(w http.ResponseWriter, r *http.Request, filter func(T) bool) {
	rc := http.NewResponseController(w)
	// The server's read and write timeouts are meant for ordinary requests:
	// with them in place a stream would be cut after a few seconds (the
	// read deadline cancels the request context once it passes).
	_ = rc.SetWriteDeadline(time.Time{})
	_ = rc.SetReadDeadline(time.Time{})

	b.mu.Lock()
	c := &client[T]{filter: filter, ch: make(chan T, b.buffer), overflow: make(chan struct{})}
	interval := b.ping
	b.clients[c] = struct{}{}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.clients, c)
		b.mu.Unlock()
	}()

	hd := w.Header()
	hd.Set(constants.HeaderContentType, "text/event-stream")
	hd.Set(constants.HeaderCacheControl, "no-cache, no-store, must-revalidate")
	hd.Set(constants.HeaderConnection, "keep-alive")
	hd.Set(constants.HeaderXAccelBuffering, "no") // no proxy buffering
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte(": connected\n\n")); err != nil || rc.Flush() != nil {
		return
	}

	var pingC <-chan time.Time
	if interval > 0 {
		t := time.NewTicker(interval)
		defer t.Stop()
		pingC = t.C
	}
	var buf bytes.Buffer
	for {
		select {
		case <-r.Context().Done():
			return
		case <-c.overflow:
			return
		case <-b.done:
			return
		case <-pingC:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil || rc.Flush() != nil {
				return
			}
		case v := <-c.ch:
			id, event, data := b.encode(v)
			if data == nil {
				continue
			}
			buf.Reset()
			writeEvent(&buf, id, event, data)
			if _, err := w.Write(buf.Bytes()); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}

var lineBreaks = strings.NewReplacer("\r", "", "\n", "")

// writeEvent appends one event in wire format. Line breaks are removed from
// id and event; data is split into one "data:" line per line.
func writeEvent(buf *bytes.Buffer, id, event string, data []byte) {
	if id != "" {
		buf.WriteString("id: ")
		buf.WriteString(lineBreaks.Replace(id))
		buf.WriteByte('\n')
	}
	if event != "" {
		buf.WriteString("event: ")
		buf.WriteString(lineBreaks.Replace(event))
		buf.WriteByte('\n')
	}
	for {
		line, rest, more := bytes.Cut(data, []byte("\n"))
		buf.WriteString("data: ")
		buf.Write(bytes.TrimSuffix(line, []byte("\r")))
		buf.WriteByte('\n')
		if !more {
			break
		}
		data = rest
	}
	buf.WriteByte('\n')
}
