// Package oauthsrv is a small OAuth 2.1 authorization server for an
// app that wants to let third-party clients (MCP clients such as
// Claude or ChatGPT, a CLI) act on behalf of its own signed-in users.
// The app keeps its login: oauthsrv asks it who is signed in and lets
// it render the consent page.
//
// What it implements, and nothing more:
//
//   - RFC 8414 authorization server metadata
//     (GET /.well-known/oauth-authorization-server)
//   - RFC 7591 dynamic client registration (POST RegisterPath):
//     public clients (token_endpoint_auth_method "none") and
//     confidential ones (client_secret_post / client_secret_basic)
//   - the authorization code grant with PKCE, S256 only
//     (GET AuthorizePath; the app's consent POST calls Decide)
//   - refresh tokens with rotation and reuse detection
//   - RFC 7009 token revocation (POST RevokePath) and, for the app's
//     "connected apps" page, Grants and Revoke
//   - RFC 8707 resource indicators: tokens are bound to one of
//     Options.Resources, checked again by Verify
//   - RFC 9207 iss in the authorization response
//
// Not implemented: the implicit and password grants (OAuth 2.1 drops
// them), client credentials, PKCE plain, OpenID Connect, JWT access
// tokens (tokens are opaque random strings; the resource server is
// the same process and calls Verify).
//
// # Model
//
// A Client is a registered app (one per DCR call). A Grant is one
// consent: a user (Subject) allowed a client; it carries the current
// access and refresh token and is what a "connected apps" page lists
// and revokes. Tokens and codes are stored as SHA-256 hashes only;
// the plain values exist in the HTTP response that hands them out.
//
// # Storage
//
// Store is a flat blob namespace (Read/Write/Remove/List), the same
// four methods as a directory of files or an object store; MemoryStore
// is the in-process one. The server keeps every client and grant in
// memory and writes through, so exactly one process may own a Store.
// Authorization codes live only in memory (they are valid for a few
// minutes; a restart in between makes the user click again).
//
//	clients/<client_id>.json
//	grants/<grant_id>.json
//
// # Wiring (sketch)
//
//	srv, err := oauthsrv.New(oauthsrv.Options{
//	    Issuer:    "https://admin.example.com", // never derived from the Host header
//	    Resources: []string{"https://admin.example.com/mcp"},
//	    Scopes:    []string{"admin"},
//	    Store:     myDir,
//	    Consent: func(w http.ResponseWriter, r *http.Request, req *oauthsrv.AuthorizeRequest) {
//	        sess, ok := sessions.Read(r)
//	        if !ok { redirectToLogin(w, r); return }
//	        renderConsent(w, r, sess, req) // a form that POSTs req.Params() + the decision
//	    },
//	})
//	mux.Handle("/.well-known/oauth-authorization-server", srv)
//	mux.Handle("/oauth/", srv)                     // register, token, revoke, GET authorize
//	mux.Handle("POST /oauth/authorize", guard(csrfChecked(func(w http.ResponseWriter, r *http.Request) {
//	    srv.Decide(w, r, adminauth.Subject(r), r.PostFormValue("decision") == "allow", nil)
//	})))
//
// The resource server (an MCP endpoint) verifies bearer tokens with
// Verify and serves RFC 9728 protected resource metadata naming
// Issuer as its authorization server.
//
// # Redirect URIs
//
// Registered redirect URIs must be https, or http on a loopback host
// (localhost, 127.0.0.1, [::1]) for native apps; no fragments. At
// authorization time the redirect_uri must equal a registered one,
// except that a loopback URI may use any port (RFC 8252 section 7.3).
package oauthsrv
