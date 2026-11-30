package adminauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
)

// maxTokenLen bounds what verify will look at, so an oversized cookie
// or query value costs nothing.
const maxTokenLen = 2048

// signer produces and checks "<base64url(json)>.<base64url(hmac)>"
// tokens under one derived key.
type signer struct{ key []byte }

// newSigner derives a key for one purpose from the master key, so a
// token minted for one purpose (a mailed login link) never verifies
// as another (a session cookie), even though both come from the same
// secret.
func newSigner(master []byte, purpose string) signer {
	m := hmac.New(sha256.New, master)
	m.Write([]byte("hblabs-kit/adminauth/" + purpose))
	return signer{key: m.Sum(nil)}
}

func (s signer) mac(payload string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// sign encodes v as JSON and appends its MAC.
func (s signer) sign(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	p := base64.RawURLEncoding.EncodeToString(b)
	return p + "." + base64.RawURLEncoding.EncodeToString(s.mac(p)), nil
}

// verify checks the MAC (constant time) and decodes the payload into
// v. Any malformed or tampered token is false.
func (s signer) verify(token string, v any) bool {
	if len(token) > maxTokenLen {
		return false
	}
	p, sig, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, s.mac(p)) {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}
