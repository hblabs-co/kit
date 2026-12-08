package ptyx

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const wait = 15 * time.Second

type recorder struct {
	mu    sync.Mutex
	out   map[string]*strings.Builder
	exits map[string]int
	sizes []int
}

func newRecorder() *recorder {
	return &recorder{out: map[string]*strings.Builder{}, exits: map[string]int{}}
}

func (r *recorder) onOutput(id string, data []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, done := r.exits[id]; done {
		panic("output after exit")
	}
	if r.out[id] == nil {
		r.out[id] = &strings.Builder{}
	}
	r.out[id].Write(data)
	r.sizes = append(r.sizes, len(data))
}

func (r *recorder) onExit(id string, code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, twice := r.exits[id]; twice {
		panic("exit reported twice")
	}
	r.exits[id] = code
}

func (r *recorder) output(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.out[id] == nil {
		return ""
	}
	return r.out[id].String()
}

func (r *recorder) exit(id string) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.exits[id]
	return c, ok
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newManager(t *testing.T, rec *recorder, opt Options) *Manager {
	t.Helper()
	if opt.Shell == "" {
		opt.Shell = "/bin/sh"
	}
	if opt.Dir == "" {
		opt.Dir = t.TempDir()
	}
	opt.Output, opt.Exit = rec.onOutput, rec.onExit
	m := New(opt)
	t.Cleanup(func() {
		m.CloseAll()
		eventually(t, "sessions to end", func() bool { return m.Count() == 0 })
	})
	return m
}

func open(t *testing.T, m *Manager, s Session) {
	t.Helper()
	if err := m.Open(s); err != nil {
		t.Fatalf("open %s: %v", s.ID, err)
	}
}

func TestCommandOutputSizeEnvAndExitCode(t *testing.T) {
	rec := newRecorder()
	m := newManager(t, rec, Options{Env: []string{"PATH=" + os.Getenv("PATH"), "GREETING=hello", "TERM=dumb"}})
	t.Setenv("PTYX_PARENT_ONLY", "must-not-be-visible")
	open(t, m, Session{ID: "s1", Cols: 100, Rows: 30,
		Command: "printf '%s %s\\n' \"$GREETING\" \"$TERM\"; env | grep -c PTYX_PARENT_ONLY; stty size; exit 3"})
	eventually(t, "exit", func() bool { _, ok := rec.exit("s1"); return ok })
	if code, _ := rec.exit("s1"); code != 3 {
		t.Fatalf("exit code %d", code)
	}
	out := rec.output("s1")
	if !strings.Contains(out, "hello dumb") || !strings.Contains(out, "30 100") {
		t.Fatalf("output: %q", out)
	}
	if !strings.Contains(out, "\n0\r\n") {
		t.Fatalf("the parent's environment leaked into the session: %q", out)
	}
	if m.Count() != 0 {
		t.Fatal("session not removed after exit")
	}
}

func TestSessionEnvAndDirOverrideOptions(t *testing.T) {
	rec := newRecorder()
	dir := t.TempDir()
	m := newManager(t, rec, Options{Env: []string{"PATH=" + os.Getenv("PATH"), "WHO=options"}})
	open(t, m, Session{ID: "own", Dir: dir, Env: []string{"PATH=" + os.Getenv("PATH"), "WHO=session"},
		Command: "echo who=$WHO; cd . && pwd -P"})
	open(t, m, Session{ID: "inherited", Command: "echo who=$WHO"})
	eventually(t, "exits", func() bool {
		_, a := rec.exit("own")
		_, b := rec.exit("inherited")
		return a && b
	})
	if out := rec.output("own"); !strings.Contains(out, "who=session") || !strings.Contains(out, strings.TrimPrefix(dir, "/private")) {
		t.Fatalf("own: %q (dir %s)", out, dir)
	}
	if out := rec.output("inherited"); !strings.Contains(out, "who=options") {
		t.Fatalf("inherited: %q", out)
	}
}

func TestNilEnvIsTheProcessEnvironment(t *testing.T) {
	rec := newRecorder()
	m := newManager(t, rec, Options{})
	t.Setenv("PTYX_FROM_PARENT", "visible")
	open(t, m, Session{ID: "s1", Command: "echo got=$PTYX_FROM_PARENT"})
	eventually(t, "exit", func() bool { _, ok := rec.exit("s1"); return ok })
	if out := rec.output("s1"); !strings.Contains(out, "got=visible") {
		t.Fatalf("output: %q", out)
	}
}

