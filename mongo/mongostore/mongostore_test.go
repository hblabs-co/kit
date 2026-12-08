package mongostore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	kitmongo "github.com/hblabs-co/kit/mongo"

	"github.com/hblabs-co/kit/core/docstore"
	"github.com/hblabs-co/kit/core/docstore/storetest"
)

// testOptions is the manifest of a made-up service.
var testOptions = Options{
	AppName: "kit-mongostore-test",
	Indexes: []kitmongo.IndexSpec{
		Index(storetest.ColJobs, "org_state", "orgId", "state"),
		Index(storetest.ColJobs, "state", "state"),
		Index(storetest.ColRunEvents, "run_seq", "runId", "seq"),
	},
	Collections: []string{storetest.ColOrgs, storetest.ColJobs, storetest.ColRunEvents, storetest.ColSessions, storetest.ColWorkers},
}

func TestManifestIsValid(t *testing.T) {
	m := Manifest(testOptions)
	if err := kitmongo.ValidateManifest(m); err != nil {
		t.Fatal(err)
	}
	ttl := map[string]bool{}
	for _, spec := range m {
		if spec.Name == ttlIndexName {
			ttl[spec.Collection] = true
		}
	}
	for _, c := range testOptions.Collections {
		if !ttl[c] {
			t.Errorf("collection %s has no TTL index", c)
		}
	}
}

func TestJSONRoundTrip(t *testing.T) {
	for _, in := range []string{
		`{}`,
		`{"z":1,"a":"x","m":{"b":[1,2.5,-3,1e3,"s",null,true,false,{"k":[]}],"a":{}}}`,
		`{"big":9007199254740993,"neg":-9223372036854775808,"huge":18446744073709551615,"f":0.1,"zero":0,"negzero":-0.0}`,
		`{"text":"line\nbreak \"quoted\" \\ <tag> & ünïcödé ✓ \u0000 end","":"empty key"}`,
		`{"$date":"not extended json","a.b":1,"$oid":{"$numberLong":"5"}}`,
	} {
		d, err := toBSON([]byte(in))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		raw, err := bson.Marshal(d)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		out, err := toJSON(raw)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		var want, got any
		if err := json.Unmarshal([]byte(in), &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%s -> invalid JSON %s: %v", in, out, err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("round trip\n in  %s\n out %s", in, out)
		}
	}
	// Key order and integer precision survive.
	d, _ := toBSON([]byte(`{"z":9007199254740993,"a":1}`))
	raw, _ := bson.Marshal(d)
	out, _ := toJSON(raw)
	if string(out) != `{"z":9007199254740993,"a":1}` {
		t.Errorf("got %s", out)
	}
	for _, bad := range []string{`"string"`, `[1]`, `{"a":1} x`, `{"a":`, ``} {
		if _, err := toBSON([]byte(bad)); err == nil {
			t.Errorf("toBSON accepted %q", bad)
		}
	}
}

func TestFilterRejectsBadInput(t *testing.T) {
	now := time.Now()
	for _, c := range []docstore.Cond{
		{Field: "", Value: 1},
		{Field: "a.b", Value: 1},
		{Field: "$where", Value: "x"},
		{Field: "a", Value: map[string]any{"$gt": ""}},
		{Field: "a", Op: docstore.In, Value: []any{[]int{1}}},
	} {
		if _, err := buildFilter([]docstore.Cond{c}, now); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	if _, err := buildSort(docstore.Query{Sort: "a.b"}); err == nil {
		t.Error("accepted a dotted sort field")
	}
}

func testURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv(EnvTestURL)
	if url == "" {
		t.Skipf("%s is not set", EnvTestURL)
	}
	return url
}

// openTest opens a store on a fresh database that is dropped at cleanup.
func openTest(t *testing.T) *Store {
	t.Helper()
	var r [6]byte
	_, _ = rand.Read(r[:])
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	o := testOptions
	o.URL, o.Database = testURL(t), "kit_test_"+hex.EncodeToString(r[:])
	s, err := Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The suite closes its store; drop through a second connection.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		m, err := kitmongo.Open(ctx, kitmongo.Options{URL: testURL(t), Database: s.m.DatabaseName()})
		if err != nil {
			t.Errorf("cleanup: %v", err)
			return
		}
		defer m.Close()
		if err := m.Database().Drop(ctx); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	return s
}

func TestConformance(t *testing.T) {
	testURL(t)
	storetest.Run(t, func(t *testing.T) docstore.Store { return openTest(t) })
}

func TestIndexesAndShape(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	defer s.Close(ctx)

	// The manifest exists after Open, and opening again is idempotent.
	if err := s.ensureManifest(ctx, Manifest(testOptions)); err != nil {
		t.Fatal(err)
	}
	names := func(col string) map[string]bool {
		specs, err := s.Database().Collection(col).Indexes().ListSpecifications(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, sp := range specs {
			out[sp.Name] = true
		}
		return out
	}
	if got := names(storetest.ColJobs); !got["org_state"] || !got["state"] || !got[ttlIndexName] {
		t.Fatalf("jobs indexes: %v", got)
	}
	if got := names(storetest.ColRunEvents); !got["run_seq"] || !got[ttlIndexName] {
		t.Fatalf("run_events indexes: %v", got)
	}

	// The stored shape is what the package comment promises.
	job := storetest.Job{ID: "j1", OrgID: "w", State: storetest.JobQueued, Attempts: 2, CreatedAt: docstore.Now()}
	if err := s.Put(ctx, storetest.ColJobs, job.ID, job, docstore.PutOptions{TTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	var raw bson.M
	if err := s.Database().Collection(storetest.ColJobs).FindOne(ctx, bson.M{"_id": "j1", "doc.orgId": "w", "doc.state": "queued"}).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["rev"].(bson.ObjectID); !ok {
		t.Errorf("rev is %T", raw["rev"])
	}
	if _, ok := raw["expireAt"].(bson.DateTime); !ok {
		t.Errorf("expireAt is %T", raw["expireAt"])
	}
	doc, _ := raw["doc"].(bson.D)
	if len(doc) == 0 {
		t.Fatalf("doc is %T", raw["doc"])
	}

	// A typical job query uses the org_state index.
	filter, err := buildFilter([]docstore.Cond{docstore.Where("orgId", "w"), {Field: "state", Op: docstore.In, Value: []storetest.JobState{storetest.JobQueued, storetest.JobRunning}}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var plan bson.M
	cmd := bson.D{{Key: "explain", Value: bson.D{{Key: "find", Value: storetest.ColJobs}, {Key: "filter", Value: filter}}}, {Key: "verbosity", Value: "queryPlanner"}}
	if err := s.Database().RunCommand(ctx, cmd).Decode(&plan); err != nil {
		t.Fatal(err)
	}
	if js, _ := bson.MarshalExtJSON(plan["queryPlanner"], false, false); !json.Valid(js) || !containsAll(string(js), "IXSCAN", "org_state") {
		t.Errorf("job query does not use org_state: %s", js)
	}

	// A collection outside the manifest gets its TTL index on first write.
	if err := s.Put(ctx, "adhoc", "x", map[string]any{"id": "x"}); err != nil {
		t.Fatal(err)
	}
	if got := names("adhoc"); !got[ttlIndexName] {
		t.Fatalf("adhoc indexes: %v", got)
	}
	cols, err := s.Collections(ctx)
	if err != nil || len(cols) < len(testOptions.Collections)+1 {
		t.Fatalf("collections: %v %v", cols, err)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
