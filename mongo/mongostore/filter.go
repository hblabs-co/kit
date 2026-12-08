package mongostore

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/hblabs-co/kit/core/docstore"
)

// Stored shape: {_id, rev, doc, expireAt}. Filters and sorting address
// "doc.<field>".
const (
	fID       = "_id"
	fRev      = "rev"
	fDoc      = "doc"
	fExpireAt = "expireAt"
)

// live matches documents that have not expired. Every read carries it, so
// expiry is exact although Mongo's TTL monitor only runs once a minute.
func live(now time.Time) bson.M {
	return bson.M{"$or": bson.A{
		bson.M{fExpireAt: nil}, // missing
		bson.M{fExpireAt: bson.M{"$gt": now}},
	}}
}

var matchNothing = bson.M{fID: bson.M{"$in": bson.A{}}}

func fieldPath(field string) (string, error) {
	if field == "" || strings.HasPrefix(field, "$") || strings.ContainsAny(field, ".\x00") {
		return "", fmt.Errorf("mongostore: unsupported field name %q", field)
	}
	return fDoc + "." + field, nil
}

// buildFilter translates conditions so that they select what docstore.Match
// selects for scalar fields:
//
//   - a missing (or null) field equals "", 0 and false;
//   - values of different kinds order bool < number < string.
//
// One difference remains and is documented in the package comment: a field
// that holds an array matches when one of its elements does.
func buildFilter(conds []docstore.Cond, now time.Time) (bson.M, error) {
	and := bson.A{live(now)}
	for _, c := range conds {
		m, err := buildCond(c)
		if err != nil {
			return nil, err
		}
		and = append(and, m)
	}
	return bson.M{"$and": and}, nil
}

func scalar(v any) (any, error) {
	v = docstore.Normalize(v)
	switch v.(type) {
	case nil, string, float64, bool:
		return v, nil
	}
	return nil, fmt.Errorf("mongostore: unsupported filter value of type %T", v)
}

func isZero(v any) bool {
	switch x := v.(type) {
	case string:
		return x == ""
	case float64:
		return x == 0
	case bool:
		return !x
	}
	return false
}

var zeros = []any{false, float64(0), ""}

func buildCond(c docstore.Cond) (bson.M, error) {
	f, err := fieldPath(c.Field)
	if err != nil {
		return nil, err
	}
	switch c.Op {
	case docstore.Eq, "":
		v, err := scalar(c.Value)
		if err != nil {
			return nil, err
		}
		return bson.M{f: bson.M{"$in": eqSet(v)}}, nil
	case docstore.Ne:
		v, err := scalar(c.Value)
		if err != nil {
			return nil, err
		}
		return bson.M{f: bson.M{"$nin": eqSet(v)}}, nil
	case docstore.In:
		rv := reflect.ValueOf(c.Value)
		if rv.Kind() != reflect.Slice {
			return matchNothing, nil
		}
		set := bson.A{}
		for i := 0; i < rv.Len(); i++ {
			v, err := scalar(rv.Index(i).Interface())
			if err != nil {
				return nil, err
			}
			set = append(set, eqSet(v)...)
		}
		return bson.M{f: bson.M{"$in": set}}, nil
	case docstore.Lt, docstore.Lte, docstore.Gt, docstore.Gte:
		v, err := scalar(c.Value)
		if err != nil {
			return nil, err
		}
		return rangeCond(f, c.Op, v), nil
	}
	return matchNothing, nil // unknown operator, as docstore.Match
}

// eqSet lists the stored values that equal v: v itself, plus null (which
// also matches a missing field) when v is a zero value. A nil filter value
// equals every zero value.
func eqSet(v any) bson.A {
	switch {
	case v == nil:
		return bson.A{nil, "", float64(0), false}
	case isZero(v):
		return bson.A{v, nil}
	}
	return bson.A{v}
}

var mongoOp = map[docstore.Op]string{docstore.Lt: "$lt", docstore.Lte: "$lte", docstore.Gt: "$gt", docstore.Gte: "$gte"}

// Kinds in the order docstore.Match gives them, with Mongo's $type aliases.
var kinds = []string{"bool", "number", "string"}

func kindOf(v any) int {
	switch v.(type) {
	case bool:
		return 0
	case float64:
		return 1
	}
	return 2
}

func holds(op docstore.Op, cmp int) bool {
	switch op {
	case docstore.Lt:
		return cmp < 0
	case docstore.Lte:
		return cmp <= 0
	case docstore.Gt:
		return cmp > 0
	}
	return cmp >= 0
}

func cmpZero(v any) int { // compare(zero value of v's kind, v)
	switch x := v.(type) {
	case string:
		if x > "" {
			return -1
		}
	case float64:
		if x > 0 {
			return -1
		} else if x < 0 {
			return 1
		}
	case bool:
		if x {
			return -1
		}
	}
	return 0
}

func rangeCond(f string, op docstore.Op, v any) bson.M {
	mop := mongoOp[op]
	if v == nil {
		// Against nil every kind is compared with its own zero value.
		or := bson.A{}
		for _, z := range zeros {
			or = append(or, bson.M{f: bson.M{mop: z}})
		}
		if op == docstore.Lte || op == docstore.Gte {
			or = append(or, bson.M{f: nil})
		}
		return bson.M{"$or": or}
	}
	// Mongo compares within the kind of v only ("type bracketing").
	or := bson.A{bson.M{f: bson.M{mop: v}}}
	// A missing field counts as the zero value of v's kind.
	if holds(op, cmpZero(v)) {
		or = append(or, bson.M{f: nil})
	}
	// Other kinds are entirely below or above.
	k := kindOf(v)
	var others bson.A
	for i, name := range kinds {
		if (i < k && (op == docstore.Lt || op == docstore.Lte)) || (i > k && (op == docstore.Gt || op == docstore.Gte)) {
			others = append(others, name)
		}
	}
	if len(others) > 0 {
		or = append(or, bson.M{f: bson.M{"$type": others}})
	}
	if len(or) == 1 {
		return or[0].(bson.M)
	}
	return bson.M{"$or": or}
}

// buildSort orders by the field, ties (and the default) by id ascending.
func buildSort(q docstore.Query) (bson.D, error) {
	if q.Sort == "" {
		return bson.D{{Key: fID, Value: 1}}, nil
	}
	f, err := fieldPath(q.Sort)
	if err != nil {
		return nil, err
	}
	dir := 1
	if q.Desc {
		dir = -1
	}
	return bson.D{{Key: f, Value: dir}, {Key: fID, Value: 1}}, nil
}
