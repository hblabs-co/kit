package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/docstore"
	"github.com/hblabs-co/kit/core/docstore/filestore"
	"github.com/hblabs-co/kit/core/docstore/memstore"
	"github.com/hblabs-co/kit/core/docstore/storetest"
)

var ctx = context.Background()

var cols = []string{storetest.ColOrgs, storetest.ColJobs, storetest.ColRunEvents, storetest.ColSessions, storetest.ColWorkers}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const nEvents = 1200 // more than two pages of the fallback path

// fill writes a small but varied data set and returns how many documents.
func fill(t *testing.T, s docstore.Store) int {
	t.Helper()
	at := docstore.At(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC))
	must(t, s.Put(ctx, storetest.ColOrgs, "w", storetest.Org{ID: "w", CreatedAt: at}))
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("j%d", i)
		must(t, s.Put(ctx, storetest.ColJobs, id, storetest.Job{ID: id, OrgID: "w", State: storetest.JobQueued, Attempts: i, CreatedAt: at}))
	}
	for i := 0; i < nEvents; i++ {
		id := fmt.Sprintf("r1:%06d", i)
		must(t, s.Put(ctx, storetest.ColRunEvents, id, storetest.RunEvent{
			ID: id, RunID: "r1", JobID: "j0", Seq: i, At: at, Type: "assistant",
			Payload: json.RawMessage(`{"text":"hello <world>","n":[1,2.5,null]}`),
		}))
	}
	must(t, s.Put(ctx, storetest.ColSessions, "s-forever", storetest.Session{ID: "s-forever"}))
	must(t, s.Put(ctx, storetest.ColSessions, "s-hour", storetest.Session{ID: "s-hour"}, docstore.PutOptions{TTL: time.Hour}))
	must(t, s.Put(ctx, storetest.ColSessions, "s-gone", storetest.Session{ID: "s-gone"}, docstore.PutOptions{TTL: time.Millisecond}))
	time.Sleep(5 * time.Millisecond)
	return 1 + 5 + nEvents + 2
}

// verify checks dst against what fill wrote. ttlKept says whether s-hour
// must still carry its lifetime.
func verify(t *testing.T, dst docstore.Store, expiry func(col, id string) time.Time, ttlKept bool) {
	t.Helper()
	var job storetest.Job
	must(t, dst.Get(ctx, storetest.ColJobs, "j3", &job))
	if job.OrgID != "w" || job.State != storetest.JobQueued || job.Attempts != 3 || job.CreatedAt.String() != "2026-12-08T09:00:00.000Z" {
		t.Fatalf("job: %+v", job)
	}
	n, err := dst.Count(ctx, storetest.ColRunEvents, docstore.Query{Where: []docstore.Cond{docstore.Where("runId", "r1")}})
	must(t, err)
	if n != nEvents {
		t.Fatalf("%d run events, want %d", n, nEvents)
	}
	var ev storetest.RunEvent
	must(t, dst.Get(ctx, storetest.ColRunEvents, fmt.Sprintf("r1:%06d", nEvents-1), &ev))
	var want, got any
	must(t, json.Unmarshal([]byte(`{"text":"hello <world>","n":[1,2.5,null]}`), &want))
	must(t, json.Unmarshal(ev.Payload, &got))
	if ev.Seq != nEvents-1 || !reflect.DeepEqual(want, got) {
		t.Fatalf("event: seq %d payload %s", ev.Seq, ev.Payload)
	}
	var sess storetest.Session
	must(t, dst.Get(ctx, storetest.ColSessions, "s-forever", &sess))
	must(t, dst.Get(ctx, storetest.ColSessions, "s-hour", &sess))
	if err := dst.Get(ctx, storetest.ColSessions, "s-gone", &sess); !errors.Is(err, docstore.ErrNotFound) {
		t.Fatalf("expired session was copied: %v", err)
	}
	if !expiry(storetest.ColSessions, "s-forever").IsZero() {
		t.Fatal("a document without TTL got one")
	}
	left := time.Until(expiry(storetest.ColSessions, "s-hour"))
	if ttlKept && (left < 59*time.Minute || left > time.Hour) {
		t.Fatalf("remaining TTL after copy: %v", left)
	}
	if !ttlKept && !expiry(storetest.ColSessions, "s-hour").IsZero() {
		t.Fatal("TTL reported as lost, but the copy has one")
	}
}

