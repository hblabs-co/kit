package mongostore

import (
	"go.mongodb.org/mongo-driver/v2/bson"

	kitmongo "github.com/hblabs-co/kit/mongo"
)

const ttlIndexName = "ttl_expireAt"

func ttlIndex(collection string) kitmongo.IndexSpec {
	return kitmongo.IndexSpec{
		Collection: collection,
		Name:       ttlIndexName,
		Keys:       bson.D{{Key: fExpireAt, Value: 1}},
		TTLSeconds: kitmongo.TTL(0), // expire at the stored instant
	}
}

// Index describes an ascending index on top-level document fields, in the
// stored shape ("doc.<field>"), for Options.Indexes:
//
//	mongostore.Index("jobs", "org_state", "orgId", "state")
//
// Keep the list in step with the queries of the service: a filter on a
// field that is not a prefix of an index scans the collection.
func Index(collection, name string, fields ...string) kitmongo.IndexSpec {
	keys := bson.D{}
	for _, f := range fields {
		keys = append(keys, bson.E{Key: fDoc + "." + f, Value: 1})
	}
	return kitmongo.IndexSpec{Collection: collection, Name: name, Keys: keys}
}

// Manifest is the list of indexes Open creates for these options
// (idempotent): Options.Indexes, plus the TTL index of every collection
// named there or in Options.Collections. A collection that is not listed
// gets its TTL index on first write.
func Manifest(opts Options) []kitmongo.IndexSpec {
	m := append([]kitmongo.IndexSpec(nil), opts.Indexes...)
	seen := map[string]bool{}
	ttl := func(c string) {
		if !seen[c] {
			seen[c] = true
			m = append(m, ttlIndex(c))
		}
	}
	for _, spec := range opts.Indexes {
		ttl(spec.Collection)
	}
	for _, c := range opts.Collections {
		ttl(c)
	}
	return m
}
