package github

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// PullRequestRef names one pull request by where it lives.
type PullRequestRef struct {
	Host   string // lower-cased, with the port if the link had one
	Owner  string
	Repo   string
	Number int
	// URL is the canonical link: https://<host>/<owner>/<repo>/pull/<number>.
	URL string
}

// prURL accepts github.com, *.ghe.com and GitHub Enterprise Server links:
// [scheme://]host/owner/repo/pull/number, followed by anything (/files,
// ?query, #fragment).
var prURL = regexp.MustCompile(`^(?:https?://)?([A-Za-z0-9.-]+(?::\d+)?)/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/(\d+)(?:[/?#].*)?$`)

// ParsePullRequestURL turns a pull request link into its parts. The scheme
// is optional; surrounding space, trailing punctuation, query, fragment and
// trailing path segments such as /files or /commits/<sha> are dropped. The
// host must contain a dot or be localhost; it is not checked to be a GitHub
// host, because Enterprise Server runs on any name.
func ParsePullRequestURL(raw string) (PullRequestRef, bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, ".,;:!)]}>\"'")
	m := prURL.FindStringSubmatch(raw)
	if m == nil {
		return PullRequestRef{}, false
	}
	host := strings.ToLower(m[1])
	if !strings.Contains(host, ".") && !strings.HasPrefix(host, "localhost") {
		return PullRequestRef{}, false
	}
	n, err := strconv.Atoi(m[4])
	if err != nil || n <= 0 {
		return PullRequestRef{}, false
	}
	ref := PullRequestRef{Host: host, Owner: m[2], Repo: m[3], Number: n}
	ref.URL = fmt.Sprintf("https://%s/%s/%s/pull/%d", ref.Host, ref.Owner, ref.Repo, ref.Number)
	return ref, true
}
