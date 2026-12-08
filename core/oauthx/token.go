package oauthx

import (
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
)

// Error codes of RFC 6749 section 5.2 and OpenID Connect Core section 3.1.2.6
// that mean "this grant will never work again": the refresh token was
// revoked or expired, or the provider wants the user in front of a browser.
const (
	CodeInvalidGrant        = "invalid_grant"
	CodeInteractionRequired = "interaction_required"
	CodeLoginRequired       = "login_required"
	CodeConsentRequired     = "consent_required"
)

// CodeBadResponse is the Error.Code of a 200 answer that carries no
// access_token (or is not JSON). It is set by this package, not by the
// provider.
const CodeBadResponse = "bad_response"

const (
	defaultTimeout = 20 * time.Second
	defaultMaxBody = 1 << 20
	// maxDescription bounds Error.Description, which is provider text.
	maxDescription = 2000
)

// TokenResponse is the successful answer of a token endpoint.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"` // seconds
	Scope        string `json:"scope"`      // space separated
}

// Error is an answer of the token endpoint that is not a usable token: a
// non-200 status, or a 200 without access_token. It never contains the
// request form, so it is safe to log.
//
// Failures before an answer exists (network, timeout, cancelled context)
// are not an *Error; they are returned as the wrapped transport error.
type Error struct {
	Status      int    // HTTP status of the answer
	Code        string // "error" of the body, empty when the body was not an OAuth error
	Description string // "error_description", bounded
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("oauthx: token endpoint answered %d", e.Status)
	}
	return fmt.Sprintf("oauthx: token endpoint answered %d %s", e.Status, e.Code)
}

// ReauthRequired reports whether only a new interactive login helps:
// retrying the same grant is pointless. Every other Error (server_error,
// temporarily_unavailable, a 5xx without a body, ...) may be transient or a
// configuration problem and says nothing about the stored session.
func (e *Error) ReauthRequired() bool {
	switch e.Code {
	case CodeInvalidGrant, CodeInteractionRequired, CodeLoginRequired, CodeConsentRequired:
		return true
	}
	return false
}

// ReauthRequired reports whether err is (or wraps) an *Error that asks for a
// new interactive login. Transport errors and nil are false.
func ReauthRequired(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.ReauthRequired()
}

// Client posts grants to one token endpoint. The zero value plus TokenURL is
// usable; a Client is safe for concurrent use as long as its fields are not
// changed.
type Client struct {
	// TokenURL is the token endpoint. Required.
	TokenURL string
	// ClientID is sent as client_id when not empty.
	ClientID string
	// ClientSecret is sent as client_secret when not empty (confidential
	// client, "client_secret_post"). Empty = public client.
	ClientSecret string
	// HTTP is the client to use; nil = a client with a 20 s timeout.
	HTTP *http.Client
	// MaxBody bounds how much of the answer is read; 0 = 1 MiB.
	MaxBody int64
}

var defaultHTTP = &http.Client{Timeout: defaultTimeout}

// Token posts form (grant_type and the fields of that grant) as
// application/x-www-form-urlencoded and decodes the answer. client_id and
// client_secret of the Client are added; form itself is not modified.
//
// The error is an *Error when the endpoint answered without a token; use
// ReauthRequired to tell a dead session from the rest. No error returned
// here contains a field of the form, the client secret or a token.
func (c *Client) Token(ctx context.Context, form url.Values) (TokenResponse, error) {
	var out TokenResponse
	if c.TokenURL == "" {
		return out, errors.New("oauthx: Client.TokenURL is empty")
	}
	body := url.Values{}
	for k, v := range form {
		body[k] = v
	}
	if c.ClientID != "" {
		body.Set("client_id", c.ClientID)
	}
	if c.ClientSecret != "" {
		body.Set("client_secret", c.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(body.Encode()))
	if err != nil {
		return out, errors.New("oauthx: Client.TokenURL is not a valid URL")
	}
	req.Header.Set(constants.HeaderContentType, "application/x-www-form-urlencoded")
	req.Header.Set(constants.HeaderAccept, "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = defaultHTTP
	}
	res, err := hc.Do(req)
	if err != nil {
		// A *url.Error names method and URL, never the body.
		return out, fmt.Errorf("oauthx: token endpoint: %w", err)
	}
	defer res.Body.Close()
	limit := c.MaxBody
	if limit <= 0 {
		limit = defaultMaxBody
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil {
		return out, fmt.Errorf("oauthx: token endpoint: read answer: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.Unmarshal(raw, &e) // not an OAuth error body: Code stays empty
		return out, &Error{Status: res.StatusCode, Code: e.Error, Description: bound(e.Description, maxDescription)}
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		// Not the decode error: it could quote parts of the body.
		return TokenResponse{}, &Error{Status: res.StatusCode, Code: CodeBadResponse, Description: "token response without access_token"}
	}
	return out, nil
}

func bound(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}
