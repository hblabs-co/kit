package oauthsrv

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hblabs-co/kit/core/log"
)

// Registration limits.
const (
	maxRegisterBody  = 32 << 10
	maxRedirectURIs  = 10
	maxClientNameLen = 100
)

// registration is the RFC 7591 client metadata the server reads; other
// fields are accepted and ignored.
type registration struct {
	RedirectURIs  []string `json:"redirect_uris"`
	ClientName    string   `json:"client_name"`
	ClientURI     string   `json:"client_uri"`
	AuthMethod    string   `json:"token_endpoint_auth_method"`
	GrantTypes    []string `json:"grant_types"`
	ResponseTypes []string `json:"response_types"`
	Scope         string   `json:"scope"`
	SoftwareID    string   `json:"software_id"`
}

// registered is the RFC 7591 section 3.2.1 response.
type registered struct {
	ClientID              string   `json:"client_id"`
	ClientSecret          string   `json:"client_secret,omitempty"`
	ClientIDIssuedAt      int64    `json:"client_id_issued_at"`
	ClientSecretExpiresAt *int64   `json:"client_secret_expires_at,omitempty"`
	RedirectURIs          []string `json:"redirect_uris"`
	ClientName            string   `json:"client_name"`
	ClientURI             string   `json:"client_uri,omitempty"`
	AuthMethod            string   `json:"token_endpoint_auth_method"`
	GrantTypes            []string `json:"grant_types"`
	ResponseTypes         []string `json:"response_types"`
	Scope                 string   `json:"scope,omitempty"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.allow(r) {
		writeOAuthError(w, errf(http.StatusTooManyRequests, "slow_down", "too many registrations"))
		return
	}
	var m registration
	r.Body = http.MaxBytesReader(w, r.Body, maxRegisterBody)
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		writeOAuthError(w, errf(http.StatusBadRequest, "invalid_client_metadata", "malformed JSON"))
		return
	}
	c, e := s.newClient(m)
	if e != nil {
		writeOAuthError(w, e)
		return
	}
	var secret string
	if !c.Public() {
		var err error
		if secret, err = newSecret(); err != nil {
			writeOAuthError(w, errf(http.StatusInternalServerError, "server_error", ""))
			return
		}
		c.SecretHash = hash(secret)
	}
	if err := s.addClient(c); err != nil {
		log.Error("oauthsrv: save client", "err", err)
		writeOAuthError(w, errf(http.StatusInternalServerError, "server_error", ""))
		return
	}
	log.Info("oauthsrv: client registered", "client", c.ID, "client_name", c.Name, "redirect_uris", c.RedirectURIs, "auth", c.AuthMethod)
	resp := registered{
		ClientID: c.ID, ClientSecret: secret, ClientIDIssuedAt: c.Created.Unix(), RedirectURIs: c.RedirectURIs,
		ClientName: c.Name, ClientURI: c.URI, AuthMethod: c.AuthMethod, GrantTypes: c.GrantTypes,
		ResponseTypes: []string{"code"}, Scope: c.Scope,
	}
	if secret != "" {
		never := int64(0)
		resp.ClientSecretExpiresAt = &never
	}
	writeJSON(w, http.StatusCreated, resp)
}

// newClient validates the metadata (RFC 7591 section 2).
func (s *Server) newClient(m registration) (*Client, *oauthError) {
	bad := func(code, msg string) (*Client, *oauthError) {
		return nil, errf(http.StatusBadRequest, code, "%s", msg)
	}
	if len(m.RedirectURIs) == 0 || len(m.RedirectURIs) > maxRedirectURIs {
		return bad("invalid_redirect_uri", "between 1 and 10 redirect_uris are required")
	}
	for _, u := range m.RedirectURIs {
		if !validRedirectURI(u) {
			return bad("invalid_redirect_uri", "redirect URIs must be https, or http on a loopback host, without fragment: "+u)
		}
	}
	switch m.AuthMethod {
	case "":
		m.AuthMethod = AuthSecretBasic // RFC 7591 default
	case AuthNone, AuthSecretPost, AuthSecretBasic:
	default:
		return bad("invalid_client_metadata", "unsupported token_endpoint_auth_method")
	}
	if len(m.GrantTypes) == 0 {
		m.GrantTypes = []string{"authorization_code", "refresh_token"}
	}
	for _, g := range m.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			return bad("invalid_client_metadata", "unsupported grant type "+g)
		}
	}
	for _, rt := range m.ResponseTypes {
		if rt != "code" {
			return bad("invalid_client_metadata", "unsupported response type "+rt)
		}
	}
	name := strings.Join(strings.Fields(m.ClientName), " ")
	if name == "" {
		name = hostOf(m.RedirectURIs[0])
	}
	if utf8.RuneCountInString(name) > maxClientNameLen {
		name = string([]rune(name)[:maxClientNameLen])
	}
	uri := ""
	if strings.HasPrefix(m.ClientURI, "https://") && len(m.ClientURI) < 512 {
		uri = m.ClientURI
	}
	id, err := newID()
	if err != nil {
		return nil, errf(http.StatusInternalServerError, "server_error", "")
	}
	return &Client{
		ID: id, Name: name, URI: uri, RedirectURIs: slices.Clone(m.RedirectURIs), AuthMethod: m.AuthMethod,
		GrantTypes: m.GrantTypes, Scope: m.Scope, SoftwareID: m.SoftwareID, Created: s.o.Now(),
	}, nil
}

// addClient saves c; beyond MaxClients it drops the oldest clients
// without a grant first.
func (s *Server) addClient(c *Client) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.clients) >= s.o.MaxClients {
		used := map[string]bool{}
		for _, g := range s.grants {
			used[g.ClientID] = true
		}
		var idle []*Client
		for _, x := range s.clients {
			if !used[x.ID] {
				idle = append(idle, x)
			}
		}
		slices.SortFunc(idle, func(a, b *Client) int { return a.Created.Compare(b.Created) })
		for _, x := range idle {
			if len(s.clients) < s.o.MaxClients {
				break
			}
			if err := s.o.Store.Remove(clientsPrefix + x.ID + jsonExt); err != nil {
				return err
			}
			delete(s.clients, x.ID)
		}
	}
	if err := s.writeJSON(clientsPrefix+c.ID+jsonExt, c); err != nil {
		return err
	}
	s.clients[c.ID] = c
	return nil
}
