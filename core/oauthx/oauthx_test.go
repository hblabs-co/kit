package oauthx

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// roundTrip lets a test answer the token request without a network.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestPKCE(t *testing.T) {
	// Appendix B of RFC 7636.
	if got := S256Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge %q", got)
	}
	a, b := NewVerifier(), NewVerifier()
	if a == b {
		t.Fatal("two verifiers are equal")
	}
	if len(a) < 43 || len(a) > 128 {
		t.Fatalf("verifier length %d outside 43..128", len(a))
	}
	if strings.Trim(a, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		t.Fatalf("verifier %q has characters outside the unreserved set", a)
	}
}

func TestTokenSuccess(t *testing.T) {
	var got url.Values
	var gotHeader http.Header
	c := Client{
		TokenURL: "https://login.example/token", ClientID: "app", ClientSecret: "s3cret",
		HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			got, _ = url.ParseQuery(string(b))
			gotHeader = r.Header
			if r.Method != http.MethodPost || r.URL.String() != "https://login.example/token" {
				t.Errorf("%s %s", r.Method, r.URL)
			}
			return answer(200, `{"access_token":"AT","refresh_token":"RT","id_token":"ID","token_type":"Bearer","expires_in":3600,"scope":"a b"}`), nil
		})},
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"old"}}
	tok, err := c.Token(context.Background(), form)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "AT" || tok.RefreshToken != "RT" || tok.IDToken != "ID" || tok.ExpiresIn != 3600 || tok.Scope != "a b" || tok.TokenType != "Bearer" {
		t.Fatalf("token %+v", tok)
	}
	if got.Get("client_id") != "app" || got.Get("client_secret") != "s3cret" || got.Get("refresh_token") != "old" || got.Get("grant_type") != "refresh_token" {
		t.Fatalf("form %v", got)
	}
	if gotHeader.Get("Content-Type") != "application/x-www-form-urlencoded" || gotHeader.Get("Accept") != "application/json" {
		t.Fatalf("headers %v", gotHeader)
	}
	if len(form) != 2 || form.Get("client_secret") != "" {
		t.Fatalf("the caller's form was modified: %v", form)
	}
}

func TestTokenPublicClientSendsNoSecret(t *testing.T) {
	c := Client{TokenURL: "https://login.example/token", ClientID: "app",
		HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), "client_secret") {
				t.Errorf("public client sent a secret: %s", b)
			}
			return answer(200, `{"access_token":"AT"}`), nil
		})}}
	if _, err := c.Token(context.Background(), url.Values{"grant_type": {"authorization_code"}}); err != nil {
		t.Fatal(err)
	}
}

func TestTokenErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		code   string
		reauth bool
	}{
		{"invalid_grant", 400, `{"error":"invalid_grant","error_description":"token revoked"}`, "invalid_grant", true},
		{"interaction_required", 400, `{"error":"interaction_required"}`, "interaction_required", true},
		{"login_required", 400, `{"error":"login_required"}`, "login_required", true},
		{"consent_required", 400, `{"error":"consent_required"}`, "consent_required", true},
		{"invalid_client", 401, `{"error":"invalid_client"}`, "invalid_client", false},
		{"server_error", 500, `{"error":"server_error"}`, "server_error", false},
		{"html", 502, `<html>bad gateway</html>`, "", false},
		{"no access token", 200, `{"refresh_token":"RT-LEAK"}`, CodeBadResponse, false},
		{"not json", 200, `RT-LEAK`, CodeBadResponse, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Client{TokenURL: "https://login.example/token", ClientID: "app", ClientSecret: "s3cret",
				HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
					return answer(tc.status, tc.body), nil
				})}}
			tok, err := c.Token(context.Background(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"RT-SENT"}})
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("err %v is not an *Error", err)
			}
			if e.Status != tc.status || e.Code != tc.code || e.ReauthRequired() != tc.reauth || ReauthRequired(fmt.Errorf("wrapped: %w", err)) != tc.reauth {
				t.Fatalf("error %+v", e)
			}
			if tok != (TokenResponse{}) {
				t.Fatalf("token %+v returned with an error", tok)
			}
			for _, secret := range []string{"s3cret", "RT-SENT", "RT-LEAK"} {
				if strings.Contains(err.Error(), secret) || strings.Contains(e.Description, secret) {
					t.Fatalf("error leaks %q: %v / %q", secret, err, e.Description)
				}
			}
		})
	}
}

func TestTokenTransportErrorIsNotReauthAndHasNoSecret(t *testing.T) {
	boom := errors.New("connection refused")
	c := Client{TokenURL: "https://login.example/token", ClientID: "app", ClientSecret: "s3cret",
		HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, boom })}}
	_, err := c.Token(context.Background(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"RT-SENT"}})
	var e *Error
	if err == nil || errors.As(err, &e) || ReauthRequired(err) || !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "RT-SENT") {
		t.Fatalf("error leaks a secret: %v", err)
	}
	if ReauthRequired(nil) {
		t.Fatal("nil is not a reauth error")
	}
}

func TestTokenBoundsBodyAndDescription(t *testing.T) {
	long := strings.Repeat("d", 5000)
	c := Client{TokenURL: "https://login.example/token", MaxBody: 64 << 10,
		HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			return answer(400, `{"error":"invalid_request","error_description":"`+long+`"}`), nil
		})}}
	_, err := c.Token(context.Background(), url.Values{})
	var e *Error
	if !errors.As(err, &e) || len(e.Description) != maxDescription+3 || !strings.HasSuffix(e.Description, "...") {
		t.Fatalf("err %v, description length %d", err, len(e.Description))
	}
	// A body past MaxBody is cut, which leaves no parsable error: still an *Error.
	c.MaxBody = 16
	_, err = c.Token(context.Background(), url.Values{})
	if !errors.As(err, &e) || e.Code != "" || e.Status != 400 {
		t.Fatalf("err %v", err)
	}
}

func TestTokenNeedsURL(t *testing.T) {
	if _, err := (&Client{}).Token(context.Background(), url.Values{}); err == nil {
		t.Fatal("no error without TokenURL")
	}
	if _, err := (&Client{TokenURL: "http://bad host/%zz"}).Token(context.Background(), url.Values{"refresh_token": {"RT-SENT"}}); err == nil || strings.Contains(err.Error(), "RT-SENT") {
		t.Fatalf("err %v", err)
	}
}

func TestUnverifiedClaim(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	tok := enc(`{"alg":"none"}`) + "." + enc(`{"tid":"tenant-1","n":7}`) + ".sig"
	if got := UnverifiedClaim(tok, "tid"); got != "tenant-1" {
		t.Fatalf("tid %q", got)
	}
	padded := enc(`{"alg":"none"}`) + "." + base64.URLEncoding.EncodeToString([]byte(`{"tid":"t2"}`)) + ".sig"
	if got := UnverifiedClaim(padded, "tid"); got != "t2" {
		t.Fatalf("padded payload: %q", got)
	}
	for _, bad := range []string{"", "opaque-token", "a.b", "a.!!!.c", "a." + enc("not json") + ".c"} {
		if got := UnverifiedClaim(bad, "tid"); got != "" {
			t.Errorf("UnverifiedClaim(%q) = %q", bad, got)
		}
	}
	if UnverifiedClaim(tok, "n") != "" || UnverifiedClaim(tok, "missing") != "" {
		t.Fatal("non-string and missing claims must be empty")
	}
}
