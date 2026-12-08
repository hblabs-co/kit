package docstore

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
)

// Match reports whether a decoded JSON document satisfies every condition.
// Drivers that filter in process (memstore, filestore) share it so that they
// agree on the semantics; mongostore must behave the same (see storetest).
func Match(doc map[string]any, conds []Cond) bool {
	for _, c := range conds {
		if !matchOne(doc[c.Field], c) {
			return false
		}
	}
	return true
}

func matchOne(got any, c Cond) bool {
	switch c.Op {
	case Eq, "":
		return compare(got, c.Value) == 0
	case Ne:
		return compare(got, c.Value) != 0
	case Lt:
		return compare(got, c.Value) < 0
	case Lte:
		return compare(got, c.Value) <= 0
	case Gt:
		return compare(got, c.Value) > 0
	case Gte:
		return compare(got, c.Value) >= 0
	case In:
		rv := reflect.ValueOf(c.Value)
		if rv.Kind() != reflect.Slice {
			return false
		}
		for i := 0; i < rv.Len(); i++ {
			if compare(got, rv.Index(i).Interface()) == 0 {
				return true
			}
		}
		return false
	}
	return false
}

// Normalize turns a filter value into its JSON form (string, float64, bool),
// so typed strings (a named string type) and Time compare like stored data.
func Normalize(v any) any {
	switch x := v.(type) {
	case nil, string, bool, float64:
		return x
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return fmt.Sprint(v)
	}
	return out
}

// compare orders two JSON scalars. A missing value (nil) equals the zero
// value of the other side's type. Different types order by type name.
func compare(a, b any) int {
	a, b = Normalize(a), Normalize(b)
	if a == nil {
		a = zeroLike(b)
	}
	if b == nil {
		b = zeroLike(a)
	}
	switch x := a.(type) {
	case string:
		if y, ok := b.(string); ok {
			switch {
			case x < y:
				return -1
			case x > y:
				return 1
			}
			return 0
		}
	case float64:
		if y, ok := b.(float64); ok {
			switch {
			case x < y:
				return -1
			case x > y:
				return 1
			}
			return 0
		}
	case bool:
		if y, ok := b.(bool); ok {
			switch {
			case x == y:
				return 0
			case !x:
				return -1
			}
			return 1
		}
	case nil:
		if b == nil {
			return 0
		}
	}
	ta, tb := fmt.Sprintf("%T", a), fmt.Sprintf("%T", b)
	if ta < tb {
		return -1
	}
	return 1
}

func zeroLike(v any) any {
	switch v.(type) {
	case string:
		return ""
	case float64:
		return float64(0)
	case bool:
		return false
	}
	return nil
}

// Row is one decoded document during in-process querying.
type Row struct {
	ID  string
	Doc map[string]any
	Raw []byte
}

// Apply filters, sorts (ties broken by id, ascending) and pages rows.
func Apply(rows []Row, q Query) []Row {
	out := rows[:0:0]
	for _, r := range rows {
		if Match(r.Doc, q.Where) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		c := 0
		if q.Sort != "" {
			c = compare(out[i].Doc[q.Sort], out[j].Doc[q.Sort])
		}
		if c == 0 {
			if out[i].ID == out[j].ID {
				return false
			}
			// ties always ascend by id, also with Desc
			return out[i].ID < out[j].ID
		}
		if q.Desc {
			return c > 0
		}
		return c < 0
	})
	if q.Skip > 0 {
		if q.Skip >= len(out) {
			return nil
		}
		out = out[q.Skip:]
	}
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out
}

// DecodeRows fills out (pointer to a slice of structs) from rows.
func DecodeRows(rows []Row, out any) error {
	rv := reflect.ValueOf(out)
	if rv.Kind() != reflect.Pointer || rv.Elem().Kind() != reflect.Slice {
		return fmt.Errorf("store: List needs a pointer to a slice, got %T", out)
	}
	slice := reflect.MakeSlice(rv.Elem().Type(), 0, len(rows))
	for _, r := range rows {
		item := reflect.New(rv.Elem().Type().Elem())
		if err := json.Unmarshal(r.Raw, item.Interface()); err != nil {
			return fmt.Errorf("store: decode %s: %w", r.ID, err)
		}
		slice = reflect.Append(slice, item.Elem())
	}
	rv.Elem().Set(slice)
	return nil
}

// Reset zeroes the struct a pointer points at, before a re-read in Update.
func Reset(ptr any) error {
	rv := reflect.ValueOf(ptr)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("store: need a non-nil pointer, got %T", ptr)
	}
	rv.Elem().SetZero()
	return nil
}
