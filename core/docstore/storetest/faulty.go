package storetest

import (
	"context"

	"github.com/hblabs-co/kit/core/docstore"
)

// Operation names passed to Faulty.Fail.
const (
	OpGet         = "get"
	OpPut         = "put"
	OpInsert      = "insert"
	OpUpdate      = "update"
	OpDelete      = "delete"
	OpList        = "list"
	OpCount       = "count"
	OpDeleteWhere = "deleteWhere"
)

// Faulty wraps a store and lets a test make chosen operations fail, to
// exercise what a service does when its store is down in the middle of a
// request:
//
//	st := &storetest.Faulty{Store: memstore.New()}
//	st.Fail = func(op, collection string) error {
//		if op == storetest.OpDelete && collection == "sessions" {
//			return errors.New("store down")
//		}
//		return nil
//	}
//
// Fail is called before the operation; a non-nil error is returned instead
// of running it. Set Fail only while no request is in flight.
type Faulty struct {
	docstore.Store
	Fail func(op, collection string) error
}

func (f *Faulty) fail(op, collection string) error {
	if f.Fail == nil {
		return nil
	}
	return f.Fail(op, collection)
}

func (f *Faulty) Get(ctx context.Context, collection, id string, out any) error {
	if err := f.fail(OpGet, collection); err != nil {
		return err
	}
	return f.Store.Get(ctx, collection, id, out)
}

func (f *Faulty) Put(ctx context.Context, collection, id string, doc any, opts ...docstore.PutOptions) error {
	if err := f.fail(OpPut, collection); err != nil {
		return err
	}
	return f.Store.Put(ctx, collection, id, doc, opts...)
}

func (f *Faulty) Insert(ctx context.Context, collection, id string, doc any, opts ...docstore.PutOptions) error {
	if err := f.fail(OpInsert, collection); err != nil {
		return err
	}
	return f.Store.Insert(ctx, collection, id, doc, opts...)
}

func (f *Faulty) Update(ctx context.Context, collection, id string, doc any, mutate func() error) error {
	if err := f.fail(OpUpdate, collection); err != nil {
		return err
	}
	return f.Store.Update(ctx, collection, id, doc, mutate)
}

func (f *Faulty) Delete(ctx context.Context, collection, id string) error {
	if err := f.fail(OpDelete, collection); err != nil {
		return err
	}
	return f.Store.Delete(ctx, collection, id)
}

func (f *Faulty) List(ctx context.Context, collection string, q docstore.Query, out any) error {
	if err := f.fail(OpList, collection); err != nil {
		return err
	}
	return f.Store.List(ctx, collection, q, out)
}

func (f *Faulty) Count(ctx context.Context, collection string, q docstore.Query) (int, error) {
	if err := f.fail(OpCount, collection); err != nil {
		return 0, err
	}
	return f.Store.Count(ctx, collection, q)
}

func (f *Faulty) DeleteWhere(ctx context.Context, collection string, q docstore.Query) (int, error) {
	if err := f.fail(OpDeleteWhere, collection); err != nil {
		return 0, err
	}
	return f.Store.DeleteWhere(ctx, collection, q)
}
