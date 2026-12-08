package jsonapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hblabs-co/kit/core/docstore"
)

func body(t *testing.T, rec *httptest.ResponseRecorder) (code, msg string) {
	t.Helper()
	var e struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("not an envelope: %q", rec.Body.String())
	}
	return e.Error.Code, e.Error.Message
}

func TestRoutes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/things", func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, List[string](nil)) })
	h := Routes(mux)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/things", nil))
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("known route: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/nope", nil))
	if code, _ := body(t, rec); rec.Code != 404 || code != CodeNotFound {
		t.Fatalf("unknown route: %d %s", rec.Code, code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("DELETE", "/v1/things", nil))
	if code, _ := body(t, rec); rec.Code != 405 || code != CodeMethodNotAllowed || !strings.Contains(rec.Header().Get("Allow"), "GET") {
		t.Fatalf("wrong method: %d %s Allow=%q", rec.Code, code, rec.Header().Get("Allow"))
	}
}

type pinger struct{ err error }

func (p pinger) Ping(context.Context) error { return p.err }

func TestHealthAndReady(t *testing.T) {
	rec := httptest.NewRecorder()
	Health().ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("health: %d %q", rec.Code, rec.Body.String())
	}
	draining := false
	opts := ReadyOptions{Draining: func() bool { return draining }}
	ready := func(checks ...Check) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		Ready(opts, checks...).ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
		return rec
	}
	if rec := ready(Check{"store", pinger{}}, Check{"bus", nil}); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ready"`) {
		t.Fatalf("ready: %d %q", rec.Code, rec.Body.String())
	}
	rec = ready(Check{"store", pinger{}}, Check{"bus", pinger{errors.New("dial tcp 10.0.0.1: refused")}})
	if code, msg := body(t, rec); rec.Code != 503 || code != CodeUnavailable || msg != "bus is not reachable" {
		t.Fatalf("failed ping: %d %s %q", rec.Code, code, msg)
	}
	draining = true
	if _, msg := body(t, ready()); msg != "draining" {
		t.Fatalf("draining: %q", msg)
	}
}

func TestHandlerAndErrors(t *testing.T) {
	serve := func(err error) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		Handler(func(http.ResponseWriter, *http.Request) error { return err }).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		return rec
	}
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{BadRequestf("bad %d", 1), 400, CodeBadRequest},
		{Unauthorizedf("x"), 401, CodeUnauthorized},
		{Forbiddenf("x"), 403, CodeForbidden},
		{NotFoundf("x"), 404, CodeNotFound},
		{Conflictf("x"), 409, CodeConflict},
		{Unavailablef("x"), 503, CodeUnavailable},
		{docstore.ErrNotFound, 404, CodeNotFound},
		{errors.New("secret detail"), 500, CodeInternal},
	} {
		rec := serve(c.err)
		code, msg := body(t, rec)
		if rec.Code != c.status || code != c.code || strings.Contains(msg, "secret") {
			t.Errorf("%v: %d %s %q", c.err, rec.Code, code, msg)
		}
	}
	if rec := serve(nil); rec.Body.Len() != 0 {
		t.Fatal("nil error wrote a body")
	}
}

func TestReadBodyAndLimit(t *testing.T) {
	var dst struct{ N int }
	read := func(b string, max int64) error {
		r := httptest.NewRequest("POST", "/", strings.NewReader(b))
		return ReadBody(httptest.NewRecorder(), r, &dst, max)
	}
	if err := read(`{"n":3,"extra":true}`, 0); err != nil || dst.N != 3 {
		t.Fatalf("valid body: %v %+v", err, dst)
	}
	if err := read("", 0); err != nil || dst.N != 3 {
		t.Fatalf("empty body must leave dst alone: %v %+v", err, dst)
	}
	var he *HTTPError
	if err := read("{", 0); !errors.As(err, &he) || he.Status != 400 {
		t.Fatalf("invalid JSON: %v", err)
	}
	if err := read(`{"n":123456}`, 4); !errors.As(err, &he) || he.Status != 413 {
		t.Fatalf("too large: %v", err)
	}
	for q, want := range map[string]int{"": 50, "?limit=7": 7, "?limit=0": 50, "?limit=x": 50, "?limit=999": 200} {
		if got := Limit(httptest.NewRequest("GET", "/"+q, nil), 50, 200); got != want {
			t.Errorf("Limit(%q) = %d, want %d", q, got, want)
		}
	}
}
