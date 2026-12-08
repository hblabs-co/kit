package filestore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/docstore"
	"github.com/hblabs-co/kit/core/docstore/storetest"
)

var ctx = context.Background()

func open(t *testing.T, dir string, o Options) *Store {
	t.Helper()
	s, err := OpenWith(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) docstore.Store {
		return open(t, t.TempDir(), Options{FlushDelay: 5 * time.Millisecond, SweepInterval: 50 * time.Millisecond})
	})
}

// The suite must also hold when every operation is followed by a reload from
// disk: what is in memory and what is in the log must be the same thing.
func TestConformanceReopened(t *testing.T) {
	storetest.Run(t, func(t *testing.T) docstore.Store {
		r := &reopening{t: t, dir: t.TempDir()}
		r.s = open(t, r.dir, reopenOptions)
		return r
	})
}

var reopenOptions = Options{NoSync: true, CompactMinBytes: 512}

// reopening closes and reopens the store before every read. Writers share
// the current store; a reader swaps it while no writer is active.
type reopening struct {
	t   *testing.T
	dir string
	mu  sync.RWMutex
	s   *Store
}

func (r *reopening) fresh() *Store {
	r.mu.Lock()
	defer r.mu.Unlock()
	must(r.t, r.s.Close(ctx))
	r.s = open(r.t, r.dir, reopenOptions)
	return r.s
}

func (r *reopening) Get(c context.Context, col, id string, out any) error {
	return r.fresh().Get(c, col, id, out)
}
func (r *reopening) List(c context.Context, col string, q docstore.Query, out any) error {
	return r.fresh().List(c, col, q, out)
}
func (r *reopening) Count(c context.Context, col string, q docstore.Query) (int, error) {
	return r.fresh().Count(c, col, q)
}
func (r *reopening) Put(c context.Context, col, id string, doc any, o ...docstore.PutOptions) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.s.Put(c, col, id, doc, o...)
}
func (r *reopening) Insert(c context.Context, col, id string, doc any, o ...docstore.PutOptions) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.s.Insert(c, col, id, doc, o...)
}
func (r *reopening) Update(c context.Context, col, id string, doc any, mutate func() error) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.s.Update(c, col, id, doc, mutate)
}
func (r *reopening) Delete(c context.Context, col, id string) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.s.Delete(c, col, id)
}
func (r *reopening) DeleteWhere(c context.Context, col string, q docstore.Query) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.s.DeleteWhere(c, col, q)
}
func (r *reopening) Ping(c context.Context) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.s.Ping(c)
}
func (r *reopening) Close(c context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.s.Close(c)
}

func TestPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	at := docstore.Now()
	must(t, s.Put(ctx, storetest.ColJobs, "j1", storetest.Job{ID: "j1", OrgID: "w", State: storetest.JobQueued, CreatedAt: at}))
	must(t, s.Put(ctx, storetest.ColJobs, "j2", storetest.Job{ID: "j2", OrgID: "w"}))
	must(t, s.Put(ctx, storetest.ColSessions, "s1", storetest.Session{ID: "s1"}, docstore.PutOptions{TTL: time.Hour}))
	must(t, s.Put(ctx, storetest.ColSessions, "gone", storetest.Session{ID: "gone"}, docstore.PutOptions{TTL: time.Millisecond}))
	must(t, s.Put(ctx, "odd/name with space", "x", map[string]any{"id": "x"}))
	var j storetest.Job
	must(t, s.Update(ctx, storetest.ColJobs, "j1", &j, func() error { j.State = storetest.JobRunning; j.Attempts = 2; return nil }))
	must(t, s.Delete(ctx, storetest.ColJobs, "j2"))
	time.Sleep(5 * time.Millisecond)
	must(t, s.Close(ctx))
	must(t, s.Close(ctx)) // idempotent
	if err := s.Ping(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Ping after Close: %v", err)
	}
	if err := s.Put(ctx, storetest.ColJobs, "late", storetest.Job{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Put after Close: %v", err)
	}

	s = open(t, dir, Options{})
	defer s.Close(ctx)
	must(t, s.Get(ctx, storetest.ColJobs, "j1", &j))
	if j.State != storetest.JobRunning || j.Attempts != 2 || !j.CreatedAt.Equal(at.Time) {
		t.Fatalf("reloaded job: %+v", j)
	}
	if err := s.Get(ctx, storetest.ColJobs, "j2", &j); !errors.Is(err, docstore.ErrNotFound) {
		t.Fatalf("deleted job came back: %v", err)
	}
	var sess storetest.Session
	must(t, s.Get(ctx, storetest.ColSessions, "s1", &sess))
	if err := s.Get(ctx, storetest.ColSessions, "gone", &sess); !errors.Is(err, docstore.ErrNotFound) {
		t.Fatalf("expired session came back: %v", err)
	}
	if got := strings.Join(s.Collections(), "|"); got != "jobs|odd/name with space|sessions" {
		t.Fatalf("collections: %s", got)
	}
	// The remaining TTL survives the reload.
	var exp time.Time
	must(t, s.Export(ctx, storetest.ColSessions, func(id string, _ json.RawMessage, e time.Time) error {
		if id == "s1" {
			exp = e
		}
		return nil
	}))
	if d := time.Until(exp); d < 59*time.Minute || d > time.Hour {
		t.Fatalf("expiry after reload: in %v", d)
	}
}

