package jsonapi

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/hblabs-co/kit/core/docstore"
)

// HTTPError is an error that knows its answer: handlers written as
// func(w, r) error return it (see Handler) instead of writing the envelope
// themselves.
type HTTPError struct {
	Status  int
	Code    string
	Message string
}

func (e *HTTPError) Error() string { return e.Code + ": " + e.Message }

// Errorf builds an HTTPError with a formatted message.
func Errorf(status int, code, format string, a ...any) *HTTPError {
	return &HTTPError{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

func BadRequestf(format string, a ...any) error {
	return Errorf(http.StatusBadRequest, CodeBadRequest, format, a...)
}

func Unauthorizedf(format string, a ...any) error {
	return Errorf(http.StatusUnauthorized, CodeUnauthorized, format, a...)
}

func Forbiddenf(format string, a ...any) error {
	return Errorf(http.StatusForbidden, CodeForbidden, format, a...)
}

func NotFoundf(format string, a ...any) error {
	return Errorf(http.StatusNotFound, CodeNotFound, format, a...)
}

func Conflictf(format string, a ...any) error {
	return Errorf(http.StatusConflict, CodeConflict, format, a...)
}

func Unavailablef(format string, a ...any) error {
	return Errorf(http.StatusServiceUnavailable, CodeUnavailable, format, a...)
}

// WriteErr answers with the envelope for err: an HTTPError as it says, a
// docstore.ErrNotFound as 404 "not found", anything else as a logged 500
// that does not leak the error.
func WriteErr(w http.ResponseWriter, r *http.Request, err error) {
	var he *HTTPError
	switch {
	case errors.As(err, &he):
		Error(w, he.Status, he.Code, he.Message)
	case errors.Is(err, docstore.ErrNotFound):
		NotFound(w, "not found")
	default:
		Internal(w, r, err)
	}
}

// Handler adapts a function that returns an error to http.Handler; the
// error is answered with WriteErr. The function must not have written a
// response when it returns an error.
func Handler(fn func(w http.ResponseWriter, r *http.Request) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			WriteErr(w, r, err)
		}
	})
}

// ReadBody is Decode for Handler functions: it returns the error instead of
// answering. An empty body leaves dst untouched. max <= 0 means
// DefaultBodyLimit.
func ReadBody(w http.ResponseWriter, r *http.Request, dst any, max int64) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	if max <= 0 {
		max = DefaultBodyLimit
	}
	b, err := readAll(http.MaxBytesReader(w, r.Body, max))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return Errorf(http.StatusRequestEntityTooLarge, CodeBadRequest, "request body too large")
		}
		return BadRequestf("unreadable request body")
	}
	if len(b) == 0 {
		return nil
	}
	if err := unmarshal(b, dst); err != nil {
		return BadRequestf("invalid JSON body")
	}
	return nil
}

// List wraps items in the list envelope {"items": [...]} for handlers that
// write the value themselves; nil becomes an empty array.
func List[T any](items []T) any {
	if items == nil {
		items = []T{}
	}
	return list[T]{Items: items}
}