func exportExpiry(t *testing.T, e Exporter) func(col, id string) time.Time {
	return func(col, id string) time.Time {
		t.Helper()
		var out time.Time
		must(t, e.Export(ctx, col, func(got string, _ json.RawMessage, exp time.Time) error {
			if got == id {
				out = exp
			}
			return nil
		}))
		return out
	}
}

func find(rep Report, col string) CollectionReport {
	for _, c := range rep.Collections {
		if c.Collection == col {
			return c
		}
	}
	return CollectionReport{}
}

func TestMemoryToFile(t *testing.T) {
	src := memstore.New()
	total := fill(t, src)
	dir := t.TempDir()
	dst, err := filestore.Open(dir)
	must(t, err)

	rep, err := Copy(ctx, src, dst, cols)
	must(t, err)
	if rep.Copied != total || rep.TTLLost || len(rep.Collections) != len(cols) {
		t.Fatalf("report: %+v", rep)
	}
	if s := find(rep, storetest.ColSessions); s.Copied != 2 || s.WithTTL != 1 || s.TTLLost {
		t.Fatalf("sessions report: %+v", s)
	}
	verify(t, dst, exportExpiry(t, dst), true)

	// Copying again changes nothing, and the data is on disk.
	rep, err = Copy(ctx, src, dst, cols)
	must(t, err)
	if rep.Copied != total {
		t.Fatalf("second copy: %+v", rep)
	}
	must(t, dst.Close(ctx))
	dst, err = filestore.Open(dir)
	must(t, err)
	defer dst.Close(ctx)
	verify(t, dst, exportExpiry(t, dst), true)

	// And back: a file store exports with ids and lifetimes.
	back := memstore.New()
	rep, err = Copy(ctx, dst, back, []string{storetest.ColSessions, storetest.ColJobs})
	must(t, err)
	if rep.Copied != 7 || rep.TTLLost || len(rep.Collections) != 2 {
		t.Fatalf("copy back: %+v", rep)
	}
	if exp := back.Dump(storetest.ColSessions)["s-hour"].Expire; time.Until(exp) < 59*time.Minute {
		t.Fatalf("TTL after the way back: %v", time.Until(exp))
	}
}

// plain hides everything but the Store interface.
type plain struct{ docstore.Store }

func TestSourceWithoutExport(t *testing.T) {
	src := memstore.New()
	total := fill(t, src)
	dst := memstore.New()
	rep, err := Copy(ctx, plain{src}, dst, cols)
	must(t, err)
	if rep.Copied != total || !rep.TTLLost {
		t.Fatalf("report: %+v", rep)
	}
	if s := find(rep, storetest.ColSessions); !s.TTLLost || s.WithTTL != 0 {
		t.Fatalf("sessions report: %+v", s)
	}
	if o := find(rep, storetest.ColWorkers); o.TTLLost || o.Copied != 0 {
		t.Fatalf("an empty collection lost nothing: %+v", o)
	}
	verify(t, dst, func(col, id string) time.Time { return dst.Dump(col)[id].Expire }, false)

	// Without an id in the document this path cannot work, and says so.
	must(t, src.Put(ctx, "noid", "k", map[string]any{"n": 1}))
	if _, err := Copy(ctx, plain{src}, dst, []string{"noid"}); err == nil {
		t.Fatal("copied a document without knowing its id")
	}
	// With Dump the same collection is fine.
	rep, err = Copy(ctx, src, dst, []string{"noid"})
	must(t, err)
	if rep.Copied != 1 {
		t.Fatalf("report: %+v", rep)
	}
}

func TestStopsOnError(t *testing.T) {
	src := memstore.New()
	fill(t, src)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	rep, err := Copy(cctx, src, memstore.New(), cols)
	if !errors.Is(err, context.Canceled) || rep.Copied != 0 {
		t.Fatalf("report %+v, err %v", rep, err)
	}
}
