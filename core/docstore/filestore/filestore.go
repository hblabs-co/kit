// Package filestore is the durable local driver of docstore.Store and the
// default. All documents live in memory; the data directory
// holds one append-only log per collection:
//
//	<dir>/LOCK                 held (flock) while the store is open
//	<dir>/<collection>.jsonl   one JSON record per line, in commit order
//
//	{"op":"put","id":"j1","doc":{...}}
//	{"op":"put","id":"s1","exp":"2026-12-08T10:00:00.5Z","doc":{...}}
//	{"op":"del","id":"j1"}
//
// A flush appends the records committed since the last one and fsyncs, so
// its cost depends on what changed, not on the size of the collection. When
// a log holds more than twice the live data (and more than
// Options.CompactMinBytes) it is rewritten: temp file, fsync, rename, fsync
// of the directory. Flushes run Options.FlushDelay (100 ms) after a write
// and once more in Close; a crash loses at most that window. A record torn
// by a crash at the end of a log is dropped on the next Open.
//
// Limits: the whole data set is held in RAM and List scans its collection
// (top-level scalar fields are kept decoded, so a scan is cheap, but it is
// still linear). Prune large append-only collections (DeleteWhere).
package filestore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hblabs-co/kit/core/log"

	"github.com/hblabs-co/kit/core/docstore"
)

const (
	lockName       = "LOCK"
	logExt         = ".jsonl"
	tmpExt         = ".tmp"
	updateAttempts = 20
)

var (
	// ErrLocked: another process (or another Store in this one) has the directory open.
	ErrLocked = errors.New("filestore: data directory is in use")
	// ErrClosed: the store was used after Close.
	ErrClosed = errors.New("filestore: closed")
)

// Options tune the store; the zero value is a good default.
type Options struct {
	// FlushDelay is how long a write may sit in memory before it is appended
	// to disk. Default 100 ms.
	FlushDelay time.Duration
	// SweepInterval is how often expired documents are dropped from memory.
	// Reads never return an expired document regardless. Default 30 s.
	SweepInterval time.Duration
	// CompactMinBytes: logs smaller than this are never compacted. Default 4 MiB.
	CompactMinBytes int64
	// NoSync skips fsync. Only for tests and benchmarks.
	NoSync bool
}

func (o *Options) defaults() {
	if o.FlushDelay <= 0 {
		o.FlushDelay = 100 * time.Millisecond
	}
	if o.SweepInterval <= 0 {
		o.SweepInterval = 30 * time.Second
	}
	if o.CompactMinBytes <= 0 {
		o.CompactMinBytes = 4 << 20
	}
}

// Stats counts disk work since Open (for benchmarks and diagnostics).
type Stats struct {
	Flushes      int64 // flush passes that wrote something
	Appends      int64 // collection logs appended to
	Compactions  int64 // collection logs rewritten
	BytesWritten int64
}

type entry struct {
	raw    []byte         // the document as JSON; never modified in place
	fields map[string]any // top-level fields in the form docstore.Match wants
	rev    uint64
	expire time.Time // zero = never
	size   int64     // bytes of this document's record in the log
}

type collection struct {
	name string
	docs map[string]entry

	// Guarded by Store.mu.
	pending   []byte // records committed but not yet on disk
	liveBytes int64  // sum of entry.size
	compact   bool   // rewrite at the next flush (after an I/O error)

	// Guarded by Store.ioMu.
	file      *os.File
	fileBytes int64
}

// Store implements docstore.Store. Create it with Open.
type Store struct {
	dir  string
	opts Options
	lock *os.File

	mu     sync.RWMutex
	cols   map[string]*collection
	seq    uint64 // revision counter, store-wide
	closed bool
	err    error // last flush error, nil once a flush works again

	ioMu  sync.Mutex // serialises flushes
	stats Stats      // guarded by ioMu

	dirty chan struct{}
	stop  chan struct{}
	done  chan struct{}

	now func() time.Time
}

var _ docstore.Store = (*Store)(nil)

// Open opens (creating it if needed) the data directory with default options.
func Open(dir string) (*Store, error) { return OpenWith(dir, Options{}) }

