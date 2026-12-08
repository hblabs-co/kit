// Package sysusage measures how much CPU and memory a service uses, for a
// status page or a heartbeat: the whole container when it runs in one
// (cgroup v2), else the whole machine (Linux), else only the process.
//
//	usage := sysusage.New()
//	...
//	s := usage.Read() // s.CPUPercent since the previous Read, s.MemUsed now
package sysusage

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What a Sample measures.
const (
	ScopeContainer = "container" // the cgroup of the container: every process in it
	ScopeHost      = "host"      // the whole machine
	ScopeProcess   = "process"   // only this process
)

// Sample is one reading.
type Sample struct {
	// CPUPercent is the share of the available CPUs in use since the previous
	// reading, 0..100. The first reading of a Sampler covers the time since New.
	CPUPercent float64
	// CPUs is how many CPUs are available: the container's quota when it has
	// one (possibly a fraction), else the machine's count.
	CPUs float64
	// MemUsed is memory in use in bytes, without the file cache that the
	// kernel gives back on demand. MemTotal is the limit or the machine's
	// memory; 0 when unknown.
	MemUsed, MemTotal uint64
	Scope             string
	At                time.Time
}

// MinInterval is the shortest time between two real readings of a Sampler:
// a Read before that returns the previous Sample, so that several callers
// polling at once do not shrink each other's CPU window to nothing.
const MinInterval = 2 * time.Second

// reading is the raw state of a source. CPU use is busy/total when the
// source counts both (machine-wide ticks), else busy seconds over wall time
// times the CPUs.
type reading struct {
	busy, total       float64
	cpus              float64
	memUsed, memTotal uint64
}

type source interface {
	scope() string
	read() (reading, error)
}

// Sampler reads usage and remembers the previous reading to turn CPU time
// into a percentage. It is safe for concurrent use.
type Sampler struct {
	mu     sync.Mutex
	src    source
	now    func() time.Time
	prev   reading
	prevAt time.Time
	last   Sample
}

// New picks what can be measured on this machine and takes the first
// reading, so that the first Read already has a CPU window.
func New() *Sampler { return newSampler(pick("/sys/fs/cgroup", "/proc"), time.Now) }

func newSampler(src source, now func() time.Time) *Sampler {
	s := &Sampler{src: src, now: now}
	s.prev, _ = src.read()
	s.prevAt = now()
	s.last = Sample{CPUs: s.prev.cpus, MemUsed: s.prev.memUsed, MemTotal: s.prev.memTotal, Scope: src.scope(), At: s.prevAt}
	return s
}

func pick(cgroupRoot, procRoot string) source {
	if _, err := os.Stat(filepath.Join(cgroupRoot, "memory.current")); err == nil {
		if _, err := os.Stat(filepath.Join(cgroupRoot, "cpu.stat")); err == nil {
			return cgroupSource{root: cgroupRoot, proc: procRoot}
		}
	}
	if _, err := os.Stat(filepath.Join(procRoot, "meminfo")); err == nil {
		if _, err := os.Stat(filepath.Join(procRoot, "stat")); err == nil {
			return hostSource{proc: procRoot}
		}
	}
	return processSource{}
}

// Scope says what this Sampler measures (a Scope* constant).
func (s *Sampler) Scope() string { return s.src.scope() }

// Read returns the current usage. When the source cannot be read (it
// disappeared), the previous Sample is returned.
func (s *Sampler) Read() Sample {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	wall := now.Sub(s.prevAt)
	if wall < MinInterval {
		return s.last
	}
	cur, err := s.src.read()
	if err != nil {
		return s.last
	}
	out := Sample{CPUs: cur.cpus, MemUsed: cur.memUsed, MemTotal: cur.memTotal, Scope: s.src.scope(), At: now}
	switch {
	case cur.total > s.prev.total: // machine-wide ticks
		out.CPUPercent = 100 * (cur.busy - s.prev.busy) / (cur.total - s.prev.total)
	case cur.total == 0 && cur.cpus > 0: // seconds of CPU over wall time
		out.CPUPercent = 100 * (cur.busy - s.prev.busy) / (wall.Seconds() * cur.cpus)
	}
	if out.CPUPercent < 0 {
		out.CPUPercent = 0
	}
	if out.CPUPercent > 100 {
		out.CPUPercent = 100
	}
	s.prev, s.prevAt, s.last = cur, now, out
	return out
}

