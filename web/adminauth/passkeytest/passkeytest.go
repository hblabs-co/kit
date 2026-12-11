// Package passkeytest is a software WebAuthn authenticator for tests
// of passkey flows (adminauth.Passkeys or any go-webauthn relying
// party): it answers the options JSON a server sends for
// navigator.credentials.create/get with the JSON a browser would post
// back, signing with ES256 keys it keeps in memory. Attestation
// "none", user presence and verification always set, discoverable
// credentials (the user handle is returned on login).
//
//	auth := passkeytest.New("https://admin.example.com")
//	resp, err := auth.Create(creationOptionsJSON) // {"publicKey": {…}}
//	…
//	resp, err = auth.Get(requestOptionsJSON)
//
// Not for production: keys live in memory and nothing is protected.
package passkeytest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// Authenticator data flags (WebAuthn §6.1).
const (
	flagUP = 0x01
	flagUV = 0x04
	flagBE = 0x08
	flagBS = 0x10
	flagAT = 0x40
)

// Authenticator is a software authenticator for one origin. Safe for
// concurrent use.
type Authenticator struct {
	origin string
	// AAGUID is reported at registration (zero by default).
	AAGUID [16]byte
	// Synced sets the backup flags (BE, BS) like a synced passkey
	// (iCloud Keychain, Google Password Manager).
	Synced bool

	mu    sync.Mutex
	creds []*credential
}

type credential struct {
	id, userHandle []byte
	rpID           string
	key            *ecdsa.PrivateKey
	count          uint32
}

// New returns an authenticator that reports origin as the page's
// origin ("https://admin.example.com"); a test of a wrong origin uses
// a second one.
func New(origin string) *Authenticator { return &Authenticator{origin: origin} }

// Len is the number of credentials it holds.
func (a *Authenticator) Len() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.creds)
}

var b64 = base64.RawURLEncoding

// decode reads base64url with or without padding.
func decode(s string) ([]byte, error) {
	if b, err := b64.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

type descriptor struct {
	ID string `json:"id"`
}

type creationOptions struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		Exclude []descriptor `json:"excludeCredentials"`
	} `json:"publicKey"`
}

type requestOptions struct {
	PublicKey struct {
		Challenge string       `json:"challenge"`
		RPID      string       `json:"rpId"`
		Allow     []descriptor `json:"allowCredentials"`
	} `json:"publicKey"`
}

func (a *Authenticator) clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": a.origin, "crossOrigin": false})
	return b
}

func (a *Authenticator) flags() byte {
	f := byte(flagUP | flagUV)
	if a.Synced {
		f |= flagBE | flagBS
	}
	return f
}

// Create answers creation options ({"publicKey": …}) with a new
// credential: the PublicKeyCredential JSON (registration response).
// A credential in excludeCredentials that it holds fails, like a
// browser's InvalidStateError.
func (a *Authenticator) Create(options []byte) ([]byte, error) {
	var o creationOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return nil, err
	}
	pk := o.PublicKey
	if pk.Challenge == "" || pk.RP.ID == "" || pk.User.ID == "" {
		return nil, errors.New("passkeytest: options lack challenge, rp.id or user.id")
	}
	handle, err := decode(pk.User.ID)
	if err != nil {
		return nil, fmt.Errorf("passkeytest: user.id: %w", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ex := range pk.Exclude {
		for _, c := range a.creds {
			if c.rpID == pk.RP.ID && b64.EncodeToString(c.id) == trimPad(ex.ID) {
				return nil, errors.New("passkeytest: InvalidStateError (credential excluded)")
			}
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	c := &credential{id: make([]byte, 32), userHandle: handle, rpID: pk.RP.ID, key: key}
	_, _ = rand.Read(c.id)
	// One discoverable credential per user handle and RP: a new one
	// replaces the old, as platform authenticators do.
	a.creds = slices.DeleteFunc(a.creds, func(x *credential) bool {
		return x.rpID == c.rpID && string(x.userHandle) == string(c.userHandle)
	})
	a.creds = append(a.creds, c)

	ecdh, err := key.PublicKey.ECDH()
	if err != nil {
		return nil, err
	}
	raw := ecdh.Bytes() // 0x04 | X | Y
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: raw[1:33], -3: raw[33:65]})
	if err != nil {
		return nil, err
	}
	rpHash := sha256.Sum256([]byte(pk.RP.ID))
	auth := append([]byte{}, rpHash[:]...)
	auth = append(auth, a.flags()|flagAT)
	auth = binary.BigEndian.AppendUint32(auth, c.count)
	auth = append(auth, a.AAGUID[:]...)
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(c.id)))
	auth = append(auth, c.id...)
	auth = append(auth, cose...)
	att, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": auth})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"id":                      b64.EncodeToString(c.id),
		"rawId":                   b64.EncodeToString(c.id),
		"type":                    "public-key",
		"authenticatorAttachment": "platform",
		"clientExtensionResults":  map[string]any{},
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(a.clientData("webauthn.create", pk.Challenge)),
			"attestationObject": b64.EncodeToString(att),
			"transports":        []string{"internal", "hybrid"},
		},
	})
}

// Get answers request options ({"publicKey": …}) with an assertion by
// the first credential for the RP ID (one of allowCredentials, if the
// options name any). Without one it fails, like a browser's
// NotAllowedError.
func (a *Authenticator) Get(options []byte) ([]byte, error) {
	var o requestOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return nil, err
	}
	pk := o.PublicKey
	if pk.Challenge == "" || pk.RPID == "" {
		return nil, errors.New("passkeytest: options lack challenge or rpId")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var c *credential
	for _, x := range a.creds {
		if x.rpID != pk.RPID {
			continue
		}
		if len(pk.Allow) > 0 && !slices.ContainsFunc(pk.Allow, func(d descriptor) bool { return trimPad(d.ID) == b64.EncodeToString(x.id) }) {
			continue
		}
		c = x
		break
	}
	if c == nil {
		return nil, errors.New("passkeytest: NotAllowedError (no credential for this RP)")
	}
	c.count++
	rpHash := sha256.Sum256([]byte(pk.RPID))
	auth := append([]byte{}, rpHash[:]...)
	auth = append(auth, a.flags())
	auth = binary.BigEndian.AppendUint32(auth, c.count)
	cd := a.clientData("webauthn.get", pk.Challenge)
	cdHash := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, auth...), cdHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, c.key, digest[:])
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"id":                      b64.EncodeToString(c.id),
		"rawId":                   b64.EncodeToString(c.id),
		"type":                    "public-key",
		"authenticatorAttachment": "platform",
		"clientExtensionResults":  map[string]any{},
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(cd),
			"authenticatorData": b64.EncodeToString(auth),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(c.userHandle),
		},
	})
}

func trimPad(s string) string {
	for len(s) > 0 && s[len(s)-1] == '=' {
		s = s[:len(s)-1]
	}
	return s
}
