// Package memstore is the in-memory reference driver of docstore.Store. Tests
// use it, and filestore may build on it. Data is lost on exit.
package memstore

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/hblabs-co/kit/core/docstore"
)

const updateAttempts = 20

type entry struct {
	raw    []byte
	rev    uint64
	expire time.Time // zero = never
}

type Store struct {
	mu   sync.RWMutex
	cols map[string]map[string]entry
	// seq hands out revisions. It is store-wide, so a document that is
	// deleted and inserted again never repeats a revision a pending Update saw.
	seq uint64
	now func() time.Time
	// OnChange, when set before use, is called after every committed write
	// with the collection name (still under no lock). filestore hooks in here.
	OnChange func(collection string)
}

func New() *Store {
	return &Store{cols: map[string]map[string]entry{}, now: time.Now}
}

var _ docstore.Store = (*Store)(nil)

func ttl(opts []docstore.PutOptions) time.Duration {
	if len(opts) > 0 {
		return opts[0].TTL
	}
	return 0
}

func (s *Store) live(e entry, ok bool) bool {
	return ok && (e.expire.IsZero() || s.now().Before(e.expire))
}

func (s *Store) changed(col string) {
	if s.OnChange != nil {
		s.OnChange(col)
	}
}

func (s *Store) Get(_ context.Context, col, id string, out any) error {
	s.mu.RLock()
	e, ok := s.cols[col][id]
	s.mu.RUnlock()
	if !s.live(e, ok) {
		return docstore.ErrNotFound
	}
	if err := docstore.Reset(out); err != nil {
		return err
	}
	return json.Unmarshal(e.raw, out)
}

func (s *Store) write(col, id string, doc any, d time.Duration, insertOnly bool) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.cols[col] == nil {
		s.cols[col] = map[string]entry{}
	}
	old, ok := s.cols[col][id]
	if insertOnly && s.live(old, ok) {
		s.mu.Unlock()
		return docstore.ErrExists
	}
	s.seq++
	e := entry{raw: raw, rev: s.seq}
	if d > 0 {
		e.expire = s.now().Add(d)
	}
	s.cols[col][id] = e
	s.mu.Unlock()
	s.changed(col)
	return nil
}

func (s *Store) Put(_ context.Context, col, id string, doc any, opts ...docstore.PutOptions) error {
	return s.write(col, id, doc, ttl(opts), false)
}

func (s *Store) Insert(_ context.Context, col, id string, doc any, opts ...docstore.PutOptions) error {
	return s.write(col, id, doc, ttl(opts), true)
}

func (s *Store) Update(ctx context.Context, col, id string, doc any, mutate func() error) error {
	for i := 0; i < updateAttempts; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.RLock()
		e, ok := s.cols[col][id]
		s.mu.RUnlock()
		if !s.live(e, ok) {
			return docstore.ErrNotFound
		}
		if err := docstore.Reset(doc); err != nil {
			return err
		}
		if err := json.Unmarshal(e.raw, doc); err != nil {
			return err
		}
		if err := mutate(); err != nil {
			return err
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		s.mu.Lock()
		cur, ok := s.cols[col][id]
		if s.live(cur, ok) && cur.rev == e.rev {
			s.seq++
			s.cols[col][id] = entry{raw: raw, rev: s.seq, expire: cur.expire}
			s.mu.Unlock()
			s.changed(col)
			return nil
		}
		s.mu.Unlock()
	}
	return docstore.ErrConflict
}

func (s *Store) Delete(_ context.Context, col, id string) error {
	s.mu.Lock()
	e, ok := s.cols[col][id]
	live := s.live(e, ok)
	delete(s.cols[col], id)
	s.mu.Unlock()
	if !live {
		return docstore.ErrNotFound
	}
	s.changed(col)
	return nil
}

func (s *Store) rows(col string) ([]docstore.Row, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]docstore.Row, 0, len(s.cols[col]))
	for id, e := range s.cols[col] {
		if !s.live(e, true) {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(e.raw, &m); err != nil {
			return nil, err
		}
		rows = append(rows, docstore.Row{ID: id, Doc: m, Raw: e.raw})
	}
	return rows, nil
}

func (s *Store) List(_ context.Context, col string, q docstore.Query, out any) error {
	rows, err := s.rows(col)
	if err != nil {
		return err
	}
	return docstore.DecodeRows(docstore.Apply(rows, q), out)
}

func (s *Store) Count(_ context.Context, col string, q docstore.Query) (int, error) {
	rows, err := s.rows(col)
	if err != nil {
		return 0, err
	}
	q.Limit, q.Skip = 0, 0
	return len(docstore.Apply(rows, q)), nil
}

func (s *Store) DeleteWhere(_ context.Context, col string, q docstore.Query) (int, error) {
	rows, err := s.rows(col)
	if err != nil {
		return 0, err
	}
	hit := docstore.Apply(rows, q)
	s.mu.Lock()
	for _, r := range hit {
		delete(s.cols[col], r.ID)
	}
	s.mu.Unlock()
	if len(hit) > 0 {
		s.changed(col)
	}
	return len(hit), nil
}

// Sweep drops expired documents; drivers on top call it periodically.
func (s *Store) Sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cols {
		for id, e := range c {
			if !s.live(e, true) {
				delete(c, id)
			}
		}
	}
}

// Dump returns the live raw documents of a collection with their expiry
// (zero = never). Load puts one back. Both exist for filestore.
func (s *Store) Dump(col string) map[string]Saved {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Saved, len(s.cols[col]))
	for id, e := range s.cols[col] {
		if s.live(e, true) {
			out[id] = Saved{Doc: json.RawMessage(e.raw), Expire: e.expire}
		}
	}
	return out
}

type Saved struct {
	Doc    json.RawMessage `json:"doc"`
	Expire time.Time       `json:"expire,omitzero"`
}

func (s *Store) Load(col, id string, v Saved) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cols[col] == nil {
		s.cols[col] = map[string]entry{}
	}
	s.seq++
	s.cols[col][id] = entry{raw: []byte(v.Doc), rev: s.seq, expire: v.Expire}
}

func (s *Store) Collections() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.cols))
	for c := range s.cols {
		out = append(out, c)
	}
	return out
}

func (s *Store) Ping(context.Context) error  { return nil }
func (s *Store) Close(context.Context) error { return nil }
