package github

import "testing"

func TestParsePullRequestURL(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		host string
		repo string
		n    int
		url  string
	}{
		{"https://github.com/octo/app/pull/12", true, "github.com", "octo/app", 12, "https://github.com/octo/app/pull/12"},
		{"https://github.com/octo/app/pull/12/files", true, "github.com", "octo/app", 12, "https://github.com/octo/app/pull/12"},
		{"https://github.com/octo/app/pull/12/commits/abc123?diff=split#r1", true, "github.com", "octo/app", 12, "https://github.com/octo/app/pull/12"},
		{"https://acme.ghe.com/team/web-shop/pull/3995?notification_referrer_id=x", true, "acme.ghe.com", "team/web-shop", 3995, "https://acme.ghe.com/team/web-shop/pull/3995"},
		{"https://ACME.ghe.com/team/web-shop/pull/3995#issuecomment-1", true, "acme.ghe.com", "team/web-shop", 3995, "https://acme.ghe.com/team/web-shop/pull/3995"},
		{"http://ghes.corp.example:8443/team/svc.api/pull/7/", true, "ghes.corp.example:8443", "team/svc.api", 7, "https://ghes.corp.example:8443/team/svc.api/pull/7"},
		{"acme.ghe.com/team/x/pull/1", true, "acme.ghe.com", "team/x", 1, "https://acme.ghe.com/team/x/pull/1"},
		{"localhost:3000/a/b/pull/2", true, "localhost:3000", "a/b", 2, "https://localhost:3000/a/b/pull/2"},
		{"  https://github.com/a/b/pull/3). ", true, "github.com", "a/b", 3, "https://github.com/a/b/pull/3"},
		{"https://github.com/a/b/issues/3", false, "", "", 0, ""},
		{"https://github.com/a/b/pull/", false, "", "", 0, ""},
		{"https://github.com/a/b/pull/0", false, "", "", 0, ""},
		{"https://github.com/a/pull/3", false, "", "", 0, ""},
		{"https://github.com/a/b/pull/3x", false, "", "", 0, ""},
		{"https://github.com/a/b/pull/99999999999999999999999", false, "", "", 0, ""},
		{"nohost/a/b/pull/3", false, "", "", 0, ""},
		{"", false, "", "", 0, ""},
	}
	for _, c := range cases {
		ref, ok := ParsePullRequestURL(c.in)
		if ok != c.ok {
			t.Errorf("%q: ok = %v, want %v", c.in, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if ref.Host != c.host || ref.Owner+"/"+ref.Repo != c.repo || ref.Number != c.n || ref.URL != c.url {
			t.Errorf("%q: got %+v", c.in, ref)
		}
	}
}
