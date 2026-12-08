package sse

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

type msg struct {
	ID, Kind, Body string
}

func encodeMsg(m msg) (string, string, []byte) {
	if m.Kind == "skip" {
		return m.ID, m.Kind, nil
	}
	return m.ID, m.Kind, []byte(m.Body)
}

// serve starts a test server whose only route streams b, keeping messages
// of the kind named by ?kind= (all without it).
func serve(t *testing.T, b *Broker[msg]) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := r.URL.Query().Get("kind")
		if kind == "" {
			b.Serve(w, r, nil)
			return
		}
		b.Serve(w, r, func(m msg) bool { return m.Kind == kind })
	}))
	t.Cleanup(srv.Close)
	return srv
}

type stream struct {
	resp  *http.Response
	lines chan string
}

// open connects and reads lines in the background; "<closed>" marks the end.
func open(t *testing.T, url string) *stream {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	s := &stream{resp: resp, lines: make(chan string, 1024)}
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			s.lines <- sc.Text()
		}
		s.lines <- "<closed>"
	}()
	return s
}

// next returns the next line, empty ones included.
func (s *stream) next(t *testing.T) string {
	t.Helper()
	select {
	case l := <-s.lines:
		return l
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for a line")
		return ""
	}
}

func (s *stream) expect(t *testing.T, want ...string) {
	t.Helper()
	for i, w := range want {
		if got := s.next(t); got != w {
			t.Fatalf("line %d: got %q want %q", i, got, w)
		}
	}
}