func TestDebouncedFlushReachesDisk(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{FlushDelay: 20 * time.Millisecond})
	defer s.Close(ctx)
	for i := 0; i < 50; i++ {
		must(t, s.Put(ctx, "c", fmt.Sprint(i), map[string]any{"n": i}))
	}
	path := filepath.Join(dir, "c.jsonl")
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(path)
		if bytes.Count(b, []byte("\n")) == 50 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("writes did not reach disk without an explicit Flush (%d bytes)", len(b))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := s.Stats(); st.Appends > 10 {
		t.Fatalf("50 quick writes took %d appends; the flush is not debounced", st.Appends)
	}
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{})
	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Open: %v, want ErrLocked", err)
	}
	must(t, s.Close(ctx))
	s2, err := Open(dir)
	must(t, err)
	must(t, s2.Close(ctx))
}

// copyDir takes the on-disk state as a crash would leave it.
func copyDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	items, err := os.ReadDir(src)
	must(t, err)
	for _, it := range items {
		b, err := os.ReadFile(filepath.Join(src, it.Name()))
		must(t, err)
		must(t, os.WriteFile(filepath.Join(dst, it.Name()), b, 0o600))
	}
	return dst
}

func TestCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{FlushDelay: time.Hour}) // only explicit flushes
	defer s.Close(ctx)
	for i := 0; i < 10; i++ {
		must(t, s.Put(ctx, "c", fmt.Sprint(i), map[string]any{"n": i}))
	}
	must(t, s.Flush())
	must(t, s.Put(ctx, "c", "unflushed", map[string]any{"n": -1}))

	count := func(dir string) int {
		t.Helper()
		r := open(t, dir, Options{})
		defer r.Close(ctx)
		n, err := r.Count(ctx, "c", docstore.Query{})
		must(t, err)
		return n
	}

	// Killed without Close: everything flushed is there, the rest is not.
	if n := count(copyDir(t, dir)); n != 10 {
		t.Fatalf("after crash: %d documents, want 10", n)
	}

	// Killed in the middle of an append: the torn record is dropped, the log
	// is usable again, and the next write lands after the good part.
	torn := copyDir(t, dir)
	path := filepath.Join(torn, "c.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = f.WriteString(`{"op":"put","id":"torn","doc":{"n":1`)
	must(t, err)
	must(t, f.Close())
	r := open(t, torn, Options{})
	n, err := r.Count(ctx, "c", docstore.Query{})
	must(t, err)
	if n != 10 {
		t.Fatalf("after torn write: %d documents, want 10", n)
	}
	must(t, r.Put(ctx, "c", "after", map[string]any{"n": 11}))
	must(t, r.Close(ctx))
	if n := count(torn); n != 11 {
		t.Fatalf("after torn write and one more Put: %d documents, want 11", n)
	}

	// Killed during compaction, before the rename: the temp file is ignored.
	half := copyDir(t, dir)
	must(t, os.WriteFile(filepath.Join(half, "c.jsonl.tmp"), []byte(`{"op":"put","id":"0","doc":{"n":`), 0o600))
	if n := count(half); n != 10 {
		t.Fatalf("after interrupted compaction: %d documents, want 10", n)
	}
	if _, err := os.Stat(filepath.Join(half, "c.jsonl.tmp")); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}

	// Damage in the middle of a log is not silently skipped.
	bad := copyDir(t, dir)
	path = filepath.Join(bad, "c.jsonl")
	b, err := os.ReadFile(path)
	must(t, err)
	lines := bytes.SplitAfter(b, []byte("\n"))
	lines[3] = []byte("{garbage\n")
	must(t, os.WriteFile(path, bytes.Join(lines, nil), 0o600))
	if _, err := Open(bad); err == nil || !strings.Contains(err.Error(), "corrupt at line 4") {
		t.Fatalf("corrupt log: %v", err)
	}
	// ... and the failed Open released the lock.
	must(t, os.WriteFile(path, b, 0o600))
	if n := count(bad); n != 10 {
		t.Fatalf("after repair: %d", n)
	}
}

