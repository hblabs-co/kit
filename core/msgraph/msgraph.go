// Package msgraph is a small JSON client for the Microsoft Graph REST API:
// one call helper with a bearer token, the Graph error body as a typed
// error, a single retry with a fresh token on 401 and a same-host check for
// @odata.nextLink URLs.
//
// It does not obtain tokens. The caller supplies a TokenFunc (per client or
// per call) and keeps login, refresh and caching to itself:
//
//	g := msgraph.New(msgraph.Options{Token: func(ctx context.Context, fresh bool) (string, error) {
//	    return myTokens.Get(ctx, fresh)
//	}})
//	var me struct{ ID string `json:"id"` }
//	err := g.Do(ctx, http.MethodGet, "/me?$select=id", nil, &me)
//	if msgraph.Status(err) == http.StatusNotFound { ... }
package msgraph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hblabs-co/kit/core/constants"
	"github.com/hblabs-co/kit/core/httpx"
)

// DefaultBaseURL is Graph v1.0 of the global cloud.
const DefaultBaseURL = "https://graph.microsoft.com/v1.0"

const (
	defaultTimeout      = 20 * time.Second
	defaultMaxBody      = 4 << 20
	defaultMaxErrorBody = 500
	maxErrorMessage     = 200 // of Error.Message inside Error()
)

// Error is a non-2xx answer of Graph.
type Error struct {
	Status     int           // HTTP status
	Code       string        // error.code of the Graph error body, "" when the body had none
	Message    string        // error.message
	RetryAfter time.Duration // from the Retry-After header, 0 when absent
	Body       string        // raw body, cut to Options.MaxErrorBody
}

func (e *Error) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("msgraph: %d %s: %s", e.Status, e.Code, truncate(e.Message, maxErrorMessage))
	}
	return fmt.Sprintf("msgraph: %d", e.Status)
}

// Status returns the HTTP status when err is (or wraps) an *Error, else 0.
func Status(err error) int {
	var ge *Error
	if errors.As(err, &ge) {
		return ge.Status
	}
	return 0
}

// TokenFunc returns a bearer token for Graph. fresh is false on the first
// attempt of a call (a cached token is fine) and true after Graph answered
// 401 with that token: the function must then obtain a new one.
type TokenFunc func(ctx context.Context, fresh bool) (string, error)

// StaticToken is a TokenFunc that always returns token. With it a 401 is
// retried once with the same token and then returned.
func StaticToken(token string) TokenFunc {
	return func(context.Context, bool) (string, error) { return token, nil }
}

// Options configure a Client. Every field is optional.
type Options struct {
	// BaseURL is the API root including the version, without a trailing
	// slash. Default DefaultBaseURL. National clouds and tests set it.
	BaseURL string
	// HTTP is the client to use. Default: a client with a 20 s timeout.
	HTTP *http.Client
	// Token is the token source of Do. Calls that bring their own source
	// (DoAs) or token (DoWithToken) do not need it.
	Token TokenFunc
	// Now is the clock for Retry-After dates. Default time.Now.
	Now func() time.Time
	// MaxBody is the largest response accepted, in bytes; a larger one is
	// an error. Default 4 MiB.
	MaxBody int64
	// MaxErrorBody is how many bytes of an error response Error.Body keeps.
	// Default 500.
	MaxErrorBody int
}

// Client calls Graph. It is safe for concurrent use.
type Client struct {
	base    string
	http    *http.Client
	token   TokenFunc
	now     func() time.Time
	maxBody int64
	maxErr  int
}

// New returns a Client; see Options for the defaults.
func New(o Options) *Client {
	c := &Client{
		base: strings.TrimRight(o.BaseURL, "/"), http: o.HTTP, token: o.Token,
		now: o.Now, maxBody: o.MaxBody, maxErr: o.MaxErrorBody,
	}
	if c.base == "" {
		c.base = DefaultBaseURL
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: defaultTimeout}
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.maxBody <= 0 {
		c.maxBody = defaultMaxBody
	}
	if c.maxErr <= 0 {
		c.maxErr = defaultMaxErrorBody
	}
	return c
}

