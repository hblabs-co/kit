package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGraphQLURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.github.com":          "https://api.github.com/graphql",
		"https://api.acme.ghe.com":        "https://api.acme.ghe.com/graphql",
		"https://git.example.test/api/v3": "https://git.example.test/api/graphql",
	} {
		if got := graphqlURL(in); got != want {
			t.Errorf("graphqlURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func searchServer(t *testing.T, answer string, seen *map[string]any) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, `{"message":"bad request"}`, http.StatusBadRequest)
			return
		}
		if seen != nil {
			_ = json.NewDecoder(r.Body).Decode(seen)
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return New(WithHTTPClient(srv.Client()), WithBaseURL(func(string) string { return srv.URL }))
}

func TestSearchPullRequests(t *testing.T) {
	var seen map[string]any
	c := searchServer(t, `{"data":{"search":{"issueCount":41,"nodes":[
	  {"number":7,"title":"Fix login","url":"https://git.example.test/acme/app/pull/7","state":"MERGED","isDraft":false,
	   "mergeable":"UNKNOWN","reviewDecision":"APPROVED","headRefOid":"abc","headRefName":"fix/login","baseRefName":"main",
	   "labels":{"nodes":[{"name":"air review","color":"a2eeef"},{"name":"","color":"ffffff"}]},
	   "closingIssuesReferences":{"nodes":[{"number":12,"title":"Login fails","url":"https://git.example.test/acme/app/issues/12","state":"OPEN"}]},
	   "assignees":{"nodes":[{"login":"ana","avatarUrl":"https://avatars.example.test/ana","name":"Ana A"}]},
	   "reviewRequests":{"nodes":[{"requestedReviewer":{"login":"dora","avatarUrl":"https://avatars.example.test/dora"}},{"requestedReviewer":{"teamName":"Backend"}},{"requestedReviewer":null}]},
	   "additions":10,"deletions":2,"changedFiles":3,"createdAt":"2026-01-30T08:00:00Z","updatedAt":"2026-01-31T09:00:00Z",
	   "mergedAt":"2026-01-31T09:00:00Z","closedAt":"2026-01-31T09:00:00Z","comments":{"totalCount":4},
	   "repository":{"name":"app","owner":{"login":"acme"}},
	   "author":{"login":"ana","avatarUrl":"https://avatars.example.test/ana","name":"Ana A","email":"ana@example.test"},
	   "latestReviews":{"nodes":[{"state":"APPROVED","author":{"login":"bob","avatarUrl":"https://avatars.example.test/bob"}},{"state":"COMMENTED","author":null}]},
	   "commits":{"nodes":[
	     {"commit":{"author":{"name":"Ana A","email":"ana@example.test","avatarUrl":"https://avatars.example.test/ana","user":{"login":"ana"}}}},
	     {"commit":{"author":{"name":"Ana A","email":"ana@example.test","avatarUrl":"https://avatars.example.test/ana","user":{"login":"ana"}}}},
	     {"commit":{"author":{"name":"Carl","email":"carl@example.test","avatarUrl":"","user":null}}}]},
	   "last":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}},
	  {},
	  {"number":8,"title":"Draft","url":"u","state":"OPEN","isDraft":true,"mergeable":"CONFLICTING","reviewDecision":null,
	   "repository":{"name":"app","owner":{"login":"acme"}},"author":null,
	   "latestReviews":{"nodes":[]},"commits":{"nodes":[]},"last":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}
	]}}}`, &seen)
	got, err := c.SearchPullRequests(context.Background(), "git.example.test", "tok", " repo:acme/app sort:updated-desc ", 500)
	if err != nil {
		t.Fatal(err)
	}
	vars := seen["variables"].(map[string]any)
	if vars["q"] != "is:pr repo:acme/app sort:updated-desc" || vars["n"].(float64) != MaxSearch {
		t.Fatalf("variables %v", vars)
	}
	if len(got) != 2 {
		t.Fatalf("%d pull requests, want 2 (the empty node is skipped)", len(got))
	}
	a := got[0]
	if a.Owner != "acme" || a.Repo != "app" || a.Number != 7 || a.State != PullMerged || a.ReviewDecision != DecisionApproved ||
		a.Mergeable != MergeableUnknown || a.Checks != ChecksFailure || a.Comments != 4 || a.MergedAt.IsZero() || a.HeadSHA != "abc" {
		t.Fatalf("%+v", a)
	}
	if a.Author.Login != "ana" || a.Author.Email != "ana@example.test" || len(a.Reviews) != 1 || a.Reviews[0].Login != "bob" || a.Reviews[0].State != "approved" {
		t.Fatalf("people %+v %+v", a.Author, a.Reviews)
	}
	if len(a.CommitAuthors) != 2 || a.CommitAuthors[0].Login != "ana" || a.CommitAuthors[1].Login != "" || a.CommitAuthors[1].Name != "Carl" {
		t.Fatalf("commit authors %+v", a.CommitAuthors)
	}
	if a.HeadRef != "fix/login" || len(a.Labels) != 1 || a.Labels[0] != (Label{Name: "air review", Color: "a2eeef"}) ||
		len(a.Issues) != 1 || a.Issues[0].Number != 12 || a.Issues[0].State != "open" || a.Issues[0].Title != "Login fails" ||
		len(a.Assignees) != 1 || a.Assignees[0].Login != "ana" {
		t.Fatalf("labels %+v issues %+v assignees %+v head %q", a.Labels, a.Issues, a.Assignees, a.HeadRef)
	}
	if len(a.RequestedReviewers) != 2 || a.RequestedReviewers[0].Login != "dora" || a.RequestedReviewers[1] != (Person{Name: "Backend"}) {
		t.Fatalf("requested reviewers %+v", a.RequestedReviewers)
	}
	// The total is what the search matched, not what one page holds.
	all, err := c.SearchPulls(context.Background(), "git.example.test", "tok", "repo:acme/app", 2)
	if err != nil || all.Total != 41 || len(all.Items) != 2 {
		t.Fatalf("%v total %d items %d", err, all.Total, len(all.Items))
	}
	b := got[1]
	if !b.Draft || b.State != PullOpen || b.Mergeable != MergeableConflict || b.ReviewDecision != "" || b.Checks != "" || b.Author.Login != "" || !b.MergedAt.IsZero() ||
		b.Labels != nil || b.Issues != nil || b.RequestedReviewers != nil {
		t.Fatalf("%+v", b)
	}
}

func TestSearchPullRequestsErrors(t *testing.T) {
	c := searchServer(t, `{"data":null,"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`, nil)
	_, err := c.SearchPullRequests(context.Background(), "h", "tok", "org:acme", 10)
	var ge *Error
	if !errors.As(err, &ge) || !ge.RateLimited || !strings.Contains(ge.Message, "rate limit") {
		t.Fatalf("%v", err)
	}
	if _, err := c.SearchPullRequests(context.Background(), "h", "tok", "  ", 10); err == nil {
		t.Fatal("an empty search must be refused")
	}
	// Errors next to data: the data counts.
	c = searchServer(t, `{"data":{"search":{"nodes":[{"number":1,"state":"OPEN","repository":{"name":"r","owner":{"login":"o"}}}]}},"errors":[{"type":"FORBIDDEN","message":"no"}]}`, nil)
	if got, err := c.SearchPullRequests(context.Background(), "h", "tok", "org:acme", 10); err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
}
