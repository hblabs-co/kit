// Package github is a small GitHub REST client for services that act on
// pull requests with a token they were given: validate the token, read a
// pull request and its changed files, post a comment, submit a review.
//
// It talks to github.com, to GitHub Enterprise Cloud with data residency
// (<tenant>.ghe.com) and to classic GitHub Enterprise Server; APIBase maps
// a host to its REST base URL. Every call takes the host and the token, so
// one Client serves any number of hosts and accounts and holds no secret.
//
// A non-2xx answer is returned as *Error, which says whether trying again
// can help (Permanent, RateLimited). The token never appears in an error.
//
// The package uses the standard library only and does not retry, cache or
// log: callers decide that.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hblabs-co/kit/core/constants"
)

const (
	// MaxFiles caps ChangedFiles; it is also GitHub's own limit for the
	// files of a pull request.
	MaxFiles = 3000
	perPage  = 100

	// DefaultUserAgent is sent when the client has no user agent of its
	// own. GitHub rejects requests without one.
	DefaultUserAgent = "kit-github"

	// DefaultTimeout is the per-request timeout of a client made by New.
	DefaultTimeout = 30 * time.Second

	apiVersion = "2022-11-28"

	// maxMessage caps Error.Message, in bytes.
	maxMessage = 500
	// maxBody caps how much of an answer is read.
	maxBody = 16 << 20

	headerAPIVersion    = "X-GitHub-Api-Version"
	headerRateRemaining = "X-RateLimit-Remaining"
	headerOAuthScopes   = "X-OAuth-Scopes"
	headerTokenExpiry   = "GitHub-Authentication-Token-Expiration"
)

// Review events accepted by Client.Review.
const (
	EventApprove        = "APPROVE"
	EventRequestChanges = "REQUEST_CHANGES"
	EventComment        = "COMMENT"
)

var hostRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+(:\d{1,5})?$`)

// NormalizeHost lower-cases a host and strips a scheme, path and "www.".
func NormalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(strings.TrimPrefix(h, "https://"), "http://")
	if i := strings.IndexByte(h, '/'); i >= 0 {
		h = h[:i]
	}
	return strings.TrimPrefix(h, "www.")
}

// ValidHost reports whether host is a plain DNS name with at least one dot
// (optionally with a port). It expects a normalized host (NormalizeHost).
func ValidHost(host string) bool { return hostRE.MatchString(host) }

// APIBase returns the REST base URL of a GitHub host:
//
//	github.com           -> https://api.github.com
//	<tenant>.ghe.com     -> https://api.<tenant>.ghe.com   (Enterprise Cloud, data residency)
//	anything else        -> https://<host>/api/v3          (Enterprise Server)
//
// An empty host means github.com.
func APIBase(host string) string {
	h := NormalizeHost(host)
	switch {
	case h == "" || h == "github.com" || h == "api.github.com":
		return "https://api.github.com"
	case strings.HasSuffix(h, ".ghe.com"):
		if strings.HasPrefix(h, "api.") {
			return "https://" + h
		}
		return "https://api." + h
	default:
		return "https://" + h + "/api/v3"
	}
}

// Error is a non-2xx answer of GitHub.
type Error struct {
	Status int
	// Message is GitHub's own explanation, cut to a bounded length.
	Message string
	// RateLimited: the host asks to slow down (429, or 403 with an exhausted
	// quota or a Retry-After). Trying again later can work.
	RateLimited bool
}

// Permanent reports whether retrying the same request is pointless: the
// token is rejected or lacks access, or the thing does not exist.
func (e *Error) Permanent() bool {
	if e.RateLimited {
		return false
	}
	switch e.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("github: HTTP %d", e.Status)
	}
	return fmt.Sprintf("github: HTTP %d: %s", e.Status, e.Message)
}

// StatusOf returns the HTTP status of a GitHub error anywhere in err's
// chain, or 0.
func StatusOf(err error) int {
	var ge *Error
	if errors.As(err, &ge) {
		return ge.Status
	}
	return 0
}

// Client is safe for concurrent use. The zero value works: it uses
// http.DefaultClient (no timeout), APIBase and DefaultUserAgent. New
// returns one with a timeout.
type Client struct {
	// HTTP sends the requests; nil = http.DefaultClient.
	HTTP *http.Client
	// BaseURL maps a host to its API base; nil = APIBase. Tests point it at
	// a fake server.
	BaseURL func(host string) string
	// UserAgent identifies the calling service; empty = DefaultUserAgent.
	UserAgent string
}

// Option configures a Client made by New.
type Option func(*Client)

// WithUserAgent sets the User-Agent header, usually the name of the calling
// service. Empty keeps DefaultUserAgent.
func WithUserAgent(ua string) Option { return func(c *Client) { c.UserAgent = ua } }

// WithHTTPClient replaces the HTTP client (and with it the timeout). Nil
// keeps the default.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) {
		if h != nil {
			c.HTTP = h
		}
	}
}

// WithBaseURL replaces APIBase as the mapping from a host to its API base.
func WithBaseURL(f func(host string) string) Option { return func(c *Client) { c.BaseURL = f } }

// New returns a client with a DefaultTimeout per request.
func New(opts ...Option) *Client {
	c := &Client{HTTP: &http.Client{Timeout: DefaultTimeout}}
	for _, o := range opts {
		if o != nil {
			o(c)
		}
	}
	return c
}

func (c *Client) base(host string) string {
	if c.BaseURL != nil {
		return strings.TrimRight(c.BaseURL(host), "/")
	}
	return APIBase(host)
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) userAgent() string {
	if c.UserAgent != "" {
		return c.UserAgent
	}
	return DefaultUserAgent
}

// truncate cuts s to at most max bytes without splitting a UTF-8 character.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// do sends one request. in (if not nil) is the JSON body, out (if not nil)
// receives the JSON answer. The token never appears in an error.
func (c *Client) do(ctx context.Context, method, host, token, path string, in, out any) (http.Header, error) {
	return c.doURL(ctx, method, c.base(host)+path, token, in, out)
}

// doURL is do for a complete URL.
func (c *Client) doURL(ctx context.Context, method, target, token string, in, out any) (http.Header, error) {
	if token == "" {
		return nil, errors.New("github: no token")
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	req.Header.Set(constants.HeaderAuthorization, "Bearer "+token)
	req.Header.Set(constants.HeaderAccept, "application/vnd.github+json")
	req.Header.Set(headerAPIVersion, apiVersion)
	req.Header.Set(constants.HeaderUserAgent, c.userAgent())
	if in != nil {
		req.Header.Set(constants.HeaderContentType, constants.ContentTypeJSON)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("github: read answer: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
			Errors  []any  `json:"errors"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := e.Message
		for _, item := range e.Errors {
			switch v := item.(type) {
			case string:
				msg += ": " + v
			case map[string]any:
				if m, ok := v["message"].(string); ok && m != "" {
					msg += ": " + m
				}
			}
		}
		limited := resp.StatusCode == http.StatusTooManyRequests ||
			(resp.StatusCode == http.StatusForbidden &&
				(resp.Header.Get(headerRateRemaining) == "0" || resp.Header.Get(constants.HeaderRetryAfter) != ""))
		return resp.Header, &Error{Status: resp.StatusCode, Message: truncate(msg, maxMessage), RateLimited: limited}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.Header, fmt.Errorf("github: decode answer: %w", err)
		}
	}
	return resp.Header, nil
}

// Account is who a token belongs to.
type Account struct {
	ID     int64
	Login  string
	Scopes []string // classic tokens only; fine-grained tokens report none
	// ExpiresAt is zero when the token does not expire or the host does not say.
	ExpiresAt time.Time
}

// User validates a token with GET /user and says whose it is.
func (c *Client) User(ctx context.Context, host, token string) (Account, error) {
	var out struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	h, err := c.do(ctx, http.MethodGet, host, token, "/user", nil, &out)
	if err != nil {
		return Account{}, err
	}
	acc := Account{ID: out.ID, Login: out.Login}
	for _, s := range strings.Split(h.Get(headerOAuthScopes), ",") {
		if s = strings.TrimSpace(s); s != "" {
			acc.Scopes = append(acc.Scopes, s)
		}
	}
	acc.ExpiresAt = parseExpiry(h.Get(headerTokenExpiry))
	return acc, nil
}