func waitClients[T any](t *testing.T, b *Broker[T], n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for b.Clients() != n {
		if time.Now().After(deadline) {
			t.Fatalf("clients=%d want %d", b.Clients(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestServeHeadersAndDelivery(t *testing.T) {
	b := New(encodeMsg)
	defer b.Close()
	srv := serve(t, b)
	s := open(t, srv.URL)

	if s.resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", s.resp.StatusCode)
	}
	for k, want := range map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-cache, no-store, must-revalidate",
		"X-Accel-Buffering": "no",
	} {
		if got := s.resp.Header.Get(k); got != want {
			t.Errorf("%s=%q want %q", k, got, want)
		}
	}
	s.expect(t, ": connected", "")
	waitClients(t, b, 1)

	b.Publish(msg{ID: "1", Kind: "job.updated", Body: `{"a":1}`})
	b.Publish(msg{ID: "2", Kind: "skip"})
	b.Publish(msg{Body: "plain"})
	b.Publish(msg{ID: "4\n", Kind: "x\r\ny", Body: "one\ntwo\r\nthree"})
	s.expect(t,
		"id: 1", "event: job.updated", `data: {"a":1}`, "",
		"data: plain", "",
		"id: 4", "event: xy", "data: one", "data: two", "data: three", "",
	)
}

// The exact bytes of one event, as a client that sets no fields aside sees them.
func TestWriteEventBytes(t *testing.T) {
	for _, c := range []struct {
		id, event, data, want string
	}{
		{"01J", "job.updated", `{"id":"01J"}`, "id: 01J\nevent: job.updated\ndata: {\"id\":\"01J\"}\n\n"},
		{"", "tick", "x", "event: tick\ndata: x\n\n"},
		{"7", "", "x", "id: 7\ndata: x\n\n"},
		{"", "", "", "data: \n\n"},
		{"", "", "a\n", "data: a\ndata: \n\n"},
	} {
		var buf bytes.Buffer
		writeEvent(&buf, c.id, c.event, []byte(c.data))
		if buf.String() != c.want {
			t.Errorf("writeEvent(%q,%q,%q)=%q want %q", c.id, c.event, c.data, buf.String(), c.want)
		}
	}
}

func TestFilterPerClient(t *testing.T) {
	b := New(encodeMsg)
	defer b.Close()
	srv := serve(t, b)
	all := open(t, srv.URL)
	red := open(t, srv.URL+"?kind=red")
	all.expect(t, ": connected", "")
	red.expect(t, ": connected", "")
	waitClients(t, b, 2)

	b.Publish(msg{ID: "1", Kind: "blue", Body: "b"})
	b.Publish(msg{ID: "2", Kind: "red", Body: "r"})

	all.expect(t, "id: 1", "event: blue", "data: b", "", "id: 2", "event: red", "data: r", "")
	red.expect(t, "id: 2", "event: red", "data: r", "")
}

func TestPing(t *testing.T) {
	b := New(encodeMsg)
	defer b.Close()
	b.SetPing(10 * time.Millisecond)
	srv := serve(t, b)
	s := open(t, srv.URL)
	s.expect(t, ": connected", "", ": ping", "", ": ping", "")

	// Values still arrive between pings.
	b.Publish(msg{ID: "1", Kind: "k", Body: "v"})
	for s.next(t) != "id: 1" {
	}
	s.expect(t, "event: k", "data: v", "")
}

func TestPingDisabled(t *testing.T) {
	b := New(encodeMsg)
	defer b.Close()
	b.SetPing(0)
	srv := serve(t, b)
	s := open(t, srv.URL)
	s.expect(t, ": connected", "")
	select {
	case l := <-s.lines:
		t.Fatalf("unexpected line %q", l)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestCloseEndsStreams(t *testing.T) {
	b := New(encodeMsg)
	srv := serve(t, b)
	one, two := open(t, srv.URL), open(t, srv.URL)
	one.expect(t, ": connected", "")
	two.expect(t, ": connected", "")
	waitClients(t, b, 2)

	b.Close()
	b.Close() // twice is fine
	one.expect(t, "<closed>")
	two.expect(t, "<closed>")
	waitClients(t, b, 0)

	// Publishing after Close does not panic or block.
	b.Publish(msg{ID: "1", Body: "x"})

	// A stream opened after Close ends at once.
	late := open(t, srv.URL)
	late.expect(t, ": connected", "", "<closed>")
	waitClients(t, b, 0)
}

func TestClientDisconnect(t *testing.T) {
	b := New(encodeMsg)
	defer b.Close()
	srv := serve(t, b)
	stay, leave := open(t, srv.URL), open(t, srv.URL)
	stay.expect(t, ": connected", "")
	leave.expect(t, ": connected", "")
	waitClients(t, b, 2)

	leave.resp.Body.Close()
	waitClients(t, b, 1)

	b.Publish(msg{ID: "1", Kind: "k", Body: "v"})
	stay.expect(t, "id: 1", "event: k", "data: v", "")
}

// gatedWriter blocks every Write until the gate is opened, like a client
// that does not read.
type gatedWriter struct {
	gate   chan struct{}
	header http.Header

	mu   sync.Mutex
	body bytes.Buffer
	code int
}

func newGatedWriter() *gatedWriter {
	return &gatedWriter{gate: make(chan struct{}), header: http.Header{}}
}

func (g *gatedWriter) Header() http.Header { return g.header }
func (g *gatedWriter) WriteHeader(code int) {
	g.mu.Lock()
	g.code = code
	g.mu.Unlock()
}
func (g *gatedWriter) Write(p []byte) (int, error) {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.body.Write(p)
}
func (g *gatedWriter) Flush() {}

func TestSlowClientIsDropped(t *testing.T) {
	b := New(encodeMsg)
	defer b.Close()
	b.SetBuffer(4)

	slow := newGatedWriter()
	slowDone := make(chan struct{})
	go func() {
		defer close(slowDone)
		b.Serve(slow, httptest.NewRequest("GET", "/", nil), nil)
	}()
	srv := serve(t, b)
	fast := open(t, srv.URL)
	fast.expect(t, ": connected", "")
	waitClients(t, b, 2)

	// The slow client is stuck in its first write: four values fit, the
	// fifth overflows. Publish must not block on it.
	for i := 1; i <= 5; i++ {
		b.Publish(msg{ID: strconv.Itoa(i), Body: "x"})
	}
	close(slow.gate)
	select {
	case <-slowDone:
	case <-time.After(3 * time.Second):
		t.Fatal("slow client was not dropped")
	}
	waitClients(t, b, 1)

	// The other client got everything.
	for i := 1; i <= 5; i++ {
		fast.expect(t, "id: "+strconv.Itoa(i), "data: x", "")
	}
}

func TestDefaultBufferHoldsExactly256(t *testing.T) {
	b := New(encodeMsg)
	defer b.Close()
	b.SetBuffer(0) // ignored

	w := newGatedWriter()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.Serve(w, httptest.NewRequest("GET", "/", nil).WithContext(ctx), nil)
	}()
	waitClients(t, b, 1)

	var c *client[msg]
	b.mu.Lock()
	for c = range b.clients {
	}
	b.mu.Unlock()
	overflowed := func() bool {
		select {
		case <-c.overflow:
			return true
		default:
			return false
		}
	}

	for i := 0; i < DefaultBuffer; i++ {
		b.Publish(msg{ID: "n", Body: "x"})
	}
	if overflowed() {
		t.Fatalf("overflow before %d values", DefaultBuffer+1)
	}
	b.Publish(msg{ID: "n", Body: "x"})
	b.Publish(msg{ID: "n", Body: "x"}) // a second overflow must not panic
	if !overflowed() {
		t.Fatal("overflow not signalled")
	}
	cancel()
	close(w.gate)
	<-done
}

// noFlushWriter cannot flush: the stream ends after the first write.
type noFlushWriter struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func (n *noFlushWriter) Header() http.Header         { return n.header }
func (n *noFlushWriter) WriteHeader(code int)        { n.code = code }
func (n *noFlushWriter) Write(p []byte) (int, error) { return n.body.Write(p) }

func TestServeReturnsWhenFlushIsUnsupported(t *testing.T) {
	b := New(encodeMsg)
	defer b.Close()
	w := &noFlushWriter{header: http.Header{}}
	b.Serve(w, httptest.NewRequest("GET", "/", nil), nil) // must return
	if w.code != http.StatusOK || w.body.String() != ": connected\n\n" {
		t.Fatalf("code %d body %q", w.code, w.body.String())
	}
	if b.Clients() != 0 {
		t.Fatalf("clients=%d", b.Clients())
	}
}

func TestConcurrentPublishAndClients(t *testing.T) {
	b := New(encodeMsg)
	srv := serve(t, b)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(srv.URL)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)
		}()
	}
	waitClients(t, b, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				b.Publish(msg{ID: strconv.Itoa(j), Kind: "k", Body: "v"})
				_ = b.Clients()
			}
		}()
	}
	b.Close()
	wg.Wait()
	waitClients(t, b, 0)
}