// BaseURL returns the API root the client talks to.
func (c *Client) BaseURL() string { return c.base }

// URL resolves path below the base URL. An absolute URL (an @odata.nextLink
// taken from a response) is accepted only when scheme and host equal those
// of the base URL, so that a forged link can never receive the bearer token.
func (c *Client) URL(path string) (string, error) {
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		return c.base + path, nil
	}
	base, err1 := url.Parse(c.base)
	u, err2 := url.Parse(path)
	if err1 != nil || err2 != nil || u.Scheme != base.Scheme || u.Host != base.Host {
		return "", fmt.Errorf("msgraph: refusing link outside %s", c.base)
	}
	return path, nil
}

// Do calls Graph with the token source of Options.Token. See DoAs.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	if c.token == nil {
		return errors.New("msgraph: Options.Token is not set")
	}
	return c.DoAs(ctx, c.token, method, path, body, out)
}

// DoAs calls Graph with a token from the given source, for callers that
// hold one identity per tenant or user. path is relative to the base URL
// ("/me/chats?$top=5") or a nextLink. body, when not nil, is sent as JSON;
// out, when not nil, receives the decoded JSON answer (an empty answer such
// as 204 leaves it untouched). An out of type *[]byte receives the answer as
// it is, for binary resources such as "/users/{id}/photo/$value".
//
// When Graph answers 401 the call is repeated once with token(ctx, true).
// A 401 on that second attempt is returned as *Error with Status 401: the
// identity itself is not accepted. Errors of the token source are returned
// unchanged.
func (c *Client) DoAs(ctx context.Context, token TokenFunc, method, path string, body, out any) error {
	tok, err := token(ctx, false)
	if err != nil {
		return err
	}
	err = c.DoWithToken(ctx, tok, method, path, body, out)
	if Status(err) != http.StatusUnauthorized {
		return err
	}
	if tok, err = token(ctx, true); err != nil {
		return err
	}
	return c.DoWithToken(ctx, tok, method, path, body, out)
}

// DoWithToken is one call with a token the caller already holds, without a
// retry. Arguments are those of DoAs.
//
// The token is only sent in the Authorization header; it never appears in an
// error. URLs in errors are reduced to scheme, host and path.
func (c *Client) DoWithToken(ctx context.Context, token, method, path string, body, out any) error {
	u, err := c.URL(path)
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("msgraph: encode body: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return fmt.Errorf("msgraph: %s %s: invalid request", method, httpx.RedactURL(u))
	}
	req.Header.Set(constants.HeaderAuthorization, "Bearer "+token)
	rawOut, binary := out.(*[]byte)
	if binary {
		req.Header.Set(constants.HeaderAccept, "*/*")
	} else {
		req.Header.Set(constants.HeaderAccept, "application/json")
	}
	if body != nil {
		req.Header.Set(constants.HeaderContentType, "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		// The client's *url.Error quotes the full URL, and a query may
		// carry a skip token. Keep the type (it is a net.Error), cut the URL.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = &url.Error{Op: ue.Op, URL: httpx.RedactURL(ue.URL), Err: ue.Err}
		}
		return fmt.Errorf("msgraph: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, c.maxBody+1))
	if err != nil {
		return fmt.Errorf("msgraph: read %s: %w", httpx.RedactURL(u), err)
	}
	if int64(len(raw)) > c.maxBody {
		return fmt.Errorf("msgraph: response of %s is larger than %d bytes", httpx.RedactURL(u), c.maxBody)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		ge := &Error{Status: res.StatusCode, Body: truncate(string(raw), c.maxErr)}
		ge.RetryAfter, _ = httpx.RetryAfter(res.Header.Get(constants.HeaderRetryAfter), c.now())
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &env) == nil {
			ge.Code, ge.Message = env.Error.Code, env.Error.Message
		}
		return ge
	}
	if binary {
		*rawOut = raw
		return nil
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("msgraph: decode %s: %w", httpx.RedactURL(u), err)
		}
	}
	return nil
}

// PathEscape escapes one path segment. Graph ids such as chat ids contain
// ':' and '@'.
func PathEscape(segment string) string { return url.PathEscape(segment) }

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}
