package jsonapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hblabs-co/kit/core/docstore"
)

func TestErrorEnvelope(t *testing.T) {
	rec := httptest.NewRecorder()
	NotFound(rec, "org not found")
	if rec.Code != 404 {
		t.Fatalf("status %d", rec.Code)
	}
	var got map[string]map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["error"]["code"] != "not_found" || got["error"]["message"] != "org not found" {
		t.Fatalf("envelope %v", got)
	}
}

func TestStoreError(t *testing.T) {
	for err, want := range map[error]int{
		docstore.ErrNotFound: 404, docstore.ErrExists: 409, docstore.ErrConflict: 409, errors.New("x"): 500,
	} {
		rec := httptest.NewRecorder()
		StoreError(rec, httptest.NewRequest("GET", "/", nil), "org", err)
		if rec.Code != want {
			t.Errorf("%v: got %d want %d", err, rec.Code, want)
		}
	}
}

func TestDecode(t *testing.T) {
	var dst struct {
		A string `json:"a"`
	}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"a":"x","unknown":1}`))
	if !Decode(rec, r, &dst, 0) || dst.A != "x" {
		t.Fatalf("decode failed: %s", rec.Body)
	}
	rec = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/", strings.NewReader(`{"a":`))
	if Decode(rec, r, &dst, 0) || rec.Code != 400 {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r = httptest.NewRequest("POST", "/", strings.NewReader(`{"a":"`+strings.Repeat("x", 100)+`"}`))
	if Decode(rec, r, &dst, 10) || rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("want 413, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	if !DecodeOptional(rec, httptest.NewRequest("POST", "/", nil), &dst, 0) {
		t.Fatal("empty body must be fine")
	}
}

func TestItemsNeverNull(t *testing.T) {
	rec := httptest.NewRecorder()
	Items[string](rec, nil)
	if strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("got %s", rec.Body)
	}
}

func TestPage(t *testing.T) {
	p, err := ParsePage(httptest.NewRequest("GET", "/?limit=999&before=b", nil))
	if err != nil || p.Limit != MaxLimit || p.Before != "b" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := ParsePage(httptest.NewRequest("GET", "/?limit=0", nil)); err == nil {
		t.Fatal("limit=0 must fail")
	}
	p, _ = ParsePage(httptest.NewRequest("GET", "/", nil))
	if p.Limit != DefaultLimit {
		t.Fatalf("default limit %d", p.Limit)
	}
	id := func(s string) string { return s }
	all := []string{"e", "d", "c", "b", "a"}
	if got := Paginate(all, id, Page{Limit: 2}); strings.Join(got, "") != "ed" {
		t.Fatalf("first page %v", got)
	}
	if got := Paginate(all, id, Page{Limit: 2, Before: "d"}); strings.Join(got, "") != "cb" {
		t.Fatalf("second page %v", got)
	}
	if got := Paginate(all, id, Page{Limit: 2, Before: "zz"}); len(got) != 0 {
		t.Fatalf("unknown cursor %v", got)
	}
}

func TestCSV(t *testing.T) {
	if got := CSV(" a, ,b,"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("%v", got)
	}
}
