// Package docstore is a small document-store contract, so that the same
// service code runs on local files today and on MongoDB later. Drivers:
// memstore and filestore (in this module) and mongostore (in kit/mongo);
// all pass storetest.Run. migrate copies documents between drivers.
//
// Documents are Go structs with json tags. Drivers persist the JSON form;
// filters and sorting address top-level JSON field names ("orgId", "state").
// Time marshals fixed-width, so times compare as strings.
package docstore

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNotFound: no document with that id.
	ErrNotFound = errors.New("store: not found")
	// ErrExists: Insert on an id that is taken.
	ErrExists = errors.New("store: already exists")
	// ErrConflict: Update lost a race more often than the driver retries.
	ErrConflict = errors.New("store: conflict")
)

type Op string

const (
	Eq  Op = "eq"
	Ne  Op = "ne"
	In  Op = "in" // Value is a []string or []any
	Lt  Op = "lt"
	Lte Op = "lte"
	Gt  Op = "gt"
	Gte Op = "gte"
)

// Cond compares one top-level JSON field. Values are strings, bools or
// numbers (or a slice of them for In). A missing field equals "" / false / 0.
type Cond struct {
	Field string
	Op    Op
	Value any
}

func Where(field string, value any) Cond { return Cond{Field: field, Op: Eq, Value: value} }

// Query: all conditions must hold (AND).
type Query struct {
	Where []Cond
	Sort  string // top-level field; empty = by id
	Desc  bool
	Limit int // 0 = no limit
	Skip  int
}

// PutOptions: TTL > 0 makes the document disappear after that time
// (best effort, at most about a minute late).
type PutOptions struct {
	TTL time.Duration
}

// Store is safe for concurrent use.
type Store interface {
	// Get decodes the document into out (a pointer to a struct).
	Get(ctx context.Context, collection, id string, out any) error
	// Put creates or replaces.
	Put(ctx context.Context, collection, id string, doc any, opts ...PutOptions) error
	// Insert creates; ErrExists if the id is taken. Atomic.
	Insert(ctx context.Context, collection, id string, doc any, opts ...PutOptions) error
	// Update reads the document into doc (a pointer), calls mutate, and writes
	// doc back only if nobody changed it in between; otherwise it re-reads and
	// calls mutate again (several attempts, then ErrConflict). If mutate
	// returns an error nothing is written and that error is returned.
	// It is the primitive for state transitions and leases.
	Update(ctx context.Context, collection, id string, doc any, mutate func() error) error
	Delete(ctx context.Context, collection, id string) error
	// List decodes matching documents into out (a pointer to a slice of structs).
	List(ctx context.Context, collection string, q Query, out any) error
	Count(ctx context.Context, collection string, q Query) (int, error)
	// DeleteWhere removes matching documents and reports how many.
	DeleteWhere(ctx context.Context, collection string, q Query) (int, error)
	// Ping checks that the backend is reachable (readiness probe).
	Ping(ctx context.Context) error
	Close(ctx context.Context) error
}