// OpenWith is Open with explicit options.
func OpenWith(dir string, opts Options) (*Store, error) {
	opts.defaults()
	if dir == "" {
		return nil, errors.New("filestore: empty data directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("filestore: %w", err)
	}
	lock, err := lockDir(dir)
	if err != nil {
		if errors.Is(err, ErrLocked) {
			return nil, err
		}
		return nil, fmt.Errorf("filestore: lock: %w", err)
	}
	s := &Store{
		dir:   dir,
		opts:  opts,
		lock:  lock,
		cols:  map[string]*collection{},
		dirty: make(chan struct{}, 1),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
		now:   time.Now,
	}
	if err := s.load(); err != nil {
		unlockDir(lock)
		return nil, err
	}
	go s.loop()
	return s, nil
}

// ---- log records ----

type record struct {
	Op  string          `json:"op"`
	ID  string          `json:"id"`
	Exp *time.Time      `json:"exp,omitempty"`
	Doc json.RawMessage `json:"doc,omitempty"`
}

const (
	opPut = "put"
	opDel = "del"
)

func putLine(id string, raw []byte, expire time.Time) []byte {
	r := record{Op: opPut, ID: id, Doc: raw}
	if !expire.IsZero() {
		e := expire.UTC()
		r.Exp = &e
	}
	return encodeLine(r)
}

func delLine(id string) []byte { return encodeLine(record{Op: opDel, ID: id}) }

func encodeLine(r record) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf) // appends the newline
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		// Cannot happen: Doc is JSON we produced ourselves.
		panic("filestore: encode record: " + err.Error())
	}
	return buf.Bytes()
}

// Non-scalar fields only need to keep their kind for docstore.Match.
var (
	objectField = map[string]any{}
	arrayField  = []any{}
)

// decodeFields keeps the top-level scalars of a document decoded, so List
// does not parse every document on every call.
func decodeFields(raw []byte) (map[string]any, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return nil, errors.New("filestore: a document must be a JSON object")
	}
	fields := make(map[string]any, len(top))
	for k, v := range top {
		if len(v) == 0 {
			continue
		}
		switch v[0] {
		case 'n': // null: same as missing
		case '{':
			fields[k] = objectField
		case '[':
			fields[k] = arrayField
		case '"':
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return nil, err
			}
			fields[k] = s
		case 't':
			fields[k] = true
		case 'f':
			fields[k] = false
		default:
			var f float64
			if err := json.Unmarshal(v, &f); err != nil {
				return nil, err
			}
			fields[k] = f
		}
	}
	return fields, nil
}

func fileName(col string) string { return url.PathEscape(col) + logExt }

// ---- loading ----

func (s *Store) load() error {
	items, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("filestore: %w", err)
	}
	for _, it := range items {
		name := it.Name()
		if it.IsDir() {
			continue
		}
		if strings.HasSuffix(name, tmpExt) {
			// A compaction that did not reach its rename: the log is still whole.
			_ = os.Remove(filepath.Join(s.dir, name))
			continue
		}
		if !strings.HasSuffix(name, logExt) {
			continue
		}
		col, err := url.PathUnescape(strings.TrimSuffix(name, logExt))
		if err != nil || col == "" || fileName(col) != name {
			return fmt.Errorf("filestore: unexpected file %q in %s", name, s.dir)
		}
		if err := s.loadCollection(col); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) loadCollection(name string) error {
	path := filepath.Join(s.dir, fileName(name))
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("filestore: %w", err)
	}
	c := &collection{name: name, docs: map[string]entry{}}
	now := s.now()
	r := bufio.NewReaderSize(f, 1<<20)
	var good int64 // offset after the last complete record
	for lineNo := 1; ; lineNo++ {
		line, err := r.ReadBytes('\n')
		if err != nil && err != io.EOF {
			f.Close()
			return fmt.Errorf("filestore: read %s: %w", path, err)
		}
		if len(line) == 0 {
			break
		}
		complete := line[len(line)-1] == '\n'
		var rec record
		perr := json.Unmarshal(line, &rec)
		if perr == nil && rec.Op != opPut && rec.Op != opDel {
			perr = fmt.Errorf("unknown op %q", rec.Op)
		}
		var fields map[string]any
		if perr == nil && rec.Op == opPut {
			fields, perr = decodeFields(rec.Doc)
		}
		if !complete || perr != nil {
			// A crash can only tear the last record. Damage anywhere else
			// must not be papered over.
			if rest, _ := r.Peek(1); len(rest) > 0 {
				f.Close()
				return fmt.Errorf("filestore: %s is corrupt at line %d: %v", path, lineNo, perr)
			}
			log.Warn("filestore: dropping torn record at the end of a log",
				"file", path, "line", lineNo, "bytes", len(line))
			if err := f.Truncate(good); err != nil {
				f.Close()
				return fmt.Errorf("filestore: truncate %s: %w", path, err)
			}
			break
		}
		good += int64(len(line))
		old := c.docs[rec.ID]
		c.liveBytes -= old.size
		if rec.Op == opDel {
			delete(c.docs, rec.ID)
			continue
		}
		e := entry{raw: []byte(rec.Doc), fields: fields, size: int64(len(line))}
		if rec.Exp != nil {
			e.expire = *rec.Exp
			if !now.Before(e.expire) {
				delete(c.docs, rec.ID)
				continue
			}
		}
		s.seq++
		e.rev = s.seq
		c.docs[rec.ID] = e
		c.liveBytes += e.size
	}
	if _, err := f.Seek(good, io.SeekStart); err != nil {
		f.Close()
		return fmt.Errorf("filestore: %w", err)
	}
	c.file, c.fileBytes = f, good
	s.cols[name] = c
	return nil
}