// ---------- container: cgroup v2 ----------

type cgroupSource struct{ root, proc string }

func (cgroupSource) scope() string { return ScopeContainer }

func (c cgroupSource) read() (reading, error) {
	var r reading
	stat, err := os.ReadFile(filepath.Join(c.root, "cpu.stat"))
	if err != nil {
		return r, err
	}
	r.busy = float64(field(string(stat), "usage_usec")) / 1e6
	r.cpus = float64(runtime.NumCPU())
	if raw, err := os.ReadFile(filepath.Join(c.root, "cpu.max")); err == nil { // "max 100000" or "150000 100000"
		if f := strings.Fields(string(raw)); len(f) == 2 && f[0] != "max" {
			quota, _ := strconv.ParseFloat(f[0], 64)
			period, _ := strconv.ParseFloat(f[1], 64)
			if quota > 0 && period > 0 && quota/period < r.cpus {
				r.cpus = quota / period
			}
		}
	}
	cur, err := os.ReadFile(filepath.Join(c.root, "memory.current"))
	if err != nil {
		return r, err
	}
	r.memUsed, _ = strconv.ParseUint(strings.TrimSpace(string(cur)), 10, 64)
	if ms, err := os.ReadFile(filepath.Join(c.root, "memory.stat")); err == nil {
		// Cache that is not in active use is given back on demand: what
		// `kubectl top` and `docker stats` leave out as well.
		if cache := field(string(ms), "inactive_file"); cache < r.memUsed {
			r.memUsed -= cache
		}
	}
	if raw, err := os.ReadFile(filepath.Join(c.root, "memory.max")); err == nil {
		r.memTotal, _ = strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64) // "max" stays 0
	}
	if r.memTotal == 0 {
		if mi, err := os.ReadFile(filepath.Join(c.proc, "meminfo")); err == nil {
			r.memTotal = field(string(mi), "MemTotal:") * 1024
		}
	}
	return r, nil
}

// ---------- machine: /proc ----------

type hostSource struct{ proc string }

func (hostSource) scope() string { return ScopeHost }

func (h hostSource) read() (reading, error) {
	r := reading{cpus: float64(runtime.NumCPU())}
	raw, err := os.ReadFile(filepath.Join(h.proc, "stat"))
	if err != nil {
		return r, err
	}
	// cpu  user nice system idle iowait irq softirq steal ...
	line, _, _ := strings.Cut(string(raw), "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return r, os.ErrInvalid
	}
	for i, v := range f[1:] {
		if i >= 8 { // guest time is already part of user
			break
		}
		n, _ := strconv.ParseFloat(v, 64)
		r.total += n
		if i != 3 && i != 4 { // not idle, not iowait
			r.busy += n
		}
	}
	mi, err := os.ReadFile(filepath.Join(h.proc, "meminfo"))
	if err != nil {
		return r, err
	}
	r.memTotal = field(string(mi), "MemTotal:") * 1024
	if avail := field(string(mi), "MemAvailable:") * 1024; avail <= r.memTotal {
		r.memUsed = r.memTotal - avail
	}
	return r, nil
}

// field returns the number after a key at the start of a line ("key 123",
// "Key:   123 kB"), 0 when the key is missing.
func field(text, key string) uint64 {
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == key {
			n, _ := strconv.ParseUint(f[1], 10, 64)
			return n
		}
	}
	return 0
}

// ---------- process ----------

type processSource struct{}

func (processSource) scope() string { return ScopeProcess }

func (processSource) read() (reading, error) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return reading{busy: processCPUSeconds(), cpus: float64(runtime.NumCPU()), memUsed: m.Sys - m.HeapReleased}, nil
}
