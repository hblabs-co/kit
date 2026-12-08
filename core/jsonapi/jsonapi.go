// Package jsonapi is what the handlers of a JSON API share: a coded error
// envelope, body decoding with a size limit, list envelopes and cursor
// paging.
//
//	{"error": {"code": "not_found", "message": "org not found"}}
//	{"items": [...]}
//
// httpx.WriteError has a flat {"error": "msg"} shape; use this package when
// clients branch on a code.
package jsonapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/hblabs-co/kit/core/httpx"
	"github.com/hblabs-co/kit/core/log"

	"github.com/hblabs-co/kit/core/docstore"
)

// Error codes.
const (
	CodeBadRequest   = "bad_request"
	CodeUnauthorized = "unauthorized"
	CodeForbidden    = "forbidden"
	CodeNotFound     = "not_found"
	CodeConflict     = "conflict"
	CodeUnavailable  = "unavailable"
	CodeInternal     = "internal"
)

// DefaultBodyLimit applies to every JSON body unless a handler asks for more.
const DefaultBodyLimit = 1 << 20

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type envelope struct {
	Error errorBody `json:"error"`
}

// JSON writes v with the given status.
func JSON(w http.ResponseWriter, status int, v any) { httpx.WriteJSON(w, status, v) }

// Error writes {"error": {"code", "message"}}.
func Error(w http.ResponseWriter, status int, code, message string) {
	httpx.WriteJSON(w, status, envelope{Error: errorBody{Code: code, Message: message}})
}

func BadRequest(w http.ResponseWriter, msg string) {
	Error(w, http.StatusBadRequest, CodeBadRequest, msg)
}
func Unauthorized(w http.ResponseWriter, msg string) {
	Error(w, http.StatusUnauthorized, CodeUnauthorized, msg)
}
func Forbidden(w http.ResponseWriter, msg string) {
	Error(w, http.StatusForbidden, CodeForbidden, msg)
}
func NotFound(w http.ResponseWriter, msg string) { Error(w, http.StatusNotFound, CodeNotFound, msg) }
func Conflict(w http.ResponseWriter, msg string) { Error(w, http.StatusConflict, CodeConflict, msg) }
func Unavailable(w http.ResponseWriter, msg string) {
	Error(w, http.StatusServiceUnavailable, CodeUnavailable, msg)
}

// Internal logs err with the request's logger and answers 500 without
// leaking it.
func Internal(w http.ResponseWriter, r *http.Request, err error) {
	log.WithContext(r.Context()).Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	Error(w, http.StatusInternalServerError, CodeInternal, "internal error")
}

// StoreError maps a docstore error: not found -> 404, exists/conflict -> 409,
// anything else -> 500. what names the document ("org", "review").
func StoreError(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, docstore.ErrNotFound):
		NotFound(w, what+" not found")
	case errors.Is(err, docstore.ErrExists):
		Conflict(w, what+" already exists")
	case errors.Is(err, docstore.ErrConflict):
		Conflict(w, what+" was changed concurrently, try again")
	default:
		Internal(w, r, err)
	}
}

// Decode reads a JSON body of at most max bytes (0 = DefaultBodyLimit) into
// dst. Unknown fields are ignored so that newer clients keep working. On
// failure it has already answered 400 and returns false.
func Decode(w http.ResponseWriter, r *http.Request, dst any, max int64) bool {
	if max <= 0 {
		max = DefaultBodyLimit
	}
	r.Body = http.MaxBytesReader(w, r.Body, max)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			Error(w, http.StatusRequestEntityTooLarge, CodeBadRequest, "request body too large")
			return false
		}
		BadRequest(w, "invalid JSON body")
		return false
	}
	return true
}

// DecodeOptional is Decode for bodies that may be absent.
func DecodeOptional(w http.ResponseWriter, r *http.Request, dst any, max int64) bool {
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return true
	}
	return Decode(w, r, dst, max)
}

type list[T any] struct {
	Items []T `json:"items"`
}

// Items writes {"items": [...]}; a nil slice becomes [].
func Items[T any](w http.ResponseWriter, items []T) {
	if items == nil {
		items = []T{}
	}
	JSON(w, http.StatusOK, list[T]{Items: items})
}

// Page is the `limit` / `before` pair every list accepts.
type Page struct {
	Limit  int
	Before string
}

const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// ParsePage reads limit (default 50, max 200) and before.
func ParsePage(r *http.Request) (Page, error) { return ParsePageWith(r, DefaultLimit, MaxLimit) }

func ParsePageWith(r *http.Request, def, max int) (Page, error) {
	p := Page{Limit: def, Before: strings.TrimSpace(r.URL.Query().Get("before"))}
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return p, errors.New("limit must be a positive number")
		}
		p.Limit = min(n, max)
	}
	return p, nil
}

// Paginate cuts an already sorted slice: it starts after the item whose id
// is p.Before (an unknown id yields an empty page) and keeps p.Limit items.
func Paginate[T any](items []T, id func(T) string, p Page) []T {
	if p.Before != "" {
		at := -1
		for i, it := range items {
			if id(it) == p.Before {
				at = i
				break
			}
		}
		if at < 0 {
			return nil
		}
		items = items[at+1:]
	}
	if p.Limit > 0 && len(items) > p.Limit {
		items = items[:p.Limit]
	}
	return items
}

// CSV splits a comma separated query value, dropping blanks.
func CSV(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