// ---- writes ----

func ttl(opts []docstore.PutOptions) time.Duration {
	if len(opts) > 0 {
		return opts[0].TTL
	}
	return 0
}

func (s *Store) live(e entry, ok bool) bool {
	return ok && (e.expire.IsZero() || s.now().Before(e.expire))
}

// col returns the collection, creating it when create is set. Callers hold mu.
func (s *Store) col(name string, create bool) *collection {
	c := s.cols[name]
	if c == nil && create {
		c = &collection{name: name, docs: map[string]entry{}}
		s.cols[name] = c
	}
	return c
}

// commit stores e and queues its log record. Callers hold mu for writing.
func (s *Store) commit(c *collection, id string, e entry, line []byte) {
	s.seq++
	e.rev = s.seq
	e.size = int64(len(line))
	c.liveBytes += e.size - c.docs[id].size
	c.docs[id] = e
	c.pending = append(c.pending, line...)
}

func (s *Store) remove(c *collection, id string) {
	c.liveBytes -= c.docs[id].size
	delete(c.docs, id)
	c.pending = append(c.pending, delLine(id)...)
}

func (s *Store) signal() {
	select {
	case s.dirty <- struct{}{}:
	default:
	}
}

func checkName(col string) error {
	if col == "" {
		return errors.New("filestore: empty collection name")
	}
	return nil
}

func (s *Store) write(col, id string, doc any, d time.Duration, insertOnly bool) error {
	if err := checkName(col); err != nil {
		return err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	fields, err := decodeFields(raw)
	if err != nil {
		return err
	}
	e := entry{raw: raw, fields: fields}
	if d > 0 {
		e.expire = s.now().Add(d)
	}
	line := putLine(id, raw, e.expire)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	c := s.col(col, true)
	if old, ok := c.docs[id]; insertOnly && s.live(old, ok) {
		s.mu.Unlock()
		return docstore.ErrExists
	}
	s.commit(c, id, e, line)
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *Store) Put(_ context.Context, col, id string, doc any, opts ...docstore.PutOptions) error {
	return s.write(col, id, doc, ttl(opts), false)
}

func (s *Store) Insert(_ context.Context, col, id string, doc any, opts ...docstore.PutOptions) error {
	return s.write(col, id, doc, ttl(opts), true)
}

func (s *Store) get(col, id string) (entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return entry{}, ErrClosed
	}
	c := s.cols[col]
	if c == nil {
		return entry{}, docstore.ErrNotFound
	}
	e, ok := c.docs[id]
	if !s.live(e, ok) {
		return entry{}, docstore.ErrNotFound
	}
	return e, nil
}

func (s *Store) Get(_ context.Context, col, id string, out any) error {
	e, err := s.get(col, id)
	if err != nil {
		return err
	}
	if err := docstore.Reset(out); err != nil {
		return err
	}
	return json.Unmarshal(e.raw, out)
}

func (s *Store) Update(ctx context.Context, col, id string, doc any, mutate func() error) error {
	for i := 0; i < updateAttempts; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		e, err := s.get(col, id)
		if err != nil {
			return err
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
		fields, err := decodeFields(raw)
		if err != nil {
			return err
		}
		next := entry{raw: raw, fields: fields, expire: e.expire}
		line := putLine(id, raw, e.expire)

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return ErrClosed
		}
		c := s.cols[col]
		var cur entry
		var ok bool
		if c != nil {
			cur, ok = c.docs[id]
		}
		if !s.live(cur, ok) {
			s.mu.Unlock()
			return docstore.ErrNotFound
		}
		if cur.rev == e.rev {
			s.commit(c, id, next, line)
			s.mu.Unlock()
			s.signal()
			return nil
		}
		s.mu.Unlock()
	}
	return docstore.ErrConflict
}

