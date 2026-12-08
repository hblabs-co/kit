package filestore

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/docstore"
	"github.com/hblabs-co/kit/core/docstore/storetest"
)

// The benchmarks model the collection that gets big: run_events, 50 runs of
// 1000 events of about 2 KB each (roughly 100 MB of log).
const (
	benchRuns   = 50
	benchPerRun = 1000
)

var benchPayload = json.RawMessage(`{"type":"assistant","text":"` + strings.Repeat("lorem ipsum ", 160) + `"}`)

func benchEvent(run, seq int) storetest.RunEvent {
	return storetest.RunEvent{
		ID:      fmt.Sprintf("run%03d:%06d", run, seq),
		RunID:   fmt.Sprintf("run%03d", run),
		JobID:   fmt.Sprintf("job%03d", run),
		Seq:     seq,
		At:      docstore.Now(),
		Type:    "assistant",
		Summary: "one line for lists",
		Payload: benchPayload,
	}
}

func benchStore(b *testing.B) *Store {
	b.Helper()
	s, err := OpenWith(b.TempDir(), Options{FlushDelay: time.Hour})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close(ctx) })
	for r := 0; r < benchRuns; r++ {
		for i := 0; i < benchPerRun; i++ {
			e := benchEvent(r, i)
			if err := s.Put(ctx, storetest.ColRunEvents, e.ID, e); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := s.Flush(); err != nil {
		b.Fatal(err)
	}
	return s
}

// One flush after 100 new events (what a busy 100 ms window looks like),
// fsync included.
func BenchmarkFlushAppend100(b *testing.B) {
	s := benchStore(b)
	before := s.Stats()
	seq := benchPerRun
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		for k := 0; k < 100; k++ {
			e := benchEvent(0, seq)
			seq++
			if err := s.Put(ctx, storetest.ColRunEvents, e.ID, e); err != nil {
				b.Fatal(err)
			}
		}
		b.StartTimer()
		if err := s.Flush(); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	after := s.Stats()
	b.ReportMetric(float64(after.BytesWritten-before.BytesWritten)/float64(b.N)/1e6, "MB-written/op")
	b.ReportMetric(float64(after.Compactions-before.Compactions), "compactions")
}

// The same flush if the collection were one JSON file rewritten as a whole
// (what the append-only log avoids). This is also the cost of a compaction.
func BenchmarkFlushFullRewrite(b *testing.B) {
	s := benchStore(b)
	before := s.Stats()
	seq := benchPerRun
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		for k := 0; k < 100; k++ {
			e := benchEvent(0, seq)
			seq++
			if err := s.Put(ctx, storetest.ColRunEvents, e.ID, e); err != nil {
				b.Fatal(err)
			}
		}
		s.mu.Lock()
		s.cols[storetest.ColRunEvents].compact = true
		s.mu.Unlock()
		b.StartTimer()
		if err := s.Flush(); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	after := s.Stats()
	b.ReportMetric(float64(after.BytesWritten-before.BytesWritten)/float64(b.N)/1e6, "MB-written/op")
}

func BenchmarkPut(b *testing.B) {
	s := benchStore(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e := benchEvent(1, benchPerRun+i)
		if err := s.Put(ctx, storetest.ColRunEvents, e.ID, e); err != nil {
			b.Fatal(err)
		}
	}
}

// The hub's query: the events of one run after a sequence number.
func BenchmarkListRunEvents(b *testing.B) {
	s := benchStore(b)
	q := docstore.Query{
		Where: []docstore.Cond{docstore.Where("runId", "run025"), {Field: "seq", Op: docstore.Gt, Value: 900}},
		Sort:  "seq",
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var out []storetest.RunEvent
		if err := s.List(ctx, storetest.ColRunEvents, q, &out); err != nil || len(out) != 99 {
			b.Fatalf("%v, %d events", err, len(out))
		}
	}
}

// Start-up: replaying the log of 50 000 events.
func BenchmarkOpen(b *testing.B) {
	s := benchStore(b)
	dir := s.dir
	if err := s.Close(ctx); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r, err := Open(dir)
		if err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		if n, _ := r.Count(ctx, storetest.ColRunEvents, docstore.Query{}); n != benchRuns*benchPerRun {
			b.Fatalf("%d events", n)
		}
		r.Close(ctx)
		b.StartTimer()
	}
}
