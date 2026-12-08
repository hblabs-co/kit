package mongostore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/docstore"
	"github.com/hblabs-co/kit/core/docstore/filestore"
	"github.com/hblabs-co/kit/core/docstore/migrate"
	"github.com/hblabs-co/kit/core/docstore/storetest"
)

var ctx = context.Background()

var migrateCols = []string{storetest.ColOrgs, storetest.ColJobs, storetest.ColRunEvents, storetest.ColSessions, storetest.ColWorkers}

const nEvents = 1200 // more than two pages of migrate's fallback path

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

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

func exportExpiry(t *testing.T, e migrate.Exporter) func(col, id string) time.Time {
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

func find(rep migrate.Report, col string) migrate.CollectionReport {
	for _, c := range rep.Collections {
		if c.Collection == col {
			return c
		}
	}
	return migrate.CollectionReport{}
}

// Moving a service from the file store to MongoDB and back: what
// migrate.Copy and Export exist for.
func TestFileToMongo(t *testing.T) {
	url := testURL(t)
	src, err := filestore.Open(t.TempDir())
	must(t, err)
	defer src.Close(ctx)
	total := fill(t, src)

	var r [6]byte
	_, _ = rand.Read(r[:])
	dst, err := Open(ctx, Options{URL: url, Database: "kit_test_" + hex.EncodeToString(r[:]), Collections: migrateCols})
	must(t, err)
	defer dst.Close(ctx)
	defer func() { must(t, dst.Database().Drop(ctx)) }()

	rep, err := migrate.Copy(ctx, src, dst, migrateCols)
	must(t, err)
	if rep.Copied != total || rep.TTLLost {
		t.Fatalf("report: %+v", rep)
	}
	if s := find(rep, storetest.ColSessions); s.Copied != 2 || s.WithTTL != 1 {
		t.Fatalf("sessions report: %+v", s)
	}
	verify(t, dst, exportExpiry(t, dst), true)

	// Queries behave the same on both sides after the move.
	q := docstore.Query{Where: []docstore.Cond{docstore.Where("runId", "r1"), {Field: "seq", Op: docstore.Gte, Value: nEvents - 3}}, Sort: "seq", Desc: true}
	var a, b []storetest.RunEvent
	must(t, src.List(ctx, storetest.ColRunEvents, q, &a))
	must(t, dst.List(ctx, storetest.ColRunEvents, q, &b))
	if len(a) != 3 || len(b) != 3 || a[0].ID != b[0].ID || a[2].ID != b[2].ID {
		t.Fatalf("file %d events, mongo %d events", len(a), len(b))
	}

	// And back out of Mongo into a fresh file store.
	back, err := filestore.Open(t.TempDir())
	must(t, err)
	defer back.Close(ctx)
	rep, err = migrate.Copy(ctx, dst, back, migrateCols)
	must(t, err)
	if rep.Copied != total || rep.TTLLost {
		t.Fatalf("copy back: %+v", rep)
	}
	verify(t, back, exportExpiry(t, back), true)
}