func (s *Store) Delete(_ context.Context, col, id string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	c := s.cols[col]
	if c == nil {
		s.mu.Unlock()
		return docstore.ErrNotFound
	}
	e, ok := c.docs[id]
	live := s.live(e, ok)
	if ok {
		s.remove(c, id)
	}
	s.mu.Unlock()
	if ok {
		s.signal()
	}
	if !live {
		return docstore.ErrNotFound
	}
	return nil
}

// ---- queries ----

// normalize brings filter values into JSON form once per query instead of
// once per document.
func normalize(conds []docstore.Cond) []docstore.Cond {
	if len(conds) == 0 {
		return nil
	}
	out := make([]docstore.Cond, len(conds))
	for i, c := range conds {
		if c.Op == docstore.In {
			if rv := reflect.ValueOf(c.Value); rv.Kind() == reflect.Slice {
				vals := make([]any, rv.Len())
				for j := range vals {
					vals[j] = docstore.Normalize(rv.Index(j).Interface())
				}
				c.Value = vals
			}
		} else {
			c.Value = docstore.Normalize(c.Value)
		}
		out[i] = c
	}
	return out
}

// rows returns the live documents that match q.Where, sorted and paged.
func (s *Store) rows(col string, q docstore.Query) ([]docstore.Row, error) {
	q.Where = normalize(q.Where)
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, ErrClosed
	}
	var rows []docstore.Row
	if c := s.cols[col]; c != nil {
		for id, e := range c.docs {
			if s.live(e, true) && docstore.Match(e.fields, q.Where) {
				rows = append(rows, docstore.Row{ID: id, Doc: e.fields, Raw: e.raw})
			}
		}
	}
	s.mu.RUnlock()
	q.Where = nil // already applied
	return docstore.Apply(rows, q), nil
}

func (s *Store) List(_ context.Context, col string, q docstore.Query, out any) error {
	rows, err := s.rows(col, q)
	if err != nil {
		return err
	}
	return docstore.DecodeRows(rows, out)
}

func (s *Store) Count(_ context.Context, col string, q docstore.Query) (int, error) {
	q.Limit, q.Skip, q.Sort = 0, 0, ""
	rows, err := s.rows(col, q)
	return len(rows), err
}

func (s *Store) DeleteWhere(_ context.Context, col string, q docstore.Query) (int, error) {
	rows, err := s.rows(col, q)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	conds := normalize(q.Where)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrClosed
	}
	n := 0
	if c := s.cols[col]; c != nil {
		for _, r := range rows {
			// Re-check: the document may have changed since it was selected.
			if e, ok := c.docs[r.ID]; ok && s.live(e, true) && docstore.Match(e.fields, conds) {
				s.remove(c, r.ID)
				n++
			}
		}
	}
	s.mu.Unlock()
	s.signal()
	return n, nil
}

// Collections lists the collections that hold at least one document.
func (s *Store) Collections() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []string
	for name, c := range s.cols {
		if len(c.docs) > 0 {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Export calls fn for every live document of a collection, ordered by id,
// with its raw JSON and expiry (zero = never). migrate.Copy uses it.
func (s *Store) Export(ctx context.Context, col string, fn func(id string, doc json.RawMessage, expire time.Time) error) error {
	rows, err := s.rows(col, docstore.Query{})
	if err != nil {
		return err
	}
	expires := make([]time.Time, len(rows))
	s.mu.RLock()
	if c := s.cols[col]; c != nil {
		for i, r := range rows {
			expires[i] = c.docs[r.ID].expire
		}
	}
	s.mu.RUnlock()
	for i, r := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(r.ID, json.RawMessage(r.Raw), expires[i]); err != nil {
			return err
		}
	}
	return nil
}

// Sweep drops expired documents from memory. Their log records go away with
// the next compaction; a reload skips them.
func (s *Store) Sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cols {
		for id, e := range c.docs {
			if !s.live(e, true) {
				c.liveBytes -= e.size
				delete(c.docs, id)
			}
		}
	}
}

// ---- flushing ----

func (s *Store) loop() {
	defer close(s.done)
	sweep := time.NewTicker(s.opts.SweepInterval)
	defer sweep.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-sweep.C:
			s.Sweep()
			s.signal() // a sweep can make a log worth compacting
		case <-s.dirty:
			// Collect the writes of the next FlushDelay into one append.
			select {
			case <-s.stop:
				return
			case <-time.After(s.opts.FlushDelay):
			}
			if err := s.Flush(); err != nil {
				log.Error("filestore: flush failed, will retry", "dir", s.dir, "err", err)
				select {
				case <-s.stop:
					return
				case <-time.After(time.Second):
				}
				s.signal()
			}
		}
	}
}

