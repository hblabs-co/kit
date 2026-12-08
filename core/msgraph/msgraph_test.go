package msgraph

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int, body string, header ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

func client(rt roundTrip, o Options) *Client {
	o.HTTP = &http.Client{Transport: rt}
	return New(o)
}

func TestDefaults(t *testing.T) {
	c := New(Options{})
	if c.BaseURL() != DefaultBaseURL || c.http == nil || c.maxBody != 4<<20 || c.maxErr != 500 {
		t.Fatalf("defaults %+v", c)
	}
	if err := c.Do(context.Background(), http.MethodGet, "/me", nil, nil); err == nil {
		t.Fatal("Do without a token source must fail")
	}
	if got := New(Options{BaseURL: "https://graph.example/beta/"}).BaseURL(); got != "https://graph.example/beta" {
		t.Fatalf("base %q", got)
	}
}

func TestURLSameHostOnly(t *testing.T) {
	c := New(Options{BaseURL: "https://graph.example/v1.0"})
	ok := map[string]string{
		"/me/chats?$top=5":                         "https://graph.example/v1.0/me/chats?$top=5",
		"https://graph.example/v1.0/chats?$skip=A": "https://graph.example/v1.0/chats?$skip=A",
	}
	for in, want := range ok {
		if got, err := c.URL(in); err != nil || got != want {
			t.Errorf("URL(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{
		"https://evil.example/v1.0/chats",
		"http://graph.example/v1.0/chats",
		"https://graph.example:8443/v1.0/chats",
		"https://graph.example@evil.example/v1.0/chats",
		"https://graph.example.evil.example/x",
	} {
		if got, err := c.URL(bad); err == nil {
			t.Errorf("URL(%q) accepted as %q", bad, got)
		}
	}
}

func TestForeignLinkNeverGetsTheToken(t *testing.T) {
	called := false
	c := client(func(*http.Request) (*http.Response, error) {
		called = true
		return answer(200, `{}`), nil
	}, Options{BaseURL: "https://graph.example/v1.0", Token: StaticToken("TOKEN")})
	if err := c.Do(context.Background(), http.MethodGet, "https://evil.example/steal", nil, nil); err == nil || called {
		t.Fatalf("err %v, called %v", err, called)
	}
}

func TestDoSendsJSONAndDecodes(t *testing.T) {
	c := client(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.String() != "https://graph.example/v1.0/subscriptions" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer TOKEN" || r.Header.Get("Accept") != "application/json" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("headers %v", r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		if string(b) != `{"resource":"/me/chats"}` {
			t.Errorf("body %s", b)
		}
		return answer(201, `{"id":"sub-1"}`), nil
	}, Options{BaseURL: "https://graph.example/v1.0", Token: StaticToken("TOKEN")})
	var out struct {
		ID string `json:"id"`
	}
	if err := c.Do(context.Background(), http.MethodPost, "/subscriptions", map[string]string{"resource": "/me/chats"}, &out); err != nil || out.ID != "sub-1" {
		t.Fatalf("out %+v err %v", out, err)
	}
}

func TestNoBodyNoContentTypeAndEmptyAnswer(t *testing.T) {
	c := client(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Content-Type") != "" || r.Body != nil {
			t.Errorf("a call without a body sent one: %v", r.Header)
		}
		return answer(204, ""), nil
	}, Options{})
	out := map[string]any{"kept": true}
	if err := c.DoWithToken(context.Background(), "T", http.MethodDelete, "/subscriptions/1", nil, &out); err != nil || out["kept"] != true {
		t.Fatalf("out %v err %v", out, err)
	}
}

func TestErrorBody(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	c := client(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1.0/throttled":
			return answer(429, `{"error":{"code":"TooManyRequests","message":"slow down"}}`, "Retry-After", "17"), nil
		case "/v1.0/dated":
			return answer(503, `oops`, "Retry-After", now.Add(time.Minute).Format(http.TimeFormat)), nil
		}
		return answer(404, strings.Repeat("x", 40)), nil
	}, Options{Now: func() time.Time { return now }, MaxErrorBody: 10})

	err := c.DoWithToken(context.Background(), "T", http.MethodGet, "/throttled", nil, nil)
	var ge *Error
	if !errors.As(err, &ge) || ge.Status != 429 || ge.Code != "TooManyRequests" || ge.Message != "slow down" || ge.RetryAfter != 17*time.Second {
		t.Fatalf("error %+v", ge)
	}
	if ge.Error() != "msgraph: 429 TooManyRequests: slow down" || Status(fmt.Errorf("wrapped: %w", err)) != 429 {
		t.Fatalf("text %q", ge.Error())
	}
	err = c.DoWithToken(context.Background(), "T", http.MethodGet, "/dated", nil, nil)
	if !errors.As(err, &ge) || ge.RetryAfter != time.Minute || ge.Code != "" || ge.Error() != "msgraph: 503" {
		t.Fatalf("error %+v", ge)
	}
	err = c.DoWithToken(context.Background(), "T", http.MethodGet, "/gone", nil, nil)
	if !errors.As(err, &ge) || ge.Body != "xxxxxxxxxx..." || ge.RetryAfter != 0 {
		t.Fatalf("error %+v", ge)
	}
	if Status(nil) != 0 || Status(errors.New("other")) != 0 {
		t.Fatal("Status of a foreign error")
	}
}

