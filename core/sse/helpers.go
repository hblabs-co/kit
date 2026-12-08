package sse

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/hblabs-co/kit/core/constants"
)

// QueryToken copies ?access_token= into "Authorization: Bearer" when the
// request has no Authorization header. EventSource clients cannot set
// headers, so they pass the token in the query. Wrap it around the
// authentication middleware of the stream route only.
func QueryToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(constants.HeaderAuthorization) == "" {
			if tok := r.URL.Query().Get("access_token"); tok != "" {
				r.Header.Set(constants.HeaderAuthorization, "Bearer "+tok)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// DropKeys removes the named top-level keys from a JSON object. Input that
// has none of them, or that is not a JSON object, is returned as it is.
// It is meant as a last line of defence before a document reaches a stream.
func DropKeys(data []byte, keys ...string) []byte {
	found := false
	for _, k := range keys {
		if bytes.Contains(data, []byte(`"`+k+`"`)) {
			found = true
			break
		}
	}
	if !found {
		return data
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil {
		return data
	}
	for _, k := range keys {
		delete(obj, k)
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return data
	}
	return out
}
