// Package mongostore is the MongoDB driver of docstore.Store, built on
// kit/mongo.
//
// Each store collection is a Mongo collection of
//
//	{_id: <id>, rev: <ObjectID>, doc: <the document>, expireAt: <Date, optional>}
//
// doc is the JSON form converted to BSON, so filters, sorting and indexes
// address "doc.<field>". rev changes on every write; Update is optimistic
// concurrency on it. expireAt carries a TTL index, and every read filters
// on it as well, so a document is gone the moment it expires.
//
// Filters follow docstore.Match for scalar fields (see filter.go). Known
// differences from the in-process drivers:
//
//   - a field holding an array matches a condition when one element does;
//   - sorting places a missing field before every value (in process it sorts
//     as the zero value: only different with negative numbers, or when some
//     documents omit a field that others store as "" / 0 / false);
//   - integers beyond 2^63 are stored as doubles.
package mongostore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	mdb "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	kitmongo "github.com/hblabs-co/kit/mongo"

	"github.com/hblabs-co/kit/core/docstore"
)

// EnvTestURL points the integration tests at a MongoDB replica set, e.g.
// mongodb://localhost:27017/?replicaSet=rs0. Without it they are skipped.
// Services do not read it.
const EnvTestURL = "KIT_TEST_MONGO_URL"

const updateAttempts = 20

type Options struct {
	// URL is the mongodb:// connection string.
	URL string
	// Database is required and never taken from the URL path, which is
	// often "admin" (the authentication database).
	Database string
	// AppName shows up in Mongo's currentOp output and logs.
	AppName string
	// Indexes are created by Open; build them with Index.
	Indexes []kitmongo.IndexSpec
	// Collections known up front get their TTL index at Open instead of on
	// first write.
	Collections []string
}

// Store implements docstore.Store. Create it with Open.
type Store struct {
	m   *kitmongo.Mongo
	now func() time.Time
	// ensured remembers the collections whose TTL index exists.
	ensured sync.Map
}

var _ docstore.Store = (*Store)(nil)

