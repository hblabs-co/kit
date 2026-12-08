package sysusage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func TestContainer(t *testing.T) {
	cg, proc := t.TempDir(), t.TempDir()
	write(t, cg, "cpu.stat", "usage_usec 10000000\nuser_usec 1\n")
	write(t, cg, "cpu.max", "200000 100000\n") // 2 CPUs
	write(t, cg, "memory.current", "524288000\n")
	write(t, cg, "memory.stat", "anon 1\ninactive_file 104857600\n")
	write(t, cg, "memory.max", "1073741824\n")
	write(t, proc, "meminfo", "MemTotal: 8000000 kB\n")
	write(t, proc, "stat", "cpu 1 1 1 1 1 1 1 1\n")

	c := &clock{t: time.Unix(1000, 0)}
	s := newSampler(pick(cg, proc), c.now)
	if s.Scope() != ScopeContainer {
		t.Fatalf("scope %q", s.Scope())
	}
	// 10 s later the container has used 5 more CPU seconds of its 2 CPUs: 25 %.
	c.t = c.t.Add(10 * time.Second)
	write(t, cg, "cpu.stat", "usage_usec 15000000\n")
	got := s.Read()
	if got.CPUPercent != 25 || got.CPUs != 2 || got.MemUsed != 524288000-104857600 || got.MemTotal != 1073741824 || got.Scope != ScopeContainer || !got.At.Equal(c.t) {
		t.Fatalf("%+v", got)
	}
	// A second Read within MinInterval is the same Sample.
	c.t = c.t.Add(time.Second)
	write(t, cg, "cpu.stat", "usage_usec 99000000\n")
	if again := s.Read(); again != got {
		t.Fatalf("a Read within MinInterval took a new reading: %+v", again)
	}
	// No memory limit: the machine's memory is the total. No CPU quota: its CPUs.
	write(t, cg, "memory.max", "max\n")
	write(t, cg, "cpu.max", "max 100000\n")
	c.t = c.t.Add(time.Minute)
	if got := s.Read(); got.MemTotal != 8000000*1024 || got.CPUs < 1 || got.CPUPercent > 100 {
		t.Fatalf("%+v", got)
	}
	// The files vanish: the last Sample stays.
	last := s.Read()
	_ = os.Remove(filepath.Join(cg, "cpu.stat"))
	c.t = c.t.Add(time.Minute)
	if got := s.Read(); got != last {
		t.Fatalf("%+v, want the previous sample", got)
	}
}

func TestHost(t *testing.T) {
	proc := t.TempDir()
	write(t, proc, "stat", "cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 1 1 1\n")
	write(t, proc, "meminfo", "MemTotal:       16000000 kB\nMemFree: 1 kB\nMemAvailable:   12000000 kB\n")
	c := &clock{t: time.Unix(1000, 0)}
	s := newSampler(pick(t.TempDir(), proc), c.now)
	if s.Scope() != ScopeHost {
		t.Fatalf("scope %q", s.Scope())
	}
	// 1000 more ticks, 300 of them busy (iowait and idle are not).
	write(t, proc, "stat", "cpu  300 0 200 1300 200 0 0 0 0 0\n")
	c.t = c.t.Add(5 * time.Second)
	got := s.Read()
	if got.CPUPercent != 30 || got.MemTotal != 16000000*1024 || got.MemUsed != 4000000*1024 {
		t.Fatalf("%+v", got)
	}
}

func TestProcess(t *testing.T) {
	c := &clock{t: time.Unix(1000, 0)}
	s := newSampler(pick(t.TempDir(), t.TempDir()), c.now)
	if s.Scope() != ScopeProcess {
		t.Fatalf("scope %q", s.Scope())
	}
	x := 0
	for i := 0; i < 20_000_000; i++ { // use some CPU
		x += i % 7
	}
	_ = x
	c.t = c.t.Add(3 * time.Second)
	got := s.Read()
	if got.MemUsed == 0 || got.CPUs < 1 || got.CPUPercent < 0 || got.CPUPercent > 100 || got.MemTotal != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestNewReadsThisMachine(t *testing.T) {
	s := New()
	if got := s.Read(); got.Scope == "" || got.CPUs <= 0 || got.MemUsed == 0 {
		t.Fatalf("%+v", got)
	}
}
