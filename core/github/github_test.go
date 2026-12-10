package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAPIBase(t *testing.T) {
	for host, want := range map[string]string{
		"github.com":           "https://api.github.com",
		"GitHub.com":           "https://api.github.com",
		"https://github.com/":  "https://api.github.com",
		"www.github.com":       "https://api.github.com",
		"":                     "https://api.github.com",
		"acme.ghe.com":         "https://api.acme.ghe.com",
		"https://Acme.ghe.com": "https://api.acme.ghe.com",
		"api.acme.ghe.com":     "https://api.acme.ghe.com",
		"github.example.test":  "https://github.example.test/api/v3",
		"git.corp.test:8443":   "https://git.corp.test:8443/api/v3",
		"notghe.com":           "https://notghe.com/api/v3",
	} {
		if got := APIBase(host); got != want {
			t.Errorf("APIBase(%q)=%q want %q", host, got, want)
		}
	}
}

func TestValidHost(t *testing.T) {
	for host, want := range map[string]bool{
		"github.com": true, "acme.ghe.com": true, "git.corp.test:8443": true,
		"localhost": false, "a b.com": false, "evil.com/path": false, "user@evil.com": false, "": false,
	} {
		if got := ValidHost(host); got != want {
			t.Errorf("ValidHost(%q)=%v want %v", host, got, want)
		}
	}
}

const goodToken = "test-token"

// fake is a small GitHub API: one repo acme/app with PR 7.
type fake struct {
	srv       *httptest.Server
	files     int
	hosts     []string // hosts the client asked a base URL for
	comments  []string
	reviews   []map[string]string
	pages     []string
	dismissed []string
	repos     int // how many repositories /user/repos lists
}

