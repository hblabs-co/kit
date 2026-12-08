// Package oauthx holds the client-side pieces of an OAuth 2.0 authorization
// code login that every provider shares: PKCE (RFC 7636), the token-endpoint
// request (RFC 6749 sections 4.1.3, 6 and 5.2) and reading a claim of an
// id_token the token endpoint just returned.
//
// It is not a full OAuth client: building the authorize URL, keeping the
// state and storing tokens stay with the caller, because those differ per
// provider and per application.
//
//	verifier := oauthx.NewVerifier()
//	q.Set("code_challenge", oauthx.S256Challenge(verifier))
//	q.Set("code_challenge_method", oauthx.ChallengeMethodS256)
//	// ... redirect, receive ?code= ...
//	c := oauthx.Client{TokenURL: tokenURL, ClientID: id}
//	tok, err := c.Token(ctx, url.Values{
//	    "grant_type":    {"authorization_code"},
//	    "code":          {code},
//	    "redirect_uri":  {redirectURI},
//	    "code_verifier": {verifier},
//	})
//	if oauthx.ReauthRequired(err) {
//	    // the stored session is gone, send the user through the login again
//	}
package oauthx