type flushJob struct {
	c       *collection
	appendB []byte  // records to append, or
	rewrite []entry // the full live content (compaction)
	ids     []string
}

// Flush writes everything committed so far to disk and returns once it is
// durable. The store calls it by itself; tests and shutdown paths may too.
func (s *Store) Flush() error {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()

	s.mu.Lock()
	var jobs []flushJob
	for _, c := range s.cols {
		total := c.fileBytes + int64(len(c.pending))
		if c.compact || (total > s.opts.CompactMinBytes && total > 2*c.liveBytes) {
			j := flushJob{c: c, rewrite: make([]entry, 0, len(c.docs)), ids: make([]string, 0, len(c.docs))}
			for id, e := range c.docs {
				if s.live(e, true) {
					j.ids = append(j.ids, id)
					j.rewrite = append(j.rewrite, e)
				}
			}
			c.pending, c.compact = nil, false
			jobs = append(jobs, j)
		} else if len(c.pending) > 0 {
			jobs = append(jobs, flushJob{c: c, appendB: c.pending})
			c.pending = nil
		}
	}
	s.mu.Unlock()
	if len(jobs) == 0 {
		return nil
	}

	var errs []error
	for _, j := range jobs {
		var err error
		if j.appendB != nil {
			err = s.appendLog(j.c, j.appendB)
		} else {
			err = s.rewriteLog(j.c, j.ids, j.rewrite)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("filestore: %s: %w", j.c.name, err))
			// The log may now end in half a record. Memory is the truth:
			// replace the file as a whole at the next attempt.
			s.mu.Lock()
			j.c.compact = true
			s.mu.Unlock()
		}
	}
	s.stats.Flushes++
	err := errors.Join(errs...)
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
	return err
}

func (s *Store) sync(f *os.File) error {
	if s.opts.NoSync {
		return nil
	}
	return f.Sync()
}

func (s *Store) appendLog(c *collection, data []byte) error {
	if c.file == nil {
		f, err := os.OpenFile(filepath.Join(s.dir, fileName(c.name)), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		c.file, c.fileBytes = f, 0
		if err := s.syncDir(); err != nil {
			return err
		}
	}
	n, err := c.file.Write(data)
	c.fileBytes += int64(n)
	s.stats.BytesWritten += int64(n)
	if err != nil {
		return err
	}
	s.stats.Appends++
	return s.sync(c.file)
}

// rewriteLog replaces the log by one put record per live document.
func (s *Store) rewriteLog(c *collection, ids []string, entries []entry) error {
	path := filepath.Join(s.dir, fileName(c.name))
	tmp, err := os.OpenFile(path+tmpExt, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		tmp.Close()
		_ = os.Remove(path + tmpExt)
		return err
	}
	w := bufio.NewWriterSize(tmp, 1<<20)
	var written int64
	for i, e := range entries {
		n, err := w.Write(putLine(ids[i], e.raw, e.expire))
		written += int64(n)
		if err != nil {
			return fail(err)
		}
	}
	if err := w.Flush(); err != nil {
		return fail(err)
	}
	if err := s.sync(tmp); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(path + tmpExt)
		return err
	}
	if err := os.Rename(path+tmpExt, path); err != nil {
		_ = os.Remove(path + tmpExt)
		return err
	}
	if c.file != nil {
		_ = c.file.Close()
		c.file = nil
	}
	s.stats.BytesWritten += written
	s.stats.Compactions++
	if err := s.syncDir(); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	c.file, c.fileBytes = f, written
	return nil
}

func (s *Store) syncDir() error {
	if s.opts.NoSync {
		return nil
	}
	d, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Stats reports the disk work done since Open.
func (s *Store) Stats() Stats {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	return s.stats
}

// Ping fails when the store is closed or the last flush did not reach disk.
func (s *Store) Ping(context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ErrClosed
	}
	return s.err
}

// Close flushes, releases the directory lock and makes the store unusable.
// It is safe to call more than once.
func (s *Store) Close(context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true // no commits from here on, so the flush below is the last word
	s.mu.Unlock()

	close(s.stop)
	<-s.done
	err := s.Flush()

	s.ioMu.Lock()
	for _, c := range s.cols {
		if c.file != nil {
			if cerr := c.file.Close(); cerr != nil && err == nil {
				err = cerr
			}
			c.file = nil
		}
	}
	s.ioMu.Unlock()
	unlockDir(s.lock)
	return err
}