// Open connects, pings and creates the indexes of Manifest(opts).
func Open(ctx context.Context, opts Options) (*Store, error) {
	if opts.URL == "" {
		return nil, errors.New("mongostore: empty URL")
	}
	if opts.Database == "" {
		return nil, errors.New("mongostore: empty database name")
	}
	m, err := kitmongo.Open(ctx, kitmongo.Options{URL: opts.URL, Database: opts.Database, AppName: opts.AppName})
	if err != nil {
		return nil, fmt.Errorf("mongostore: %w", err)
	}
	s := &Store{m: m, now: time.Now}
	if err := s.ensureManifest(ctx, Manifest(opts)); err != nil {
		_ = m.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) ensureManifest(ctx context.Context, manifest []kitmongo.IndexSpec) error {
	if err := kitmongo.ValidateManifest(manifest); err != nil {
		return fmt.Errorf("mongostore: %w", err)
	}
	byCol := map[string][]mdb.IndexModel{}
	for _, spec := range manifest {
		byCol[spec.Collection] = append(byCol[spec.Collection], spec.IndexModel())
	}
	for col, models := range byCol {
		if _, err := s.m.Collection(col).Indexes().CreateMany(ctx, models); err != nil {
			return fmt.Errorf("mongostore: indexes of %s: %w", col, err)
		}
		s.ensured.Store(col, true)
	}
	return nil
}

// col returns the collection for writing and makes sure its TTL index
// exists (collections outside the manifest get it on first use).
func (s *Store) col(ctx context.Context, name string) (*mdb.Collection, error) {
	c := s.m.Collection(name)
	if _, ok := s.ensured.Load(name); !ok {
		if _, err := c.Indexes().CreateOne(ctx, ttlIndex(name).IndexModel()); err != nil {
			return nil, fmt.Errorf("mongostore: ttl index of %s: %w", name, err)
		}
		s.ensured.Store(name, true)
	}
	return c, nil
}

type stored struct {
	ID       string        `bson:"_id"`
	Rev      bson.ObjectID `bson:"rev"`
	Doc      bson.Raw      `bson:"doc"`
	ExpireAt *time.Time    `bson:"expireAt,omitempty"`
}

func ttl(opts []docstore.PutOptions) time.Duration {
	if len(opts) > 0 {
		return opts[0].TTL
	}
	return 0
}

func encode(doc any) (bson.D, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return toBSON(raw)
}

func (s *Store) byID(id string) bson.M {
	return bson.M{"$and": bson.A{bson.M{fID: id}, live(s.now())}}
}

func (s *Store) find(ctx context.Context, col, id string) (stored, []byte, error) {
	var st stored
	err := s.m.Collection(col).FindOne(ctx, s.byID(id)).Decode(&st)
	if errors.Is(err, mdb.ErrNoDocuments) {
		return st, nil, docstore.ErrNotFound
	}
	if err != nil {
		return st, nil, fmt.Errorf("mongostore: get %s/%s: %w", col, id, err)
	}
	raw, err := toJSON(st.Doc)
	return st, raw, err
}

func (s *Store) Get(ctx context.Context, col, id string, out any) error {
	_, raw, err := s.find(ctx, col, id)
	if err != nil {
		return err
	}
	if err := docstore.Reset(out); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// replacement builds the update that overwrites document and expiry.
func (s *Store) replacement(doc bson.D, d time.Duration) bson.M {
	set := bson.M{fDoc: doc, fRev: bson.NewObjectID()}
	if d > 0 {
		set[fExpireAt] = s.now().Add(d)
		return bson.M{"$set": set}
	}
	return bson.M{"$set": set, "$unset": bson.M{fExpireAt: ""}}
}

func (s *Store) Put(ctx context.Context, col, id string, doc any, opts ...docstore.PutOptions) error {
	d, err := encode(doc)
	if err != nil {
		return err
	}
	c, err := s.col(ctx, col)
	if err != nil {
		return err
	}
	up := s.replacement(d, ttl(opts))
	for attempt := 0; ; attempt++ {
		_, err = c.UpdateOne(ctx, bson.M{fID: id}, up, options.UpdateOne().SetUpsert(true))
		// Two upserts of a new id can collide; the loser simply updates.
		if err != nil && kitmongo.IsDuplicateKey(err) && attempt < 3 {
			continue
		}
		break
	}
	if err != nil {
		return fmt.Errorf("mongostore: put %s/%s: %w", col, id, err)
	}
	return nil
}

func (s *Store) Insert(ctx context.Context, col, id string, doc any, opts ...docstore.PutOptions) error {
	d, err := encode(doc)
	if err != nil {
		return err
	}
	c, err := s.col(ctx, col)
	if err != nil {
		return err
	}
	ins := bson.D{{Key: fID, Value: id}, {Key: fRev, Value: bson.NewObjectID()}, {Key: fDoc, Value: d}}
	if t := ttl(opts); t > 0 {
		ins = append(ins, bson.E{Key: fExpireAt, Value: s.now().Add(t)})
	}
	_, err = c.InsertOne(ctx, ins)
	if err == nil {
		return nil
	}
	if !kitmongo.IsDuplicateKey(err) {
		return fmt.Errorf("mongostore: insert %s/%s: %w", col, id, err)
	}
	// The id is taken, but maybe by a document that has expired and that the
	// TTL monitor has not removed yet: that one may be replaced.
	expired := bson.M{fID: id, fExpireAt: bson.M{"$lte": s.now()}}
	res, err := c.UpdateOne(ctx, expired, s.replacement(d, ttl(opts)))
	if err != nil {
		return fmt.Errorf("mongostore: insert %s/%s: %w", col, id, err)
	}
	if res.MatchedCount == 0 {
		return docstore.ErrExists
	}
	return nil
}

func (s *Store) Update(ctx context.Context, col, id string, doc any, mutate func() error) error {
	for i := 0; i < updateAttempts; i++ {
		if i > 0 {
			// Back off a little so that contenders do not collide again.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(rand.Int64N(int64(i) * int64(2*time.Millisecond)))):
			}
		}
		st, raw, err := s.find(ctx, col, id)
		if err != nil {
			return err
		}
		if err := docstore.Reset(doc); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, doc); err != nil {
			return err
		}
		if err := mutate(); err != nil {
			return err
		}
		d, err := encode(doc)
		if err != nil {
			return err
		}
		// Only if nobody wrote in between (rev) and it is still alive. The
		// expiry stays as it is.
		filter := bson.M{"$and": bson.A{bson.M{fID: id, fRev: st.Rev}, live(s.now())}}
		res, err := s.m.Collection(col).UpdateOne(ctx, filter,
			bson.M{"$set": bson.M{fDoc: d, fRev: bson.NewObjectID()}})
		if err != nil {
			return fmt.Errorf("mongostore: update %s/%s: %w", col, id, err)
		}
		if res.MatchedCount == 1 {
			return nil
		}
	}
	return docstore.ErrConflict
}

func (s *Store) Delete(ctx context.Context, col, id string) error {
	res, err := s.m.Collection(col).DeleteOne(ctx, s.byID(id))
	if err != nil {
		return fmt.Errorf("mongostore: delete %s/%s: %w", col, id, err)
	}
	if res.DeletedCount == 0 {
		return docstore.ErrNotFound
	}
	return nil
}