func newFake(t *testing.T, files int) (*fake, *Client) {
	f := &fake{files: files}
	mux := http.NewServeMux()
	authed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+goodToken {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
				return
			}
			if r.Header.Get("X-GitHub-Api-Version") == "" || !strings.Contains(r.Header.Get("Accept"), "github") {
				w.WriteHeader(400)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /user", authed(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		w.Header().Set("GitHub-Authentication-Token-Expiration", "2027-03-01 10:00:00 UTC")
		_, _ = w.Write([]byte(`{"id": 5, "login": "reviewer"}`))
	}))
	mux.HandleFunc("GET /user/repos", authed(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("sort") != "pushed" || q.Get("direction") != "desc" {
			w.WriteHeader(400)
			return
		}
		page, _ := strconv.Atoi(q.Get("page"))
		per, _ := strconv.Atoi(q.Get("per_page"))
		out := []map[string]any{}
		for i := (page - 1) * per; i < page*per && i < f.repos; i++ {
			out = append(out, map[string]any{
				"name": fmt.Sprintf("repo%03d", i), "owner": map[string]string{"login": "acme"},
				"private": i%2 == 0, "archived": i == 1, "pushed_at": "2026-05-01T10:00:00Z",
			})
		}
		if page == 2 && f.repos > per { // pushed between two pages: listed again
			out = append(out, map[string]any{"name": "repo000", "owner": map[string]string{"login": "Acme"}})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	mux.HandleFunc("GET /repos/acme/app/pulls/7", authed(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"number": 7, "title": "Add a thing", "state": "open", "draft": true, "html_url": "https://git.example.test/acme/app/pull/7",
			"labels": []map[string]string{{"name": "🤖 review:ai"}, {"name": "backend"}},
			"user":   map[string]string{"login": "author"}, "head": map[string]string{"sha": "abc123"}, "base": map[string]string{"ref": "main"},
		})
	}))
	mux.HandleFunc("GET /repos/acme/app/pulls/7/files", authed(func(w http.ResponseWriter, r *http.Request) {
		f.pages = append(f.pages, r.URL.Query().Get("page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		var out []map[string]string
		for i := (page - 1) * per; i < page*per && i < f.files; i++ {
			out = append(out, map[string]string{"filename": fmt.Sprintf("src/file%04d.go", i)})
		}
		if out == nil {
			out = []map[string]string{}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	mux.HandleFunc("POST /repos/acme/app/issues/7/comments", authed(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.comments = append(f.comments, in["body"])
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"html_url":"https://git.example.test/acme/app/pull/7#issuecomment-1"}`))
	}))
	mux.HandleFunc("POST /repos/acme/app/pulls/7/reviews", authed(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["event"] == EventApprove && in["body"] == "own" {
			w.WriteHeader(422)
			_, _ = w.Write([]byte(`{"message":"Unprocessable Entity","errors":["Can not approve your own pull request"]}`))
			return
		}
		f.reviews = append(f.reviews, in)
		_, _ = w.Write([]byte(`{"html_url":"https://git.example.test/acme/app/pull/7#pullrequestreview-1"}`))
	}))
	mux.HandleFunc("PUT /repos/acme/app/pulls/7/reviews/{id}/dismissals", authed(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if r.PathValue("id") != "12" {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
			return
		}
		f.dismissed = append(f.dismissed, in["event"]+": "+in["message"])
		_, _ = w.Write([]byte(`{"id":12,"state":"DISMISSED"}`))
	}))
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	c := &Client{HTTP: f.srv.Client(), BaseURL: func(host string) string {
		f.hosts = append(f.hosts, host)
		return f.srv.URL
	}}
	return f, c
}

func TestUser(t *testing.T) {
	_, c := newFake(t, 0)
	acc, err := c.User(context.Background(), "git.example.test", goodToken)
	if err != nil {
		t.Fatal(err)
	}
	if acc.ID != 5 || acc.Login != "reviewer" || len(acc.Scopes) != 2 || acc.Scopes[1] != "read:org" {
		t.Fatalf("%+v", acc)
	}
	if !acc.ExpiresAt.Equal(time.Date(2027, 3, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("expiry %v", acc.ExpiresAt)
	}
	_, err = c.User(context.Background(), "git.example.test", "wrong-token-value")
	if StatusOf(err) != 401 {
		t.Fatalf("want 401, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong-token-value") {
		t.Fatal("token in error")
	}
	if _, err := c.User(context.Background(), "git.example.test", ""); err == nil {
		t.Fatal("empty token accepted")
	}
}

func TestParseExpiry(t *testing.T) {
	if parseExpiry("2027-03-01 06:00:00 -0400").Hour() != 10 {
		t.Fatal("numeric zone")
	}
	if !parseExpiry("").IsZero() || !parseExpiry("never").IsZero() {
		t.Fatal("empty must be zero")
	}
}

func TestPullRequestAndFiles(t *testing.T) {
	f, c := newFake(t, 250)
	ctx := context.Background()
	pr, err := c.PullRequest(ctx, "h.test", goodToken, "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if pr.HeadSHA != "abc123" || pr.BaseRef != "main" || pr.Title != "Add a thing" || pr.Author != "author" || pr.State != "open" {
		t.Fatalf("%+v", pr)
	}
	if !pr.Draft || len(pr.Labels) != 2 || pr.Labels[0] != "🤖 review:ai" || pr.Labels[1] != "backend" {
		t.Fatalf("draft and labels: %+v", pr)
	}
	files, err := c.ChangedFiles(ctx, "h.test", goodToken, "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 250 || files[0] != "src/file0000.go" || files[249] != "src/file0249.go" {
		t.Fatalf("%d files", len(files))
	}
	if strings.Join(f.pages, ",") != "1,2,3" {
		t.Fatalf("pages %v", f.pages)
	}
	if _, err := c.PullRequest(ctx, "h.test", goodToken, "acme", "app", 8); StatusOf(err) != 404 {
		t.Fatalf("missing PR: %v", err)
	}
}

func TestChangedFilesCap(t *testing.T) {
	f, c := newFake(t, 3500)
	files, err := c.ChangedFiles(context.Background(), "h.test", goodToken, "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != MaxFiles {
		t.Fatalf("%d files, want cap %d", len(files), MaxFiles)
	}
	if len(f.pages) != 30 {
		t.Fatalf("%d requests, want 30", len(f.pages))
	}
}

func TestExactPageBoundary(t *testing.T) {
	f, c := newFake(t, 200)
	files, _ := c.ChangedFiles(context.Background(), "h.test", goodToken, "acme", "app", 7)
	if len(files) != 200 || len(f.pages) != 3 {
		t.Fatalf("%d files, %d requests", len(files), len(f.pages))
	}
}

func TestCommentAndReview(t *testing.T) {
	f, c := newFake(t, 0)
	ctx := context.Background()
	u, err := c.Comment(ctx, "h.test", goodToken, "acme", "app", 7, "hello")
	if err != nil || !strings.HasSuffix(u, "#issuecomment-1") || f.comments[0] != "hello" {
		t.Fatalf("%q %v %v", u, err, f.comments)
	}
	u, err = c.Review(ctx, "h.test", goodToken, "acme", "app", 7, EventApprove, "lgtm", "abc123")
	if err != nil || !strings.HasSuffix(u, "#pullrequestreview-1") {
		t.Fatalf("%q %v", u, err)
	}
	if f.reviews[0]["event"] != "APPROVE" || f.reviews[0]["commit_id"] != "abc123" || f.reviews[0]["body"] != "lgtm" {
		t.Fatalf("%v", f.reviews[0])
	}
	if _, err := c.Review(ctx, "h.test", goodToken, "acme", "app", 7, EventRequestChanges, "fix", ""); err != nil {
		t.Fatal(err)
	}
	if _, has := f.reviews[1]["commit_id"]; has {
		t.Fatal("empty commit id sent")
	}
	if _, err := c.Review(ctx, "h.test", goodToken, "acme", "app", 7, "MERGE", "x", ""); err == nil {
		t.Fatal("unknown event accepted")
	}
	_, err = c.Review(ctx, "h.test", goodToken, "acme", "app", 7, EventApprove, "own", "")
	var ge *Error
	if !errors.As(err, &ge) || ge.Status != 422 || !strings.Contains(ge.Message, "own pull request") {
		t.Fatalf("%v", err)
	}
}

func TestErrorPermanent(t *testing.T) {
	for _, c := range []struct {
		e    Error
		want bool
	}{
		{Error{Status: 401}, true}, {Error{Status: 403}, true}, {Error{Status: 404}, true}, {Error{Status: 422}, true},
		{Error{Status: 403, RateLimited: true}, false}, {Error{Status: 429, RateLimited: true}, false},
		{Error{Status: 500}, false}, {Error{Status: 502}, false},
	} {
		if got := c.e.Permanent(); got != c.want {
			t.Errorf("%+v: %v", c.e, got)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(403)
	}))
	defer srv.Close()
	c := &Client{BaseURL: func(string) string { return srv.URL }}
	_, err := c.User(context.Background(), "h.test", "t")
	var ge *Error
	if !errors.As(err, &ge) || !ge.RateLimited || ge.Permanent() {
		t.Fatalf("%v", err)
	}
}

func TestRepoPathEscapes(t *testing.T) {
	if got := repoPath("a/b", "c?d"); got != "/repos/a%2Fb/c%3Fd" {
		t.Fatal(got)
	}
}

func TestDefaultBaseIsNotUsedInTests(t *testing.T) {
	// A client without BaseURL would call the real API: make sure the
	// zero-value path only builds the URL and fails on a closed transport.
	c := &Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://api.acme.ghe.com/user" {
			t.Errorf("url %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":1,"login":"x"}`))}, nil
	})}}
	if _, err := c.User(context.Background(), "acme.ghe.com", "t"); err != nil {
		t.Fatal(err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUserAgent(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("User-Agent"))
		_, _ = w.Write([]byte(`{"id":1,"login":"x"}`))
	}))
	defer srv.Close()
	base := func(string) string { return srv.URL }
	for _, c := range []*Client{
		{BaseURL: base},
		New(WithBaseURL(base), WithHTTPClient(nil), nil),
		New(WithBaseURL(base), WithUserAgent("")),
		New(WithBaseURL(base), WithUserAgent("orders-service"), WithHTTPClient(srv.Client())),
	} {
		if _, err := c.User(context.Background(), "h.test", "t"); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{DefaultUserAgent, DefaultUserAgent, DefaultUserAgent, "orders-service"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("user agents %v, want %v", got, want)
	}
	if c := New(); c.HTTP == nil || c.HTTP.Timeout != DefaultTimeout {
		t.Fatal("New must set a timeout")
	}
}

