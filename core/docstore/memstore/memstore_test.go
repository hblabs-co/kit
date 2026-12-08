package memstore

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/hblabs-co/kit/core/docstore"
	"github.com/hblabs-co/kit/core/docstore/storetest"
)

func TestBasics(t *testing.T) {
	ctx := context.Background()
	s := New()
	for i, st := range []storetest.JobState{storetest.JobQueued, storetest.JobRunning, storetest.JobQueued} {
		j := storetest.Job{ID: string(rune('a' + i)), OrgID: "w", State: st, Attempts: i, CreatedAt: docstore.Now()}
		if err := s.Insert(ctx, storetest.ColJobs, j.ID, j); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Insert(ctx, storetest.ColJobs, "a", storetest.Job{}); !errors.Is(err, docstore.ErrExists) {
		t.Fatalf("want ErrExists, got %v", err)
	}
	var got []storetest.Job
	q := docstore.Query{Where: []docstore.Cond{docstore.Where("state", storetest.JobQueued), {Field: "attempts", Op: docstore.Gte, Value: 1}}}
	if err := s.List(ctx, storetest.ColJobs, q, &got); err != nil || len(got) != 1 || got[0].ID != "c" {
		t.Fatalf("list: %v %+v", err, got)
	}
	if err := s.List(ctx, storetest.ColJobs, docstore.Query{Sort: "attempts", Desc: true, Limit: 2}, &got); err != nil || len(got) != 2 || got[0].ID != "c" {
		t.Fatalf("sort: %v %+v", err, got)
	}
	var j storetest.Job
	if err := s.Get(ctx, storetest.ColJobs, "zz", &j); !errors.Is(err, docstore.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestUpdateIsAtomic(t *testing.T) {
	ctx := context.Background()
	s := New()
	_ = s.Put(ctx, storetest.ColJobs, "j", storetest.Job{ID: "j"})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 50; k++ {
				var j storetest.Job
				for {
					err := s.Update(ctx, storetest.ColJobs, "j", &j, func() error { j.Attempts++; return nil })
					if err == nil {
						break
					}
					if !errors.Is(err, docstore.ErrConflict) {
						t.Error(err)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	var j storetest.Job
	_ = s.Get(ctx, storetest.ColJobs, "j", &j)
	if j.Attempts != 400 {
		t.Fatalf("lost updates: %d", j.Attempts)
	}
}

func TestFaultyWrapper(t *testing.T) {
	boom := errors.New("store down")
	st := &storetest.Faulty{Store: New()}
	ctx := context.Background()
	if err := st.Put(ctx, storetest.ColJobs, "j", storetest.Job{ID: "j"}); err != nil {
		t.Fatal(err)
	}
	st.Fail = func(op, col string) error {
		if op == storetest.OpDelete && col == storetest.ColJobs {
			return boom
		}
		return nil
	}
	if err := st.Delete(ctx, storetest.ColJobs, "j"); !errors.Is(err, boom) {
		t.Fatalf("Delete: %v", err)
	}
	var j storetest.Job
	if err := st.Get(ctx, storetest.ColJobs, "j", &j); err != nil {
		t.Fatalf("the failed delete removed the document: %v", err)
	}
	st.Fail = nil
	if err := st.Delete(ctx, storetest.ColJobs, "j"); err != nil {
		t.Fatal(err)
	}
}
