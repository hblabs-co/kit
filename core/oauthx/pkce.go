package oauthx

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
)

// ChallengeMethodS256 is the code_challenge_method that goes with
// S256Challenge.
const ChallengeMethodS256 = "S256"

// verifierBytes of entropy give a 64 character verifier; RFC 7636 allows 43
// to 128 characters.
const verifierBytes = 48

// NewVerifier returns a fresh PKCE code verifier: 64 URL-safe characters
// from crypto/rand. It panics when the system has no randomness, like
// crypto/rand itself.
func NewVerifier() string {
	b := make([]byte, verifierBytes)
	if _, err := rand.Read(b); err != nil {
		panic("oauthx: no randomness: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// S256Challenge returns the code_challenge of a verifier for the S256
// method: BASE64URL(SHA256(verifier)) without padding.
func S256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
