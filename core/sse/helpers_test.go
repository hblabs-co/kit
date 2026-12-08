package sse

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQueryToken(t *testing.T) {
	var got string
	h := QueryToken(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
	}))
	for _, c := range []struct {
		name, target, header, want string
	}{
		{"query only", "/s?access_token=abc", "", "Bearer abc"},
		{"header wins", "/s?access_token=abc", "Bearer xyz", "Bearer xyz"},
		{"neither", "/s", "", ""},
		{"empty query value", "/s?access_token=", "", ""},
		{"other parameters", "/s?org=a&access_token=a.b-c", "", "Bearer a.b-c"},
	} {
		r := httptest.NewRequest("GET", c.target, nil)
		if c.header != "" {
			r.Header.Set("Authorization", c.header)
		}
		got = "unset"
		h.ServeHTTP(httptest.NewRecorder(), r)
		if got != c.want {
			t.Errorf("%s: Authorization=%q want %q", c.name, got, c.want)
		}
	}
}

func TestDropKeys(t *testing.T) {
	for _, c := range []struct {
		name, in string
		keys     []string
		want     string
	}{
		{"untouched input keeps its bytes", `{"b": 1, "a": 2}`, []string{"x"}, `{"b": 1, "a": 2}`},
		{"no keys", `{"a":1}`, nil, `{"a":1}`},
		{"one key", `{"a":1,"secret":"s"}`, []string{"secret"}, `{"a":1}`},
		{"several keys", `{"a":1,"s1":"x","s2":{"y":1}}`, []string{"s1", "s2", "s3"}, `{"a":1}`},
		{"top level only", `{"a":{"secret":1}}`, []string{"secret"}, `{"a":{"secret":1}}`},
		{"name inside a value", `{"a":"\"secret\""}`, []string{"secret"}, `{"a":"\"secret\""}`},
		{"array", `[{"secret":1}]`, []string{"secret"}, `[{"secret":1}]`},
		{"not JSON", `secret "secret"`, []string{"secret"}, `secret "secret"`},
		{"empty", ``, []string{"secret"}, ``},
	} {
		if got := string(DropKeys([]byte(c.in), c.keys...)); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}
