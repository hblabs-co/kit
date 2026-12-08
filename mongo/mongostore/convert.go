package mongostore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// toBSON converts a JSON object into an ordered BSON document so that Mongo
// can filter and sort on its fields. Key order is kept. Numbers without a
// fraction or exponent become int64 (exact up to 2^63), all others double.
// Extended JSON is deliberately not interpreted: {"$date": ...} inside a
// payload stays a plain sub-document.
func toBSON(raw []byte) (bson.D, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, fmt.Errorf("mongostore: %w", err)
	}
	d, ok := v.(bson.D)
	if !ok {
		return nil, errors.New("mongostore: a document must be a JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("mongostore: trailing data after the document")
	}
	return d, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			d := bson.D{}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := k.(string)
				if strings.IndexByte(key, 0) >= 0 {
					return nil, errors.New("field names must not contain a NUL byte")
				}
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				d = append(d, bson.E{Key: key, Value: v})
			}
			_, err := dec.Token() // '}'
			return d, err
		case '[':
			a := bson.A{}
			for dec.More() {
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
			_, err := dec.Token() // ']'
			return a, err
		}
		return nil, fmt.Errorf("unexpected %q", t)
	case json.Number:
		s := t.String()
		if !strings.ContainsAny(s, ".eE") {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return i, nil
			}
		}
		return t.Float64()
	default: // string, bool, nil
		return t, nil
	}
}

// toJSON is the inverse of toBSON for a stored document.
func toJSON(doc bson.Raw) ([]byte, error) {
	return appendDocument(make([]byte, 0, len(doc)+len(doc)/4), doc)
}

func appendDocument(buf []byte, doc bson.Raw) ([]byte, error) {
	elems, err := doc.Elements()
	if err != nil {
		return nil, err
	}
	buf = append(buf, '{')
	for i, el := range elems {
		if i > 0 {
			buf = append(buf, ',')
		}
		key, err := el.KeyErr()
		if err != nil {
			return nil, err
		}
		buf = appendString(buf, key)
		buf = append(buf, ':')
		if buf, err = appendValue(buf, el.Value()); err != nil {
			return nil, err
		}
	}
	return append(buf, '}'), nil
}

func appendValue(buf []byte, v bson.RawValue) ([]byte, error) {
	switch v.Type {
	case bson.TypeString:
		return appendString(buf, v.StringValue()), nil
	case bson.TypeInt64:
		return strconv.AppendInt(buf, v.Int64(), 10), nil
	case bson.TypeInt32:
		return strconv.AppendInt(buf, int64(v.Int32()), 10), nil
	case bson.TypeDouble:
		b, err := json.Marshal(v.Double())
		if err != nil {
			return nil, err
		}
		return append(buf, b...), nil
	case bson.TypeBoolean:
		return strconv.AppendBool(buf, v.Boolean()), nil
	case bson.TypeNull, bson.TypeUndefined:
		return append(buf, "null"...), nil
	case bson.TypeEmbeddedDocument:
		return appendDocument(buf, v.Document())
	case bson.TypeArray:
		vals, err := v.Array().Values()
		if err != nil {
			return nil, err
		}
		buf = append(buf, '[')
		for i, x := range vals {
			if i > 0 {
				buf = append(buf, ',')
			}
			if buf, err = appendValue(buf, x); err != nil {
				return nil, err
			}
		}
		return append(buf, ']'), nil
	}
	return nil, fmt.Errorf("mongostore: stored document holds a %s value, which has no JSON form here", v.Type)
}

func appendString(buf []byte, s string) []byte {
	b, _ := json.Marshal(s) // cannot fail for a string
	return append(buf, b...)
}
