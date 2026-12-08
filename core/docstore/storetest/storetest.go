// Package storetest is the conformance suite of docstore.Store. Every driver
// runs it from its own test:
//
//	func TestConformance(t *testing.T) {
//		Run(t, func(t *testing.T) docstore.Store { return memstore.New() })
//	}
//
// The factory must return an empty store on every call; the suite closes it.
package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/docstore"
)

// Sweeper is optional. Drivers that remove expired documents in a background
// pass expose it so the suite does not have to wait for the next pass.
type Sweeper interface{ Sweep() }

// TTL is the lifetime the expiry tests give their documents.
const TTL = 400 * time.Millisecond

const (
	colA = "conf_things"
	colB = "conf_other"
)

type inner struct {
	K string `json:"k"`
	V int    `json:"v"`
}

// thing covers the value kinds the hub stores: strings, typed strings,
// numbers, bools, fixed-width times, optional fields, nested data, raw JSON.
type thing struct {
	ID      string          `json:"id"`
	Org     string          `json:"orgId"`
	State   JobState        `json:"state,omitempty"`
	N       int             `json:"n"`
	Opt     int             `json:"opt,omitempty"`
	Ratio   float64         `json:"ratio,omitempty"`
	Flag    bool            `json:"flag,omitempty"`
	Name    string          `json:"name,omitempty"`
	At      docstore.Time   `json:"at"`
	Tags    []string        `json:"tags,omitempty"`
	Inner   *inner          `json:"inner,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Run executes the whole suite. newStore is called once per subtest.
func Run(t *testing.T, newStore func(t *testing.T) docstore.Store) {
	t.Helper()
	tests := []struct {
		name string
		fn   func(t *testing.T, s docstore.Store)
	}{
		{"GetPut", testGetPut},
		{"RoundTrip", testRoundTrip},
		{"Insert", testInsert},
		{"Update", testUpdate},
		{"UpdateMutateError", testUpdateMutateError},
		{"UpdateRetriesOnConflict", testUpdateRetries},
		{"UpdateSeesReplacement", testUpdateReplaced},
		{"UpdateConcurrent", testUpdateConcurrent},
		{"InsertConcurrent", testInsertConcurrent},
		{"Delete", testDelete},
		{"ListOps", testListOps},
		{"ListMixedTypes", testListMixedTypes},
		{"ListTimes", testListTimes},
		{"Sort", testSort},
		{"SkipLimit", testSkipLimit},
		{"Count", testCount},
		{"DeleteWhere", testDeleteWhere},
		{"TTL", testTTL},
		{"TTLKeptByUpdate", testTTLUpdate},
		{"TTLClearedByPut", testTTLCleared},
		{"Ping", testPing},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			defer func() {
				if err := s.Close(context.Background()); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()
			tc.fn(t, s)
		})
	}
}

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("want %v, got %v", want, err)
	}
}

func ids(list []thing) string {
	out := make([]string, len(list))
	for i, x := range list {
		out[i] = x.ID
	}
	return strings.Join(out, ",")
}

func listIDs(t *testing.T, s docstore.Store, col string, q docstore.Query) string {
	t.Helper()
	var got []thing
	must(t, s.List(ctx, col, q, &got))
	return ids(got)
}

// eventually polls cond for a few seconds, sweeping when the driver can.
func eventually(t *testing.T, s docstore.Store, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if sw, ok := s.(Sweeper); ok {
			sw.Sweep()
		}
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func testGetPut(t *testing.T, s docstore.Store) {
	var got thing
	wantErr(t, s.Get(ctx, colA, "a", &got), docstore.ErrNotFound)

	must(t, s.Put(ctx, colA, "a", thing{ID: "a", Org: "w", N: 1, Name: "first", Flag: true}))
	must(t, s.Get(ctx, colA, "a", &got))
	if got.N != 1 || got.Name != "first" || !got.Flag {
		t.Fatalf("got %+v", got)
	}

	// Put replaces the whole document, and Get must not keep fields of the
	// value that was in out before.
	must(t, s.Put(ctx, colA, "a", thing{ID: "a", Org: "w", N: 2}))
	must(t, s.Get(ctx, colA, "a", &got))
	if got.N != 2 || got.Name != "" || got.Flag {
		t.Fatalf("stale fields after replace: %+v", got)
	}

	// Collections are separate namespaces.
	wantErr(t, s.Get(ctx, colB, "a", &got), docstore.ErrNotFound)
	must(t, s.Put(ctx, colB, "a", thing{ID: "a", N: 99}))
	must(t, s.Get(ctx, colA, "a", &got))
	if got.N != 2 {
		t.Fatalf("collections leak into each other: %+v", got)
	}

	// A map is a valid document too.
	must(t, s.Put(ctx, colA, "m", map[string]any{"id": "m", "orgId": "w", "n": 7}))
	must(t, s.Get(ctx, colA, "m", &got))
	if got.ID != "m" || got.N != 7 || got.Org != "w" {
		t.Fatalf("map document: %+v", got)
	}

	// An unknown collection is empty, not an error.
	var list []thing
	must(t, s.List(ctx, "conf_never_written", docstore.Query{}, &list))
	if len(list) != 0 {
		t.Fatalf("unknown collection: %+v", list)
	}
	n, err := s.Count(ctx, "conf_never_written", docstore.Query{})
	must(t, err)
	if n != 0 {
		t.Fatalf("unknown collection count %d", n)
	}
}

func testRoundTrip(t *testing.T, s docstore.Store) {
	at := docstore.At(time.Date(2026, 12, 8, 10, 11, 12, 345e6, time.UTC))
	in := thing{
		ID:    "org:chat/1 #x.y$z",
		Org:   "wéischer ✓ \"quoted\" \\ back\nline",
		State: JobRunning,
		N:     -42,
		Opt:   1 << 53,
		Ratio: 0.125,
		Flag:  true,
		Name:  "name",
		At:    at,
		Tags:  []string{"a", "", "c"},
		Inner: &inner{K: "k", V: 3},
		Payload: json.RawMessage(
			`{"z":1,"a":[1,2.5,"x",null,true,{"deep":{"$weird":"v","with.dot":-1}}],"empty":{},"s":""}`),
	}
	must(t, s.Put(ctx, colA, in.ID, in))
	var out thing
	must(t, s.Get(ctx, colA, in.ID, &out))

	var wantPayload, gotPayload any
	must(t, json.Unmarshal(in.Payload, &wantPayload))
	must(t, json.Unmarshal(out.Payload, &gotPayload))
	if !reflect.DeepEqual(wantPayload, gotPayload) {
		t.Fatalf("payload changed:\n in  %s\n out %s", in.Payload, out.Payload)
	}
	in.Payload, out.Payload = nil, nil
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip:\n in  %+v\n out %+v", in, out)
	}

	// The same document comes back through List.
	var list []thing
	must(t, s.List(ctx, colA, docstore.Query{}, &list))
	if len(list) != 1 || list[0].ID != in.ID || !list[0].At.Equal(at.Time) || list[0].Opt != 1<<53 {
		t.Fatalf("list: %+v", list)
	}
}

func testInsert(t *testing.T, s docstore.Store) {
	must(t, s.Insert(ctx, colA, "a", thing{ID: "a", N: 1}))
	wantErr(t, s.Insert(ctx, colA, "a", thing{ID: "a", N: 2}), docstore.ErrExists)
	var got thing
	must(t, s.Get(ctx, colA, "a", &got))
	if got.N != 1 {
		t.Fatalf("failed Insert changed the document: %+v", got)
	}
	// Insert after Delete works again.
	must(t, s.Delete(ctx, colA, "a"))
	must(t, s.Insert(ctx, colA, "a", thing{ID: "a", N: 3}))
	must(t, s.Get(ctx, colA, "a", &got))
	if got.N != 3 {
		t.Fatalf("got %+v", got)
	}
}

func testUpdate(t *testing.T, s docstore.Store) {
	var doc thing
	wantErr(t, s.Update(ctx, colA, "nope", &doc, func() error {
		t.Error("mutate called for a missing document")
		return nil
	}), docstore.ErrNotFound)

	must(t, s.Put(ctx, colA, "a", thing{ID: "a", Org: "w", N: 1, Name: "x", State: JobQueued}))
	doc = thing{Name: "stale", Flag: true} // must be overwritten by the read
	must(t, s.Update(ctx, colA, "a", &doc, func() error {
		if doc.N != 1 || doc.Name != "x" || doc.Flag {
			t.Errorf("mutate saw %+v", doc)
		}
		doc.N++
		doc.Name = ""
		doc.State = JobAssigned
		return nil
	}))
	if doc.N != 2 {
		t.Fatalf("doc after Update: %+v", doc)
	}
	var got thing
	must(t, s.Get(ctx, colA, "a", &got))
	if got.N != 2 || got.Name != "" || got.State != JobAssigned || got.Org != "w" {
		t.Fatalf("stored after Update: %+v", got)
	}
}

func testUpdateMutateError(t *testing.T, s docstore.Store) {
	boom := errors.New("boom")
	must(t, s.Put(ctx, colA, "a", thing{ID: "a", N: 1}))
	var doc thing
	err := s.Update(ctx, colA, "a", &doc, func() error {
		doc.N = 100
		return boom
	})
	wantErr(t, err, boom)
	var got thing
	must(t, s.Get(ctx, colA, "a", &got))
	if got.N != 1 {
		t.Fatalf("mutate error must leave the document untouched: %+v", got)
	}
}

// A write that lands between the read and the write-back of Update forces a
// second round: mutate runs again on the fresh document. mutate may use the
// store itself (no lock is held while it runs).
func testUpdateRetries(t *testing.T, s docstore.Store) {
	must(t, s.Put(ctx, colA, "a", thing{ID: "a", N: 1}))
	calls := 0
	var doc thing
	must(t, s.Update(ctx, colA, "a", &doc, func() error {
		calls++
		if calls == 1 {
			if err := s.Put(ctx, colA, "a", thing{ID: "a", N: 10, Name: "raced"}); err != nil {
				return err
			}
		}
		doc.N++
		return nil
	}))
	if calls != 2 {
		t.Fatalf("mutate ran %d times, want 2", calls)
	}
	var got thing
	must(t, s.Get(ctx, colA, "a", &got))
	if got.N != 11 || got.Name != "raced" {
		t.Fatalf("lost update: %+v", got)
	}
}

// Delete + Insert under the same id is a different document: an Update that
// read the old one must not write its result over the new one.
func testUpdateReplaced(t *testing.T, s docstore.Store) {
	must(t, s.Insert(ctx, colA, "a", thing{ID: "a", N: 1}))
	calls := 0
	var doc thing
	must(t, s.Update(ctx, colA, "a", &doc, func() error {
		calls++
		if calls == 1 {
			if err := s.Delete(ctx, colA, "a"); err != nil {
				return err
			}
			if err := s.Insert(ctx, colA, "a", thing{ID: "a", N: 50, Name: "new"}); err != nil {
				return err
			}
		}
		doc.N++
		return nil
	}))
	var got thing
	must(t, s.Get(ctx, colA, "a", &got))
	if calls != 2 || got.N != 51 || got.Name != "new" {
		t.Fatalf("mutate ran %d times, stored %+v; want 2 runs and n=51 name=new", calls, got)
	}

	// If the document is gone when Update writes back, it is ErrNotFound.
	err := s.Update(ctx, colA, "a", &doc, func() error { return s.Delete(ctx, colA, "a") })
	wantErr(t, err, docstore.ErrNotFound)
	wantErr(t, s.Get(ctx, colA, "a", &got), docstore.ErrNotFound)
}

func testUpdateConcurrent(t *testing.T, s docstore.Store) {
	const workers, rounds = 8, 25
	must(t, s.Put(ctx, colA, "ctr", thing{ID: "ctr"}))
	var wg sync.WaitGroup
	var failed atomic.Int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				for {
					var doc thing
					err := s.Update(ctx, colA, "ctr", &doc, func() error { doc.N++; return nil })
					if errors.Is(err, docstore.ErrConflict) {
						continue // allowed by the contract; the caller retries
					}
					if err != nil {
						failed.Add(1)
						t.Errorf("Update: %v", err)
					}
					break
				}
			}
		}()
	}
	wg.Wait()
	var got thing
	must(t, s.Get(ctx, colA, "ctr", &got))
	if want := workers*rounds - int(failed.Load()); got.N != want {
		t.Fatalf("counter = %d, want %d (lost updates)", got.N, want)
	}
}

func testInsertConcurrent(t *testing.T, s docstore.Store) {
	const workers = 16
	var wg sync.WaitGroup
	var won atomic.Int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.Insert(ctx, colA, "once", thing{ID: "once", N: w})
			switch {
			case err == nil:
				won.Add(1)
			case !errors.Is(err, docstore.ErrExists):
				t.Errorf("Insert: %v", err)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d inserts won, want exactly 1", won.Load())
	}
}

func testDelete(t *testing.T, s docstore.Store) {
	wantErr(t, s.Delete(ctx, colA, "a"), docstore.ErrNotFound)
	must(t, s.Put(ctx, colA, "a", thing{ID: "a"}))
	must(t, s.Put(ctx, colA, "b", thing{ID: "b"}))
	must(t, s.Delete(ctx, colA, "a"))
	var got thing
	wantErr(t, s.Get(ctx, colA, "a", &got), docstore.ErrNotFound)
	wantErr(t, s.Delete(ctx, colA, "a"), docstore.ErrNotFound)
	must(t, s.Get(ctx, colA, "b", &got))
}

func t0() time.Time { return time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC) }

// seed is the data set of the query tests.
//
//	id  orgId  state      n   opt  flag   name   at
//	a   w      queued     1   -    -      alpha  t0
//	b   w      running    2   5    true   -      t0+1s
//	c   x      queued     3   -    -      gamma  t0+2s
//	d   x      -          0   -2   -      delta  t0+3s
//	e   w      succeeded  2   -    true   -      (zero)
func seed(t *testing.T, s docstore.Store) {
	t.Helper()
	docs := []thing{
		{ID: "a", Org: "w", State: JobQueued, N: 1, Name: "alpha", At: docstore.At(t0())},
		{ID: "b", Org: "w", State: JobRunning, N: 2, Opt: 5, Flag: true, At: docstore.At(t0().Add(time.Second))},
		{ID: "c", Org: "x", State: JobQueued, N: 3, Name: "gamma", At: docstore.At(t0().Add(2 * time.Second))},
		{ID: "d", Org: "x", N: 0, Opt: -2, Name: "delta", At: docstore.At(t0().Add(3 * time.Second))},
		{ID: "e", Org: "w", State: JobSucceeded, N: 2, Flag: true},
	}
	// Written in a scrambled order: results must not depend on insertion order.
	for _, i := range []int{3, 0, 4, 2, 1} {
		must(t, s.Insert(ctx, colA, docs[i].ID, docs[i]))
	}
	must(t, s.Insert(ctx, colB, "zz", thing{ID: "zz", Org: "w", N: 1}))
}

func testListOps(t *testing.T, s docstore.Store) {
	seed(t, s)
	c := func(f string, op docstore.Op, v any) docstore.Cond { return docstore.Cond{Field: f, Op: op, Value: v} }
	cases := []struct {
		name  string
		where []docstore.Cond
		want  string
	}{
		{"all", nil, "a,b,c,d,e"},
		{"eq string", []docstore.Cond{docstore.Where("orgId", "w")}, "a,b,e"},
		{"eq typed string", []docstore.Cond{docstore.Where("state", JobQueued)}, "a,c"},
		{"eq number", []docstore.Cond{docstore.Where("n", 2)}, "b,e"},
		{"eq int64", []docstore.Cond{docstore.Where("n", int64(2))}, "b,e"},
		{"eq float", []docstore.Cond{docstore.Where("n", 2.0)}, "b,e"},
		{"eq bool true", []docstore.Cond{docstore.Where("flag", true)}, "b,e"},
		{"empty op means eq", []docstore.Cond{{Field: "orgId", Value: "x"}}, "c,d"},
		{"eq no match", []docstore.Cond{docstore.Where("orgId", "nobody")}, ""},
		{"and", []docstore.Cond{docstore.Where("orgId", "w"), docstore.Where("n", 2)}, "b,e"},
		{"and three", []docstore.Cond{docstore.Where("orgId", "w"), docstore.Where("n", 2), docstore.Where("state", JobRunning)}, "b"},

		// A missing field equals the zero value of the other side.
		{"missing eq empty string", []docstore.Cond{docstore.Where("state", "")}, "d"},
		{"missing eq zero", []docstore.Cond{docstore.Where("opt", 0)}, "a,c,e"},
		{"missing eq false", []docstore.Cond{docstore.Where("flag", false)}, "a,c,d"},
		{"stored zero eq zero", []docstore.Cond{docstore.Where("n", 0)}, "d"},
		{"unknown field eq empty", []docstore.Cond{docstore.Where("nope", "")}, "a,b,c,d,e"},
		{"unknown field eq value", []docstore.Cond{docstore.Where("nope", "v")}, ""},
		{"missing ne empty string", []docstore.Cond{c("name", docstore.Ne, "")}, "a,c,d"},
		{"missing ne zero", []docstore.Cond{c("opt", docstore.Ne, 0)}, "b,d"},
		{"missing ne false", []docstore.Cond{c("flag", docstore.Ne, false)}, "b,e"},

		{"ne string", []docstore.Cond{c("orgId", docstore.Ne, "w")}, "c,d"},
		{"ne typed string incl missing", []docstore.Cond{c("state", docstore.Ne, JobQueued)}, "b,d,e"},
		{"ne number", []docstore.Cond{c("n", docstore.Ne, 2)}, "a,c,d"},
		{"ne true incl missing", []docstore.Cond{c("flag", docstore.Ne, true)}, "a,c,d"},

		{"in strings", []docstore.Cond{c("state", docstore.In, []string{"queued", "running"})}, "a,b,c"},
		{"in typed strings", []docstore.Cond{c("state", docstore.In, []JobState{JobRunning, JobSucceeded})}, "b,e"},
		{"in any", []docstore.Cond{c("n", docstore.In, []any{1, 3.0, "x"})}, "a,c"},
		{"in ints", []docstore.Cond{c("n", docstore.In, []int{0, 2})}, "b,d,e"},
		{"in with empty string hits missing", []docstore.Cond{c("state", docstore.In, []string{"", "running"})}, "b,d"},
		{"in with zero hits missing", []docstore.Cond{c("opt", docstore.In, []any{0, 5})}, "a,b,c,e"},
		{"in empty list", []docstore.Cond{c("state", docstore.In, []string{})}, ""},
		{"in not a slice", []docstore.Cond{c("state", docstore.In, "queued")}, ""},

		{"lt number", []docstore.Cond{c("n", docstore.Lt, 2)}, "a,d"},
		{"lte number", []docstore.Cond{c("n", docstore.Lte, 2)}, "a,b,d,e"},
		{"gt number", []docstore.Cond{c("n", docstore.Gt, 2)}, "c"},
		{"gte number", []docstore.Cond{c("n", docstore.Gte, 2)}, "b,c,e"},
		{"range", []docstore.Cond{c("n", docstore.Gte, 1), c("n", docstore.Lt, 3)}, "a,b,e"},
		{"lt float", []docstore.Cond{c("n", docstore.Lt, 1.5)}, "a,d"},

		// Range conditions see a missing field as the zero value too.
		{"missing lt positive", []docstore.Cond{c("opt", docstore.Lt, 1)}, "a,c,d,e"},
		{"missing lt zero", []docstore.Cond{c("opt", docstore.Lt, 0)}, "d"},
		{"missing lte zero", []docstore.Cond{c("opt", docstore.Lte, 0)}, "a,c,d,e"},
		{"missing gt negative", []docstore.Cond{c("opt", docstore.Gt, -1)}, "a,b,c,e"},
		{"missing gt zero", []docstore.Cond{c("opt", docstore.Gt, 0)}, "b"},
		{"missing gte zero", []docstore.Cond{c("opt", docstore.Gte, 0)}, "a,b,c,e"},
		{"missing gte empty string", []docstore.Cond{c("name", docstore.Gte, "")}, "a,b,c,d,e"},
		{"missing gt empty string", []docstore.Cond{c("name", docstore.Gt, "")}, "a,c,d"},
		{"missing lte empty string", []docstore.Cond{c("name", docstore.Lte, "")}, "b,e"},
		{"missing lt string", []docstore.Cond{c("name", docstore.Lt, "b")}, "a,b,e"},

		{"lt string", []docstore.Cond{c("name", docstore.Lt, "delta")}, "a,b,e"},
		{"gte string", []docstore.Cond{c("name", docstore.Gte, "delta")}, "c,d"},
		{"gt string", []docstore.Cond{c("name", docstore.Gt, "delta")}, "c"},
		{"gte typed string", []docstore.Cond{c("state", docstore.Gte, JobRunning)}, "b,e"},
		{"bool gte true", []docstore.Cond{c("flag", docstore.Gte, true)}, "b,e"},
		{"bool lt true", []docstore.Cond{c("flag", docstore.Lt, true)}, "a,c,d"},
	}
	for _, tc := range cases {
		q := docstore.Query{Where: tc.where}
		if got := listIDs(t, s, colA, q); got != tc.want {
			t.Errorf("List %s: got [%s], want [%s]", tc.name, got, tc.want)
		}
		n, err := s.Count(ctx, colA, q)
		must(t, err)
		want := 0
		if tc.want != "" {
			want = strings.Count(tc.want, ",") + 1
		}
		if n != want {
			t.Errorf("Count %s: got %d, want %d", tc.name, n, want)
		}
	}

	// List replaces whatever was in out.
	out := []thing{{ID: "stale"}, {ID: "stale2"}}
	must(t, s.List(ctx, colA, docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "nobody")}}, &out))
	if len(out) != 0 {
		t.Fatalf("List kept stale elements: %+v", out)
	}
	// List decodes whole documents, not only the filtered fields.
	must(t, s.List(ctx, colA, docstore.Query{Where: []docstore.Cond{docstore.Where("n", 1)}}, &out))
	if len(out) != 1 || out[0].Name != "alpha" || out[0].State != JobQueued || !out[0].At.Equal(t0()) {
		t.Fatalf("List decode: %+v", out)
	}
}

// Scalars of different kinds order bool < number < string, as docstore.Match does.
func testListMixedTypes(t *testing.T, s docstore.Store) {
	type mixed struct {
		ID string `json:"id"`
		V  any    `json:"v,omitempty"`
	}
	must(t, s.Put(ctx, colA, "num", mixed{ID: "num", V: 5}))
	must(t, s.Put(ctx, colA, "neg", mixed{ID: "neg", V: -5}))
	must(t, s.Put(ctx, colA, "str", mixed{ID: "str", V: "five"}))
	must(t, s.Put(ctx, colA, "yes", mixed{ID: "yes", V: true}))
	must(t, s.Put(ctx, colA, "none", mixed{ID: "none"}))
	c := func(op docstore.Op, v any) []docstore.Cond { return []docstore.Cond{{Field: "v", Op: op, Value: v}} }
	cases := []struct {
		name  string
		where []docstore.Cond
		want  string
	}{
		{"eq number", c(docstore.Eq, 5), "num"},
		{"eq string", c(docstore.Eq, "five"), "str"},
		{"eq string that looks like the number", c(docstore.Eq, "5"), ""},
		{"ne number", c(docstore.Ne, 5), "neg,none,str,yes"},
		{"gt number", c(docstore.Gt, 0), "num,str"},
		{"gte number", c(docstore.Gte, 0), "none,num,str"},
		{"lt number", c(docstore.Lt, 0), "neg,yes"},
		{"lte number", c(docstore.Lte, 0), "neg,none,yes"},
		{"lt string", c(docstore.Lt, "zzz"), "neg,none,num,str,yes"},
		{"gt string", c(docstore.Gt, "a"), "str"},
		{"gt bool", c(docstore.Gt, false), "neg,num,str,yes"},
		{"lte bool", c(docstore.Lte, false), "none"},
		{"in mixed", c(docstore.In, []any{"five", -5, false}), "neg,none,str"},
	}
	for _, tc := range cases {
		var got []mixed
		must(t, s.List(ctx, colA, docstore.Query{Where: tc.where}, &got))
		var names []string
		for _, g := range got {
			names = append(names, g.ID)
		}
		if j := strings.Join(names, ","); j != tc.want {
			t.Errorf("%s: got [%s], want [%s]", tc.name, j, tc.want)
		}
	}
}

func testListTimes(t *testing.T, s docstore.Store) {
	seed(t, s)
	c := func(op docstore.Op, v any) []docstore.Cond { return []docstore.Cond{{Field: "at", Op: op, Value: v}} }
	t1 := docstore.At(t0().Add(time.Second))
	cases := []struct {
		name  string
		where []docstore.Cond
		want  string
	}{
		{"eq", c(docstore.Eq, t1), "b"},
		{"lt", c(docstore.Lt, t1), "a,e"}, // the zero time is "" and sorts first
		{"lte", c(docstore.Lte, t1), "a,b,e"},
		{"gt", c(docstore.Gt, t1), "c,d"},
		{"gte", c(docstore.Gte, t1), "b,c,d"},
		{"gt between", c(docstore.Gt, docstore.At(t0().Add(1500*time.Millisecond))), "c,d"},
		{"zero time", c(docstore.Eq, docstore.Time{}), "e"},
		{"set", c(docstore.Ne, docstore.Time{}), "a,b,c,d"},
		{"string form", c(docstore.Gte, "2026-12-08T09:00:02.000Z"), "c,d"},
		{"window", []docstore.Cond{{Field: "at", Op: docstore.Gte, Value: docstore.At(t0())}, {Field: "at", Op: docstore.Lt, Value: docstore.At(t0().Add(2 * time.Second))}}, "a,b"},
	}
	for _, tc := range cases {
		if got := listIDs(t, s, colA, docstore.Query{Where: tc.where}); got != tc.want {
			t.Errorf("%s: got [%s], want [%s]", tc.name, got, tc.want)
		}
	}
}

func testSort(t *testing.T, s docstore.Store) {
	seed(t, s)
	cases := []struct {
		name string
		q    docstore.Query
		want string
	}{
		{"default is by id", docstore.Query{}, "a,b,c,d,e"},
		{"desc without sort still ascends by id", docstore.Query{Desc: true}, "a,b,c,d,e"},
		{"by id field", docstore.Query{Sort: "id"}, "a,b,c,d,e"},
		{"by id field desc", docstore.Query{Sort: "id", Desc: true}, "e,d,c,b,a"},
		{"number asc, ties by id", docstore.Query{Sort: "n"}, "d,a,b,e,c"},
		{"number desc, ties still by id asc", docstore.Query{Sort: "n", Desc: true}, "c,b,e,a,d"},
		{"string asc", docstore.Query{Sort: "orgId"}, "a,b,e,c,d"},
		{"string desc", docstore.Query{Sort: "orgId", Desc: true}, "c,d,a,b,e"},
		{"time asc, zero first", docstore.Query{Sort: "at"}, "e,a,b,c,d"},
		{"time desc", docstore.Query{Sort: "at", Desc: true}, "d,c,b,a,e"},
		{"missing sorts first", docstore.Query{Sort: "name"}, "b,e,a,d,c"},
		{"missing sorts last desc", docstore.Query{Sort: "name", Desc: true}, "c,d,a,b,e"},
		{"unknown field falls back to id", docstore.Query{Sort: "nope", Desc: true}, "a,b,c,d,e"},
		{"filter and sort", docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "w")}, Sort: "n", Desc: true}, "b,e,a"},
		{"bool asc", docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "w")}, Sort: "flag"}, "a,b,e"},
	}
	for _, tc := range cases {
		if got := listIDs(t, s, colA, tc.q); got != tc.want {
			t.Errorf("%s: got [%s], want [%s]", tc.name, got, tc.want)
		}
	}
}

func testSkipLimit(t *testing.T, s docstore.Store) {
	seed(t, s)
	cases := []struct {
		name string
		q    docstore.Query
		want string
	}{
		{"limit", docstore.Query{Limit: 2}, "a,b"},
		{"skip", docstore.Query{Skip: 3}, "d,e"},
		{"skip and limit", docstore.Query{Skip: 1, Limit: 2}, "b,c"},
		{"limit larger than result", docstore.Query{Limit: 50}, "a,b,c,d,e"},
		{"skip to the end", docstore.Query{Skip: 5}, ""},
		{"skip past the end", docstore.Query{Skip: 50, Limit: 2}, ""},
		{"page 2 of sorted", docstore.Query{Sort: "n", Desc: true, Skip: 2, Limit: 2}, "e,a"},
		{"filtered page", docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "w")}, Skip: 1, Limit: 1}, "b"},
	}
	for _, tc := range cases {
		if got := listIDs(t, s, colA, tc.q); got != tc.want {
			t.Errorf("%s: got [%s], want [%s]", tc.name, got, tc.want)
		}
	}

	// Paging walks a larger collection without gaps or repeats.
	const total = 250
	for i := 0; i < total; i++ {
		id := fmt.Sprintf("p%04d", i)
		must(t, s.Insert(ctx, colB, id, thing{ID: id, Org: "page", N: i % 7}))
	}
	q := docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "page")}, Sort: "n", Limit: 40}
	var seen []string
	for {
		var page []thing
		must(t, s.List(ctx, colB, q, &page))
		if len(page) == 0 {
			break
		}
		for i, p := range page {
			if i > 0 && (page[i-1].N > p.N || (page[i-1].N == p.N && page[i-1].ID >= p.ID)) {
				t.Fatalf("page out of order at %s", p.ID)
			}
			seen = append(seen, p.ID)
		}
		q.Skip += len(page)
	}
	sort.Strings(seen)
	if len(seen) != total {
		t.Fatalf("paged %d documents, want %d", len(seen), total)
	}
	for i := 1; i < len(seen); i++ {
		if seen[i] == seen[i-1] {
			t.Fatalf("document %s on two pages", seen[i])
		}
	}
}

func testCount(t *testing.T, s docstore.Store) {
	seed(t, s)
	for _, tc := range []struct {
		q    docstore.Query
		want int
	}{
		{docstore.Query{}, 5},
		{docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "w")}}, 3},
		// Count is the size of the whole result: paging does not apply.
		{docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "w")}, Limit: 1}, 3},
		{docstore.Query{Skip: 4, Limit: 1, Sort: "n", Desc: true}, 5},
		{docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "nobody")}}, 0},
	} {
		n, err := s.Count(ctx, colA, tc.q)
		must(t, err)
		if n != tc.want {
			t.Errorf("Count(%+v) = %d, want %d", tc.q, n, tc.want)
		}
	}
}

func testDeleteWhere(t *testing.T, s docstore.Store) {
	seed(t, s)
	n, err := s.DeleteWhere(ctx, colA, docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "nobody")}})
	must(t, err)
	if n != 0 {
		t.Fatalf("deleted %d, want 0", n)
	}
	n, err = s.DeleteWhere(ctx, colA, docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "w"), {Field: "n", Op: docstore.Gte, Value: 2}}})
	must(t, err)
	if n != 2 {
		t.Fatalf("deleted %d, want 2", n)
	}
	if got := listIDs(t, s, colA, docstore.Query{}); got != "a,c,d" {
		t.Fatalf("left [%s], want [a,c,d]", got)
	}
	// Sort and Limit select which documents go: here the one with the lowest n.
	n, err = s.DeleteWhere(ctx, colA, docstore.Query{Sort: "n", Limit: 1})
	must(t, err)
	if n != 1 {
		t.Fatalf("deleted %d, want 1", n)
	}
	if got := listIDs(t, s, colA, docstore.Query{}); got != "a,c" {
		t.Fatalf("left [%s], want [a,c]", got)
	}
	// An empty query empties the collection, and only that one.
	n, err = s.DeleteWhere(ctx, colA, docstore.Query{})
	must(t, err)
	if n != 2 {
		t.Fatalf("deleted %d, want 2", n)
	}
	if got := listIDs(t, s, colA, docstore.Query{}); got != "" {
		t.Fatalf("left [%s]", got)
	}
	if got := listIDs(t, s, colB, docstore.Query{}); got != "zz" {
		t.Fatalf("other collection: [%s]", got)
	}
	n, err = s.DeleteWhere(ctx, "conf_never_written", docstore.Query{})
	must(t, err)
	if n != 0 {
		t.Fatalf("deleted %d from an unknown collection", n)
	}
}

func testTTL(t *testing.T, s docstore.Store) {
	must(t, s.Put(ctx, colA, "keep", thing{ID: "keep", Org: "w"}))
	must(t, s.Put(ctx, colA, "long", thing{ID: "long", Org: "w"}, docstore.PutOptions{TTL: time.Hour}))
	must(t, s.Put(ctx, colA, "zero", thing{ID: "zero", Org: "w"}, docstore.PutOptions{})) // TTL 0 = forever
	must(t, s.Put(ctx, colA, "put", thing{ID: "put", Org: "w", N: 1}, docstore.PutOptions{TTL: TTL}))
	must(t, s.Insert(ctx, colA, "ins", thing{ID: "ins", Org: "w", N: 1}, docstore.PutOptions{TTL: TTL}))

	var got thing
	must(t, s.Get(ctx, colA, "put", &got))
	must(t, s.Get(ctx, colA, "ins", &got))
	if ids := listIDs(t, s, colA, docstore.Query{}); ids != "ins,keep,long,put,zero" {
		t.Fatalf("before expiry: [%s]", ids)
	}

	eventually(t, s, "documents to expire", func() bool {
		return errors.Is(s.Get(ctx, colA, "put", &got), docstore.ErrNotFound) &&
			errors.Is(s.Get(ctx, colA, "ins", &got), docstore.ErrNotFound)
	})
	if ids := listIDs(t, s, colA, docstore.Query{}); ids != "keep,long,zero" {
		t.Fatalf("List after expiry: [%s]", ids)
	}
	n, err := s.Count(ctx, colA, docstore.Query{Where: []docstore.Cond{docstore.Where("orgId", "w")}})
	must(t, err)
	if n != 3 {
		t.Fatalf("Count after expiry: %d", n)
	}
	// An expired document behaves exactly like a missing one.
	wantErr(t, s.Update(ctx, colA, "put", &got, func() error { return nil }), docstore.ErrNotFound)
	wantErr(t, s.Delete(ctx, colA, "put"), docstore.ErrNotFound)
	must(t, s.Insert(ctx, colA, "ins", thing{ID: "ins", Org: "w", N: 2}))
	must(t, s.Get(ctx, colA, "ins", &got))
	if got.N != 2 {
		t.Fatalf("insert over an expired id: %+v", got)
	}
	n, err = s.DeleteWhere(ctx, colA, docstore.Query{})
	must(t, err)
	if n != 4 {
		t.Fatalf("DeleteWhere counted expired documents: %d, want 4", n)
	}
}

// Update keeps the expiry the document had.
func testTTLUpdate(t *testing.T, s docstore.Store) {
	must(t, s.Put(ctx, colA, "a", thing{ID: "a", N: 1}, docstore.PutOptions{TTL: TTL}))
	var doc thing
	must(t, s.Update(ctx, colA, "a", &doc, func() error { doc.N++; return nil }))
	must(t, s.Get(ctx, colA, "a", &doc))
	if doc.N != 2 {
		t.Fatalf("got %+v", doc)
	}
	eventually(t, s, "updated document to expire", func() bool {
		return errors.Is(s.Get(ctx, colA, "a", &doc), docstore.ErrNotFound)
	})
}

// Put without a TTL makes the document permanent again.
func testTTLCleared(t *testing.T, s docstore.Store) {
	must(t, s.Put(ctx, colA, "a", thing{ID: "a", N: 1}, docstore.PutOptions{TTL: TTL}))
	must(t, s.Put(ctx, colA, "a", thing{ID: "a", N: 2}))
	time.Sleep(TTL + 300*time.Millisecond)
	if sw, ok := s.(Sweeper); ok {
		sw.Sweep()
	}
	var doc thing
	must(t, s.Get(ctx, colA, "a", &doc))
	if doc.N != 2 {
		t.Fatalf("got %+v", doc)
	}
}

func testPing(t *testing.T, s docstore.Store) {
	must(t, s.Ping(ctx))
}