func TestRetryOnceOn401(t *testing.T) {
	var sent, asked []string
	status := map[string]int{"stale": 401, "fresh": 200}
	c := client(func(r *http.Request) (*http.Response, error) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		sent = append(sent, tok)
		return answer(status[tok], `{"error":{"code":"InvalidAuthenticationToken","message":"expired"}}`), nil
	}, Options{})
	src := func(_ context.Context, fresh bool) (string, error) {
		asked = append(asked, fmt.Sprint(fresh))
		if fresh {
			return "fresh", nil
		}
		return "stale", nil
	}
	if err := c.DoAs(context.Background(), src, http.MethodGet, "/me", nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sent, ",") != "stale,fresh" || strings.Join(asked, ",") != "false,true" {
		t.Fatalf("sent %v asked %v", sent, asked)
	}

	// A fresh token that is refused too: the 401 comes back, no third try.
	sent, status["fresh"] = nil, 401
	err := c.DoAs(context.Background(), src, http.MethodGet, "/me", nil, nil)
	if Status(err) != http.StatusUnauthorized || len(sent) != 2 {
		t.Fatalf("err %v after %d calls", err, len(sent))
	}

	// Other statuses are not retried.
	sent, status["stale"] = nil, 403
	if err := c.DoAs(context.Background(), src, http.MethodGet, "/me", nil, nil); Status(err) != 403 || len(sent) != 1 {
		t.Fatalf("err %v after %d calls", err, len(sent))
	}
}

func TestTokenSourceErrorsPassThrough(t *testing.T) {
	calls := 0
	c := client(func(*http.Request) (*http.Response, error) {
		calls++
		return answer(401, ``), nil
	}, Options{})
	errLogin := errors.New("login required")
	err := c.DoAs(context.Background(), func(context.Context, bool) (string, error) { return "", errLogin }, http.MethodGet, "/me", nil, nil)
	if err != errLogin || calls != 0 {
		t.Fatalf("err %v calls %d", err, calls)
	}
	err = c.DoAs(context.Background(), func(_ context.Context, fresh bool) (string, error) {
		if fresh {
			return "", errLogin
		}
		return "stale", nil
	}, http.MethodGet, "/me", nil, nil)
	if err != errLogin || calls != 1 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

func TestOversizedAndUndecodableResponses(t *testing.T) {
	c := client(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1.0/big" {
			return answer(200, strings.Repeat("x", 65)), nil
		}
		return answer(200, `not json`), nil
	}, Options{MaxBody: 64})
	var out map[string]any
	err := c.DoWithToken(context.Background(), "SECRET-TOKEN", http.MethodGet, "/big?$skiptoken=CURSOR", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "larger than 64 bytes") {
		t.Fatalf("err %v", err)
	}
	err2 := c.DoWithToken(context.Background(), "SECRET-TOKEN", http.MethodGet, "/bad?$skiptoken=CURSOR", nil, &out)
	if err2 == nil {
		t.Fatal("undecodable answer accepted")
	}
	for _, e := range []error{err, err2} {
		if strings.Contains(e.Error(), "CURSOR") || strings.Contains(e.Error(), "SECRET-TOKEN") {
			t.Fatalf("error leaks: %v", e)
		}
	}
}

func TestTransportErrorIsRedactedNetError(t *testing.T) {
	boom := errors.New("connection reset")
	c := client(func(*http.Request) (*http.Response, error) { return nil, boom }, Options{})
	err := c.DoWithToken(context.Background(), "SECRET-TOKEN", http.MethodGet, "/me/chats?$skiptoken=CURSOR", nil, nil)
	var ne net.Error
	if !errors.Is(err, boom) || !errors.As(err, &ne) || Status(err) != 0 {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), "CURSOR") || strings.Contains(err.Error(), "SECRET-TOKEN") || !strings.Contains(err.Error(), "/v1.0/me/chats") {
		t.Fatalf("error text %q", err)
	}
}

func TestPathEscape(t *testing.T) {
	if got := PathEscape("19:abc@thread.v2/x"); got != "19:abc@thread.v2%2Fx" {
		t.Fatalf("escaped %q", got)
	}
}

func TestBinaryAnswer(t *testing.T) {
	c := client(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Accept") != "*/*" {
			t.Errorf("Accept %q", r.Header.Get("Accept"))
		}
		return answer(200, "\xff\xd8\xff\x00"), nil
	}, Options{BaseURL: "https://graph.example/v1.0"})
	var photo []byte
	if err := c.DoWithToken(context.Background(), "tok", http.MethodGet, "/users/a/photo/$value", nil, &photo); err != nil {
		t.Fatal(err)
	}
	if len(photo) != 4 || photo[0] != 0xff {
		t.Fatalf("photo %v", photo)
	}
}