func TestTruncate(t *testing.T) {
	for _, c := range []struct {
		in   string
		max  int
		want string
	}{
		{"abc", 5, "abc"}, {"abc", 3, "abc"}, {"abcd", 3, "abc"}, {"", 0, ""},
		{"a\u00e9", 2, "a"},         // 2-byte character cut in the middle
		{"a\u20acb", 3, "a"},        // 3-byte character
		{"a\U0001F600", 4, "a"},     // 4-byte character
		{"a\u00e9", 3, "a\u00e9"},   // fits exactly
		{"\u00e9", 1, ""},           // nothing fits
		{"ab\xff\xfe", 3, "ab\xff"}, // invalid bytes do not loop or panic
	} {
		if got := truncate(c.in, c.max); got != c.want {
			t.Errorf("truncate(%q, %d)=%q want %q", c.in, c.max, got, c.want)
		}
	}
}

func TestErrorMessageIsCutOnACharacterBoundary(t *testing.T) {
	// 499 ASCII bytes, then 2-byte characters: byte 500 is inside one.
	long := strings.Repeat("a", 499) + strings.Repeat("\u00e9", 50)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": long})
	}))
	defer srv.Close()
	c := &Client{BaseURL: func(string) string { return srv.URL }}
	_, err := c.User(context.Background(), "h.test", "t")
	var ge *Error
	if !errors.As(err, &ge) {
		t.Fatalf("%v", err)
	}
	if !utf8.ValidString(ge.Message) || len(ge.Message) != 499 {
		t.Fatalf("message of %d bytes, valid=%v", len(ge.Message), utf8.ValidString(ge.Message))
	}
}