// parseExpiry reads the token expiry header ("2026-03-01 10:00:00 UTC" or
// with a numeric zone).
func parseExpiry(v string) time.Time {
	v = strings.TrimSpace(v)
	for _, layout := range []string{"2006-01-02 15:04:05 MST", "2006-01-02 15:04:05 -0700", time.RFC3339} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// PR is the head of a pull request: what identifies it and its state.
type PR struct {
	Number  int
	HeadSHA string
	BaseRef string
	Title   string
	Author  string
	State   string // "open" | "closed"
	Merged  bool
	Draft   bool
	Labels  []string // label names, as the host spells them
	URL     string   // the web page of the pull request
}

func repoPath(owner, repo string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

// PullRequest reads one pull request.
func (c *Client) PullRequest(ctx context.Context, host, token, owner, repo string, number int) (PR, error) {
	var out struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		State   string `json:"state"`
		Merged  bool   `json:"merged"`
		Draft   bool   `json:"draft"`
		HTMLURL string `json:"html_url"`
		Labels  []struct {
			Name string `json:"name"`
		} `json:"labels"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if _, err := c.do(ctx, http.MethodGet, host, token, repoPath(owner, repo)+"/pulls/"+strconv.Itoa(number), nil, &out); err != nil {
		return PR{}, err
	}
	pr := PR{
		Number: out.Number, HeadSHA: out.Head.SHA, BaseRef: out.Base.Ref, Title: out.Title,
		Author: out.User.Login, State: out.State, Merged: out.Merged, Draft: out.Draft, URL: out.HTMLURL,
	}
	for _, l := range out.Labels {
		if l.Name != "" {
			pr.Labels = append(pr.Labels, l.Name)
		}
	}
	return pr, nil
}

// ChangedFiles lists the paths a pull request touches, at most MaxFiles.
func (c *Client) ChangedFiles(ctx context.Context, host, token, owner, repo string, number int) ([]string, error) {
	var files []string
	for page := 1; len(files) < MaxFiles; page++ {
		var out []struct {
			Filename string `json:"filename"`
		}
		path := fmt.Sprintf("%s/pulls/%d/files?per_page=%d&page=%d", repoPath(owner, repo), number, perPage, page)
		if _, err := c.do(ctx, http.MethodGet, host, token, path, nil, &out); err != nil {
			return nil, err
		}
		for _, f := range out {
			files = append(files, f.Filename)
		}
		if len(out) < perPage {
			break
		}
	}
	if len(files) > MaxFiles {
		files = files[:MaxFiles]
	}
	return files, nil
}

// Comment posts an issue comment on a pull request and returns its URL.
func (c *Client) Comment(ctx context.Context, host, token, owner, repo string, number int, body string) (string, error) {
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	path := repoPath(owner, repo) + "/issues/" + strconv.Itoa(number) + "/comments"
	if _, err := c.do(ctx, http.MethodPost, host, token, path, map[string]string{"body": body}, &out); err != nil {
		return "", err
	}
	return out.HTMLURL, nil
}

// Review submits a pull request review (EventApprove, EventRequestChanges or
// EventComment) and returns its URL. commitSHA pins the review to the commit
// that was looked at; empty = current head.
func (c *Client) Review(ctx context.Context, host, token, owner, repo string, number int, event, body, commitSHA string) (string, error) {
	switch event {
	case EventApprove, EventRequestChanges, EventComment:
	default:
		return "", fmt.Errorf("github: unknown review event %q", event)
	}
	in := map[string]string{"event": event, "body": body}
	if commitSHA != "" {
		in["commit_id"] = commitSHA
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	path := repoPath(owner, repo) + "/pulls/" + strconv.Itoa(number) + "/reviews"
	if _, err := c.do(ctx, http.MethodPost, host, token, path, in, &out); err != nil {
		return "", err
	}
	return out.HTMLURL, nil
}

const reviewAnchor = "#pullrequestreview-"

// ReviewID reads the id of a pull request review from the URL Client.Review
// returned ("…/pull/7#pullrequestreview-12").
func ReviewID(reviewURL string) (int64, bool) {
	i := strings.LastIndex(reviewURL, reviewAnchor)
	if i < 0 {
		return 0, false
	}
	id, err := strconv.ParseInt(reviewURL[i+len(reviewAnchor):], 10, 64)
	return id, err == nil && id > 0
}

// DismissReview dismisses a submitted review (an approval or a change
// request), with the message the host shows in its place. A host answers 403
// or 422 when the token may not dismiss reviews of that branch or the review
// is not one that can be dismissed.
func (c *Client) DismissReview(ctx context.Context, host, token, owner, repo string, number int, reviewID int64, message string) error {
	if reviewID <= 0 {
		return errors.New("github: a review id is needed to dismiss a review")
	}
	path := fmt.Sprintf("%s/pulls/%d/reviews/%d/dismissals", repoPath(owner, repo), number, reviewID)
	_, err := c.do(ctx, http.MethodPut, host, token, path, map[string]string{"message": message, "event": "DISMISS"}, nil)
	return err
}
