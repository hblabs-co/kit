package oauthx

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

// UnverifiedClaim returns one string claim of a JWT WITHOUT verifying the
// signature, or "" when the token is not a JWT, the claim is missing or it
// is not a string.
//
// Only use it on a token that came straight from the token endpoint over
// TLS (the id_token of a code exchange): there the channel authenticates
// the content. Never use it on a token a client sent.
//
// core/jwt is not used here because its parser needs a known signing
// algorithm in the header and an exp claim, and it would pull a third-party
// claims type into the caller for what is one map lookup.
func UnverifiedClaim(token, claim string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	v, _ := m[claim].(string)
	return v
}