func TestRateLimitedByRetryAfter(t *testing.T) {
	status := 403
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if status == 403 {
			w.Header().Set("Retry-After", "60")
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	c := &Client{BaseURL: func(string) string { return srv.URL }}
	for _, st := range []int{403, 429} {
		status = st
		_, err := c.User(context.Background(), "h.test", "t")
		var ge *Error
		if !errors.As(err, &ge) || ge.Status != st || !ge.RateLimited || ge.Permanent() {
			t.Fatalf("%d: %v", st, err)
		}
	}
}

func TestRepositories(t *testing.T) {
	f, c := newFake(t, 0)
	f.repos = 3
	got, err := c.Repositories(context.Background(), "github.com", goodToken, 0)
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
	if got[0].FullName() != "acme/repo000" || !got[0].Private || got[0].Archived || got[0].PushedAt.IsZero() || !got[1].Archived || got[1].Private {
		t.Fatalf("%+v", got[:2])
	}

	// Paged, and a repository listed twice counts once.
	f.repos = 150
	got, err = c.Repositories(context.Background(), "github.com", goodToken, 0)
	if err != nil || len(got) != 150 {
		t.Fatalf("%v, %d repositories", err, len(got))
	}
	// The limit stops the paging.
	f.repos = 500
	if got, err = c.Repositories(context.Background(), "github.com", goodToken, 120); err != nil || len(got) != 120 {
		t.Fatalf("%v, %d repositories, want 120", err, len(got))
	}
	if got, err = c.Repositories(context.Background(), "github.com", goodToken, 9999); err != nil || len(got) != MaxRepositories {
		t.Fatalf("%v, %d repositories, want the cap", err, len(got))
	}
	// A refused token is an error with its status.
	if _, err = c.Repositories(context.Background(), "github.com", "wrong", 0); StatusOf(err) != 401 {
		t.Fatalf("err %v, want 401", err)
	}
}

func TestDismissReview(t *testing.T) {
	f, c := newFake(t, 0)
	ctx := context.Background()
	id, ok := ReviewID("https://git.example.test/acme/app/pull/7#pullrequestreview-12")
	if !ok || id != 12 {
		t.Fatalf("review id = %d, %v", id, ok)
	}
	for _, bad := range []string{"", "https://git.example.test/acme/app/pull/7", "x#pullrequestreview-", "x#pullrequestreview-abc", "x#issuecomment-3"} {
		if _, ok := ReviewID(bad); ok {
			t.Fatalf("%q has no review id", bad)
		}
	}
	if err := c.DismissReview(ctx, "h.test", goodToken, "acme", "app", 7, id, "the tier changed"); err != nil {
		t.Fatal(err)
	}
	if len(f.dismissed) != 1 || f.dismissed[0] != "DISMISS: the tier changed" {
		t.Fatalf("dismissed = %v", f.dismissed)
	}
	var ge *Error
	if err := c.DismissReview(ctx, "h.test", goodToken, "acme", "app", 7, 13, "no"); !errors.As(err, &ge) || ge.Status != 403 {
		t.Fatalf("refused dismissal = %v", err)
	}
	if err := c.DismissReview(ctx, "h.test", goodToken, "acme", "app", 7, 0, "no"); err == nil {
		t.Fatal("a dismissal without a review id went out")
	}
}
