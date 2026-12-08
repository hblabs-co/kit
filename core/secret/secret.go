// Package secret seals secrets before they reach a store (envelope
// encryption: a random data key per value, wrapped by a master key the
// service gets from its environment), and hashes tokens that are only ever
// verified.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

type Sealer interface {
	Seal(plain []byte) (string, error)
	Open(sealed string) ([]byte, error)
}

const prefix = "v1."

type aesSealer struct{ master cipher.AEAD }

// New takes the master key as 32 bytes in base64 (std or url) or hex.
// Generate one with: openssl rand -base64 32
func New(masterKey string) (Sealer, error) {
	key, err := decodeKey(masterKey)
	if err != nil {
		return nil, err
	}
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	return &aesSealer{master: aead}, nil
}

func decodeKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, dec := range []func(string) ([]byte, error){
		base64.StdEncoding.DecodeString, base64.RawStdEncoding.DecodeString,
		base64.URLEncoding.DecodeString, base64.RawURLEncoding.DecodeString, hex.DecodeString,
	} {
		if b, err := dec(s); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	return nil, errors.New("secret: master key must be 32 bytes in base64 or hex")
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func seal(a cipher.AEAD, plain []byte) ([]byte, error) {
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return a.Seal(nonce, nonce, plain, nil), nil
}

func open(a cipher.AEAD, box []byte) ([]byte, error) {
	if len(box) < a.NonceSize() {
		return nil, errors.New("secret: sealed value too short")
	}
	return a.Open(nil, box[:a.NonceSize()], box[a.NonceSize():], nil)
}

func (s *aesSealer) Seal(plain []byte) (string, error) {
	dataKey := make([]byte, 32)
	if _, err := rand.Read(dataKey); err != nil {
		return "", err
	}
	wrapped, err := seal(s.master, dataKey)
	if err != nil {
		return "", err
	}
	da, err := gcm(dataKey)
	if err != nil {
		return "", err
	}
	box, err := seal(da, plain)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	return prefix + enc.EncodeToString(wrapped) + "." + enc.EncodeToString(box), nil
}

func (s *aesSealer) Open(sealed string) ([]byte, error) {
	parts := strings.Split(strings.TrimPrefix(sealed, prefix), ".")
	if !strings.HasPrefix(sealed, prefix) || len(parts) != 2 {
		return nil, errors.New("secret: unknown sealed format")
	}
	enc := base64.RawURLEncoding
	wrapped, err1 := enc.DecodeString(parts[0])
	box, err2 := enc.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return nil, errors.New("secret: sealed value is not base64")
	}
	dataKey, err := open(s.master, wrapped)
	if err != nil {
		return nil, fmt.Errorf("secret: wrong master key or corrupt value: %w", err)
	}
	da, err := gcm(dataKey)
	if err != nil {
		return nil, err
	}
	return open(da, box)
}

// Hash is for tokens a service only ever verifies (refresh tokens, worker
// credentials, enrol tokens). The inputs are high-entropy random strings,
// so a plain SHA-256 is enough.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func HashEqual(hash, token string) bool {
	return subtle.ConstantTimeCompare([]byte(hash), []byte(Hash(token))) == 1
}

// Token returns n random bytes as url-safe base64.
func Token(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
