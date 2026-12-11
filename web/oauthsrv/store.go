package oauthsrv

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"
)

// Store is the blob storage behind a Server: a flat namespace of
// slash-separated names. A directory of files (written atomically) or
// an object store fits; MemoryStore is the in-process one.
type Store interface {
	// Read returns the blob; an error wrapping fs.ErrNotExist when
	// there is none.
	Read(name string) ([]byte, error)
	// Write replaces the blob atomically.
	Write(name string, data []byte) error
	// Remove deletes the blob; a missing blob is not an error.
	Remove(name string) error
	// List returns every blob name below prefix, sorted.
	List(prefix string) ([]string, error)
}

// MemoryStore is a Store in memory (tests, or a server that may forget
// every connection at restart). Safe for concurrent use.
type MemoryStore struct {
	mu sync.Mutex
	m  map[string][]byte
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{m: map[string][]byte{}} }

// Read implements Store.
func (s *MemoryStore) Read(name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.m[name]
	if !ok {
		return nil, fmt.Errorf("oauthsrv: %s: %w", name, fs.ErrNotExist)
	}
	return slices.Clone(b), nil
}

// Write implements Store.
func (s *MemoryStore) Write(name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[name] = slices.Clone(data)
	return nil
}

// Remove implements Store.
func (s *MemoryStore) Remove(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, name)
	return nil
}

// List implements Store.
func (s *MemoryStore) List(prefix string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.m {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Blob names.
const (
	clientsPrefix = "clients/"
	grantsPrefix  = "grants/"
	jsonExt       = ".json"
)

// Client is a registered client (RFC 7591).
type Client struct {
	ID string `json:"client_id"`
	// SecretHash is the SHA-256 of the client secret; "" for a public
	// client.
	SecretHash   string    `json:"secret_hash,omitempty"`
	Name         string    `json:"client_name"`
	URI          string    `json:"client_uri,omitempty"`
	RedirectURIs []string  `json:"redirect_uris"`
	AuthMethod   string    `json:"token_endpoint_auth_method"`
	GrantTypes   []string  `json:"grant_types,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	SoftwareID   string    `json:"software_id,omitempty"`
	Created      time.Time `json:"created"`
}

// Public reports whether the client authenticates without a secret.
func (c *Client) Public() bool { return c.AuthMethod == AuthNone }

// token is one issued token, by hash.
type token struct {
	Hash    string    `json:"hash,omitempty"`
	Expires time.Time `json:"expires,omitzero"`
}

func (t token) valid(hash string, now time.Time) bool {
	return t.Hash != "" && t.Hash == hash && now.Before(t.Expires)
}

// grant is one consent as stored: a subject allowed a client, with the
// tokens it currently holds.
type grant struct {
	ID         string            `json:"id"`
	ClientID   string            `json:"client_id"`
	ClientName string            `json:"client_name"`
	ClientURI  string            `json:"client_uri,omitempty"`
	Redirect   string            `json:"redirect_uri"`
	Subject    string            `json:"subject"`
	Scopes     []string          `json:"scopes"`
	Resource   string            `json:"resource"`
	Extra      map[string]string `json:"extra,omitempty"`
	Created    time.Time         `json:"created"`
	LastUsed   time.Time         `json:"last_used"`

	Access      token `json:"access"`
	PrevAccess  token `json:"prev_access,omitzero"`
	Refresh     token `json:"refresh"`
	PrevRefresh token `json:"prev_refresh,omitzero"` // the rotated one, during the grace period
	// Rotated is when the refresh token was last rotated; a reuse of
	// an older one revokes the grant.
	Rotated time.Time `json:"rotated,omitzero"`
}

// Grant describes one consent for the app (connected apps page).
type Grant struct {
	ID         string
	ClientID   string
	ClientName string
	// ClientURI is the client's homepage, if it registered one.
	ClientURI string
	// RedirectHost is the host the client receives codes at
	// ("claude.ai", "localhost"): a hint at who the client is.
	RedirectHost string
	Subject      string
	Scopes       []string
	Resource     string
	Extra        map[string]string
	Created      time.Time
	LastUsed     time.Time
	// Expires is when the grant lapses unless the client refreshes.
	Expires time.Time
}

func (g *grant) public() Grant {
	return Grant{
		ID: g.ID, ClientID: g.ClientID, ClientName: g.ClientName, ClientURI: g.ClientURI,
		RedirectHost: hostOf(g.Redirect), Subject: g.Subject, Scopes: slices.Clone(g.Scopes),
		Resource: g.Resource, Extra: cloneMap(g.Extra), Created: g.Created, LastUsed: g.LastUsed,
		Expires: g.Refresh.Expires,
	}
}

func cloneMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