func (s *Store) rows(ctx context.Context, col string, q docstore.Query, withDoc bool) ([]stored, error) {
	filter, err := buildFilter(q.Where, s.now())
	if err != nil {
		return nil, err
	}
	sort, err := buildSort(q)
	if err != nil {
		return nil, err
	}
	fo := options.Find().SetSort(sort)
	if q.Skip > 0 {
		fo.SetSkip(int64(q.Skip))
	}
	if q.Limit > 0 {
		fo.SetLimit(int64(q.Limit))
	}
	if !withDoc {
		fo.SetProjection(bson.M{fID: 1})
	}
	cur, err := s.m.Collection(col).Find(ctx, filter, fo)
	if err != nil {
		return nil, fmt.Errorf("mongostore: list %s: %w", col, err)
	}
	var out []stored
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("mongostore: list %s: %w", col, err)
	}
	return out, nil
}

func (s *Store) List(ctx context.Context, col string, q docstore.Query, out any) error {
	found, err := s.rows(ctx, col, q, true)
	if err != nil {
		return err
	}
	rows := make([]docstore.Row, len(found))
	for i, st := range found {
		raw, err := toJSON(st.Doc)
		if err != nil {
			return err
		}
		rows[i] = docstore.Row{ID: st.ID, Raw: raw}
	}
	return docstore.DecodeRows(rows, out)
}

func (s *Store) Count(ctx context.Context, col string, q docstore.Query) (int, error) {
	filter, err := buildFilter(q.Where, s.now())
	if err != nil {
		return 0, err
	}
	n, err := s.m.Collection(col).CountDocuments(ctx, filter)
	if err != nil {
		return 0, fmt.Errorf("mongostore: count %s: %w", col, err)
	}
	return int(n), nil
}

func (s *Store) DeleteWhere(ctx context.Context, col string, q docstore.Query) (int, error) {
	filter, err := buildFilter(q.Where, s.now())
	if err != nil {
		return 0, err
	}
	if q.Skip > 0 || q.Limit > 0 {
		// "The first N": select the ids, then delete those that still match.
		found, err := s.rows(ctx, col, q, false)
		if err != nil || len(found) == 0 {
			return 0, err
		}
		ids := make(bson.A, len(found))
		for i, st := range found {
			ids[i] = st.ID
		}
		filter = bson.M{"$and": bson.A{bson.M{fID: bson.M{"$in": ids}}, filter}}
	}
	res, err := s.m.Collection(col).DeleteMany(ctx, filter)
	if err != nil {
		return 0, fmt.Errorf("mongostore: delete where %s: %w", col, err)
	}
	return int(res.DeletedCount), nil
}

// Collections lists the collections present in the database.
func (s *Store) Collections(ctx context.Context) ([]string, error) {
	names, err := s.m.Database().ListCollectionNames(ctx, bson.M{})
	if err != nil {
		return nil, fmt.Errorf("mongostore: %w", err)
	}
	out := names[:0]
	for _, n := range names {
		if !strings.HasPrefix(n, "system.") {
			out = append(out, n)
		}
	}
	return out, nil
}

// Export calls fn for every live document of a collection, ordered by id,
// with its JSON form and expiry (zero = never). migrate.Copy uses it.
func (s *Store) Export(ctx context.Context, col string, fn func(id string, doc json.RawMessage, expire time.Time) error) error {
	cur, err := s.m.Collection(col).Find(ctx, live(s.now()), options.Find().SetSort(bson.D{{Key: fID, Value: 1}}))
	if err != nil {
		return fmt.Errorf("mongostore: export %s: %w", col, err)
	}
	defer cur.Close(ctx)
	for cur.Next(ctx) {
		var st stored
		if err := cur.Decode(&st); err != nil {
			return fmt.Errorf("mongostore: export %s: %w", col, err)
		}
		raw, err := toJSON(st.Doc)
		if err != nil {
			return err
		}
		var exp time.Time
		if st.ExpireAt != nil {
			exp = *st.ExpireAt
		}
		if err := fn(st.ID, raw, exp); err != nil {
			return err
		}
	}
	if err := cur.Err(); err != nil {
		return fmt.Errorf("mongostore: export %s: %w", col, err)
	}
	return nil
}

// Database gives tests and tools access to the underlying database.
func (s *Store) Database() *mdb.Database { return s.m.Database() }

func (s *Store) Ping(ctx context.Context) error { return s.m.Ping(ctx) }

func (s *Store) Close(context.Context) error { return s.m.Close() }