func TestCompaction(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{FlushDelay: time.Hour, CompactMinBytes: 4 << 10})
	pad := strings.Repeat("x", 200)
	for i := 0; i < 20; i++ {
		must(t, s.Put(ctx, "c", fmt.Sprint("keep", i), map[string]any{"n": i, "pad": pad}))
	}
	path := filepath.Join(dir, "c.jsonl")
	var maxSize int64
	for round := 0; round < 300; round++ {
		must(t, s.Put(ctx, "c", "hot", map[string]any{"n": round, "pad": pad}))
		must(t, s.Put(ctx, "c", "temp", map[string]any{"n": round}))
		must(t, s.Delete(ctx, "c", "temp"))
		must(t, s.Flush())
		fi, err := os.Stat(path)
		must(t, err)
		maxSize = max(maxSize, fi.Size())
	}
	st := s.Stats()
	if st.Compactions == 0 {
		t.Fatal("log was never compacted")
	}
	// 21 live documents of about 240 bytes: the log must stay near twice that.
	if maxSize > 16<<10 {
		t.Fatalf("log grew to %d bytes", maxSize)
	}
	if st.Compactions > 60 {
		t.Fatalf("%d compactions for 300 flushes: compaction is not amortised", st.Compactions)
	}
	must(t, s.Close(ctx))

	s = open(t, dir, Options{})
	defer s.Close(ctx)
	var hot struct {
		N int `json:"n"`
	}
	must(t, s.Get(ctx, "c", "hot", &hot))
	n, err := s.Count(ctx, "c", docstore.Query{})
	must(t, err)
	if hot.N != 299 || n != 21 {
		t.Fatalf("after compaction and reload: hot=%d count=%d", hot.N, n)
	}
}

func TestFlushErrorIsReportedAndRepaired(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, Options{FlushDelay: time.Hour})
	defer s.Close(ctx)
	must(t, s.Put(ctx, "c", "a", map[string]any{"n": 1}))
	must(t, s.Flush())

	// Break the append handle behind the store's back.
	s.ioMu.Lock()
	must(t, s.cols["c"].file.Close())
	s.ioMu.Unlock()

	must(t, s.Put(ctx, "c", "b", map[string]any{"n": 2}))
	if err := s.Flush(); err == nil {
		t.Fatal("Flush on a closed file reported success")
	}
	if err := s.Ping(ctx); err == nil {
		t.Fatal("Ping is healthy although the last flush failed")
	}
	// The next flush rewrites the log from memory; nothing is lost.
	must(t, s.Flush())
	must(t, s.Ping(ctx))
	r := open(t, copyDir(t, dir), Options{})
	defer r.Close(ctx)
	n, err := r.Count(ctx, "c", docstore.Query{})
	must(t, err)
	if n != 2 {
		t.Fatalf("%d documents on disk after repair, want 2", n)
	}
}

func TestRejectsNonObjects(t *testing.T) {
	s := open(t, t.TempDir(), Options{})
	defer s.Close(ctx)
	if err := s.Put(ctx, "c", "a", "just a string"); err == nil {
		t.Fatal("Put accepted a non-object document")
	}
	if err := s.Put(ctx, "", "a", map[string]any{}); err == nil {
		t.Fatal("Put accepted an empty collection name")
	}
}
