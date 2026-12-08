package httpx

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBearerToken(t *testing.T) {
	for _, c := range []struct {
		header, want string
		ok           bool
	}{
		{"Bearer abc", "abc", true},
		{"bearer  abc ", "abc", true},
		{"Basic abc", "", false},
		{"Bearer", "", false},
		{"Bearer ", "", false},
		{"", "", false},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		if c.header != "" {
			r.Header.Set("Authorization", c.header)
		}
		got, ok := BearerToken(r)
		if got != c.want || ok != c.ok {
			t.Errorf("%q: got %q %v, want %q %v", c.header, got, ok, c.want, c.ok)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	SetBearer(r, "tok")
	if got, ok := BearerToken(r); !ok || got != "tok" {
		t.Fatalf("SetBearer round trip: %q %v", got, ok)
	}
}

func TestLimitBody(t *testing.T) {
	h := LimitBody(4, func(r *http.Request) int64 {
		if r.URL.Path == "/big" {
			return 16
		}
		return 0
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}
	}))
	for path, want := range map[string]int{"/": http.StatusRequestEntityTooLarge, "/big": http.StatusOK} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader("12345678")))
		if rec.Code != want {
			t.Errorf("%s: status %d, want %d", path, rec.Code, want)
		}
	}
}

func TestURLUnder(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://app.example/cb":           true,
		"https://APP.example/cb?x=1":       true,
		"https://app.example":              true,
		"https://app.example.evil.test/cb": false,
		"http://app.example/cb":            false,
		"https://user@app.example/cb":      false,
		"https://app.example/cb#frag":      false,
		"":                                 false,
		"::":                               false,
	} {
		if got := URLUnder("https://app.example", raw); got != want {
			t.Errorf("URLUnder(%q) = %v, want %v", raw, got, want)
		}
	}
	if !URLUnder("https://x.test/base/", "https://x.test/base/a") || URLUnder("https://x.test/base", "https://x.test/basement") {
		t.Error("path prefix must respect segment boundaries")
	}
}

func TestRedirectWith(t *testing.T) {
	rec := httptest.NewRecorder()
	if !RedirectWith(rec, httptest.NewRequest("GET", "/", nil), "app://cb?keep=1", "code", "a b") {
		t.Fatal("refused a valid target")
	}
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusFound || loc != "app://cb?code=a+b&keep=1" {
		t.Fatalf("status %d, Location %q", rec.Code, loc)
	}
	rec = httptest.NewRecorder()
	if RedirectWith(rec, httptest.NewRequest("GET", "/", nil), "%zz", "k", "v") || rec.Header().Get("Location") != "" {
		t.Fatal("redirected to something that is not a URL")
	}
}

func TestDoJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(`{"n":7}`))
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"slow down"}`))
		}
	}))
	defer srv.Close()
	get := func(path string, out any) error {
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer secret-token")
		return DoJSON(srv.Client(), req, out, 0)
	}
	var out struct{ N int }
	if err := get("/ok", &out); err != nil || out.N != 7 {
		t.Fatalf("ok: %v %+v", err, out)
	}
	if err := get("/empty", &out); err != nil {
		t.Fatalf("empty: %v", err)
	}
	err := get("/limited", &out)
	var se *StatusError
	if !errors.As(err, &se) || se.Status != 429 || se.Header.Get("Retry-After") != "3" || !strings.Contains(string(se.Body), "slow down") {
		t.Fatalf("limited: %v", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "slow down") {
		t.Fatalf("error text leaks: %q", err)
	}
}
