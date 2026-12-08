// Package migrate copies documents from one docstore.Store to another, for
// example to move a service from the file store to MongoDB.
package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/hblabs-co/kit/core/docstore"
	"github.com/hblabs-co/kit/core/docstore/memstore"
)

// Exporter is implemented by drivers that can hand out their documents
// verbatim: the id under which each is stored, its JSON, and when it expires
// (zero = never). filestore and mongostore do; memstore is read through its
// Dump method.
type Exporter interface {
	Export(ctx context.Context, collection string, fn func(id string, doc json.RawMessage, expire time.Time) error) error
}

// CollectionReport says what happened to one collection.
type CollectionReport struct {
	Collection string
	Copied     int // documents written to dst
	WithTTL    int // of those, written with their remaining lifetime
	Expired    int // skipped: their lifetime ran out during the copy
	// TTLLost: the source cannot tell when documents expire (see Copy), so
	// every document of this collection was written without a TTL.
	TTLLost bool
}

// Report is the result of Copy.
type Report struct {
	Collections []CollectionReport
	Copied      int
	TTLLost     bool // true if any collection lost its TTLs
}

const pageSize = 500

// Copy writes every live document of the given collections from src to dst
// with Put, under the same id. The caller names the collections: a store
// cannot list them.
//
//   - It overwrites documents that exist in dst and never deletes from dst,
//     so it can be repeated; run it while nothing writes to src.
//   - Remaining lifetimes are kept when src is a memstore or implements
//     Exporter (filestore, mongostore). For any other source the documents
//     are read with List, the id is taken from the document's "id" field and
//     TTLs are lost: the copies never expire (Report.TTLLost).
//
// On error the report covers what was copied up to that point.
func Copy(ctx context.Context, src, dst docstore.Store, collections []string) (Report, error) {
	var rep Report
	for _, col := range collections {
		cr, err := copyCollection(ctx, src, dst, col)
		rep.Collections = append(rep.Collections, cr)
		rep.Copied += cr.Copied
		rep.TTLLost = rep.TTLLost || cr.TTLLost
		if err != nil {
			return rep, fmt.Errorf("migrate: %s: %w", col, err)
		}
	}
	return rep, nil
}

func copyCollection(ctx context.Context, src, dst docstore.Store, col string) (CollectionReport, error) {
	cr := CollectionReport{Collection: col}
	put := func(id string, doc json.RawMessage, expire time.Time) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var opts []docstore.PutOptions
		if !expire.IsZero() {
			left := time.Until(expire)
			if left <= 0 {
				cr.Expired++
				return nil
			}
			opts = append(opts, docstore.PutOptions{TTL: left})
		}
		if err := dst.Put(ctx, col, id, doc, opts...); err != nil {
			return fmt.Errorf("put %q: %w", id, err)
		}
		cr.Copied++
		if len(opts) > 0 {
			cr.WithTTL++
		}
		return nil
	}

	switch s := src.(type) {
	case Exporter:
		return cr, s.Export(ctx, col, put)
	case *memstore.Store:
		dump := s.Dump(col)
		ids := make([]string, 0, len(dump))
		for id := range dump {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			if err := put(id, dump[id].Doc, dump[id].Expire); err != nil {
				return cr, err
			}
		}
		return cr, nil
	}

	// Any other store: only the Store interface is available.
	for skip := 0; ; skip += pageSize {
		var page []json.RawMessage
		if err := src.List(ctx, col, docstore.Query{Skip: skip, Limit: pageSize}, &page); err != nil {
			return cr, err
		}
		for _, doc := range page {
			var head struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(doc, &head); err != nil || head.ID == "" {
				return cr, errors.New(`a document has no "id" field and the source cannot export ids`)
			}
			if err := put(head.ID, doc, time.Time{}); err != nil {
				return cr, err
			}
		}
		if len(page) > 0 {
			cr.TTLLost = true
		}
		if len(page) < pageSize {
			return cr, nil
		}
	}
}