func TestInteractiveShellWriteResizeClose(t *testing.T) {
	rec := newRecorder()
	m := newManager(t, rec, Options{})
	open(t, m, Session{ID: "s1"})
	if err := m.Open(Session{ID: "s1"}); !errors.Is(err, ErrExists) {
		t.Fatalf("second open: %v", err)
	}
	if err := m.Open(Session{}); !errors.Is(err, ErrNoID) {
		t.Fatalf("open without id: %v", err)
	}
	if m.Count() != 1 || !m.Has("s1") || m.Has("nobody") {
		t.Fatalf("%d sessions, has s1: %v", m.Count(), m.Has("s1"))
	}
	if err := m.Write("s1", []byte("echo $((6*7))\n")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the answer", func() bool { return strings.Contains(rec.output("s1"), "42") })
	if err := m.Resize("s1", 132, 43); err != nil {
		t.Fatal(err)
	}
	_ = m.Write("s1", []byte("stty size\n"))
	eventually(t, "new size", func() bool { return strings.Contains(rec.output("s1"), "43 132") })
	if err := m.Resize("s1", 5000, 0); err != nil {
		t.Fatal(err)
	}
	_ = m.Write("s1", []byte("stty size\n"))
	eventually(t, "clamped size", func() bool { return strings.Contains(rec.output("s1"), "24 1000") })

	if err := m.Write("nobody", []byte("x")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("write to nobody: %v", err)
	}
	if err := m.Resize("nobody", 1, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resize of nobody: %v", err)
	}

	if err := m.Close("s1"); err != nil {
		t.Fatal(err)
	}
	_ = m.Close("s1") // twice while it ends: harmless
	eventually(t, "exit after close", func() bool { _, ok := rec.exit("s1"); return ok })
	if m.Count() != 0 {
		t.Fatal("session still open")
	}
	if err := m.Close("s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("close after exit: %v", err)
	}
}

func TestCloseKillsWhatIgnoresTheHangup(t *testing.T) {
	rec := newRecorder()
	m := newManager(t, rec, Options{KillGrace: 200 * time.Millisecond})
	open(t, m, Session{ID: "s1", Command: "trap '' HUP; echo ready; while :; do sleep 1; done"})
	eventually(t, "ready", func() bool { return strings.Contains(rec.output("s1"), "ready") })
	if err := m.Close("s1"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "exit", func() bool { _, ok := rec.exit("s1"); return ok })
	if code, _ := rec.exit("s1"); code != -1 {
		t.Fatalf("exit code %d, want -1 for a killed process", code)
	}
}

func TestSeveralSessionsLimitAndCloseAll(t *testing.T) {
	rec := newRecorder()
	m := newManager(t, rec, Options{MaxSessions: 3})
	if m.MaxSessions() != 3 {
		t.Fatalf("limit %d", m.MaxSessions())
	}
	for i := 1; i <= 3; i++ {
		open(t, m, Session{ID: fmt.Sprintf("s%d", i)})
	}
	for i := 1; i <= 3; i++ {
		_ = m.Write(fmt.Sprintf("s%d", i), []byte(fmt.Sprintf("echo session-$((%d*11))\n", i)))
	}
	for i := 1; i <= 3; i++ {
		id, want := fmt.Sprintf("s%d", i), fmt.Sprintf("session-%d", i*11)
		eventually(t, want, func() bool { return strings.Contains(rec.output(id), want) })
	}
	if strings.Contains(rec.output("s1"), "session-22") {
		t.Fatal("output of one session leaked into another")
	}
	if err := m.Open(Session{ID: "s4"}); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("fourth open: %v", err)
	}
	if _, ok := rec.exit("s4"); ok {
		t.Fatal("exit reported for a session that never opened")
	}

	m.CloseAll()
	eventually(t, "all sessions to end", func() bool { return m.Count() == 0 })
	for i := 1; i <= 3; i++ {
		eventually(t, "exit of every session", func() bool { _, ok := rec.exit(fmt.Sprintf("s%d", i)); return ok })
	}
	open(t, m, Session{ID: "s4", Command: "true"}) // room again
	eventually(t, "exit", func() bool { _, ok := rec.exit("s4"); return ok })
}

func TestLargeOutputIsChunked(t *testing.T) {
	rec := newRecorder()
	m := newManager(t, rec, Options{ChunkBytes: 1024})
	open(t, m, Session{ID: "s1", Command: "head -c 20000 /dev/zero | tr '\\0' 'x'; echo END"})
	eventually(t, "exit", func() bool { _, ok := rec.exit("s1"); return ok })
	out := rec.output("s1")
	if strings.Count(out, "x") != 20000 || !strings.Contains(out, "END") {
		t.Fatalf("got %d bytes", len(out))
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, n := range rec.sizes {
		if n > 1024 {
			t.Fatalf("chunk of %d bytes, limit 1024", n)
		}
	}
}

func TestMissingDirFallsBackAndCallbacksAreOptional(t *testing.T) {
	rec := newRecorder()
	m := newManager(t, rec, Options{Dir: "/nonexistent-dir"})
	open(t, m, Session{ID: "ok", Command: "pwd"})
	eventually(t, "exit", func() bool { _, ok := rec.exit("ok"); return ok })
	if code, _ := rec.exit("ok"); code != 0 {
		t.Fatalf("exit %d: %q", code, rec.output("ok"))
	}

	silent := New(Options{Shell: "/bin/sh"})
	if silent.MaxSessions() != DefaultMaxSessions {
		t.Fatalf("default limit %d", silent.MaxSessions())
	}
	if err := silent.Open(Session{ID: "s1", Command: "echo unheard"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the silent session to end", func() bool { return silent.Count() == 0 })
}

// An unknown shell name falls through to the next candidates.
func TestUnknownShellFallsBack(t *testing.T) {
	rec := newRecorder()
	m := newManager(t, rec, Options{Shell: "no-such-shell-anywhere"})
	open(t, m, Session{ID: "s1", Command: "echo fallback"})
	eventually(t, "exit", func() bool { _, ok := rec.exit("s1"); return ok })
	if !strings.Contains(rec.output("s1"), "fallback") {
		t.Fatalf("output: %q", rec.output("s1"))
	}
}

func TestClamp(t *testing.T) {
	for _, c := range []struct {
		v, def int
		want   uint16
	}{{0, 80, 80}, {-4, 24, 24}, {132, 80, 132}, {1000, 80, 1000}, {70000, 80, 1000}} {
		if got := Clamp(c.v, c.def); got != c.want {
			t.Fatalf("Clamp(%d, %d) = %d, want %d", c.v, c.def, got, c.want)
		}
	}
}
