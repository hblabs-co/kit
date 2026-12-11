package adminauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

// User is one admin account: who it is (Email, the session subject)
// and how it signs in (a password, passkeys, a pending setup link).
type User struct {
	Email string `json:"email"`
	// Handle is the WebAuthn user handle: random bytes, never shown,
	// set by the first passkey registration. A passkey login finds
	// the account by it (Users.ByHandle).
	Handle []byte `json:"handle,omitempty"`
	// Password is an argon2id hash (HashPassword); "" = none.
	Password string `json:"password,omitempty"`
	// PasswordSet is when Password was last set.
	PasswordSet time.Time `json:"passwordSet,omitzero"`
	Passkeys    []Passkey `json:"passkeys,omitempty"`
	// Setup is the pending setup link (SetupLinks), if any.
	Setup   *PendingSetup `json:"setup,omitempty"`
	Created time.Time     `json:"created,omitzero"`
	Updated time.Time     `json:"updated,omitzero"`
}

// Passkey is one registered WebAuthn credential of a User.
type Passkey struct {
	// ID is the credential ID, base64url: stable, safe in URLs and
	// forms (RemovePasskey, RenamePasskey).
	ID string `json:"id"`
	// Name is for people ("iPhone", "iCloud Keychain").
	Name     string    `json:"name"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"lastUsed,omitzero"`
	// Credential is go-webauthn's record (public key, sign count,
	// flags, attestation).
	Credential webauthn.Credential `json:"credential"`
}

// PendingSetup is an issued, unused setup link. Only a hash of the
// link's nonce is kept, so the stored account cannot be turned back
// into a working link.
type PendingSetup struct {
	NonceHash string    `json:"nonceHash"`
	Expires   time.Time `json:"expires"`
	// By is the subject of the session that created the link.
	By      string    `json:"by,omitempty"`
	Created time.Time `json:"created"`
}

// HasLogin reports whether u can sign in on its own: a password or
// at least one passkey.
func (u *User) HasLogin() bool { return u != nil && (u.Password != "" || len(u.Passkeys) > 0) }

// SetupPending reports whether u has an unexpired setup link at now.
func (u *User) SetupPending(now time.Time) bool {
	return u != nil && u.Setup != nil && now.Before(u.Setup.Expires)
}

// SetPassword checks pw against the policy (CheckPassword), hashes it
// and stores the hash in u.
func (u *User) SetPassword(pw string) error {
	if err := CheckPassword(pw); err != nil {
		return err
	}
	h, err := HashPassword(pw)
	if err != nil {
		return err
	}
	u.Password, u.PasswordSet = h, time.Now().UTC().Truncate(time.Second)
	return nil
}

// RemovePasskey drops the passkey with id and reports whether there
// was one.
func (u *User) RemovePasskey(id string) bool {
	n := len(u.Passkeys)
	u.Passkeys = slices.DeleteFunc(u.Passkeys, func(p Passkey) bool { return p.ID == id })
	return len(u.Passkeys) != n
}

// RenamePasskey renames the passkey with id (trimmed, at most
// MaxPasskeyName runes; empty keeps the old name) and reports whether
// there was one.
func (u *User) RenamePasskey(id, name string) bool {
	name = cleanName(name)
	for i := range u.Passkeys {
		if u.Passkeys[i].ID == id {
			if name != "" {
				u.Passkeys[i].Name = name
			}
			return true
		}
	}
	return false
}

// Users stores admin accounts. Implementations must be safe for
// concurrent use; FileUsers is one.
type Users interface {
	// Get returns the account of email (lower-case), or nil without
	// an error when there is none.
	Get(ctx context.Context, email string) (*User, error)
	// ByHandle returns the account with that WebAuthn user handle, or
	// nil without an error.
	ByHandle(ctx context.Context, handle []byte) (*User, error)
	// List returns every account, sorted by email.
	List(ctx context.Context) ([]User, error)
	// Update loads the account of email (a new one with only Email set
	// when there is none), lets fn change it and stores the result
	// atomically. Updates are serialised, so fn always sees the latest
	// state. An error from fn aborts without storing and is returned.
	Update(ctx context.Context, email string, fn func(u *User) error) error
}

// FileUsers is a Users store in a directory: one JSON file per
// account (mode 0600, the directory 0700), named by a hash of the
// address and replaced atomically (write to a temp file, fsync,
// rename). Meant for one process with a few accounts, e.g. on a
// pod's volume; ByHandle and List read the whole directory.
type FileUsers struct {
	dir string
	mu  sync.Mutex
	now func() time.Time
}

// NewFileUsers creates dir (0700) if needed.
func NewFileUsers(dir string) (*FileUsers, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &FileUsers{dir: dir, now: time.Now}, nil
}

func (f *FileUsers) path(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	return filepath.Join(f.dir, hex.EncodeToString(sum[:16])+".json")
}

// Get implements Users.
func (f *FileUsers) Get(_ context.Context, email string) (*User, error) {
	return f.read(f.path(email))
}

func (f *FileUsers) read(p string) (*User, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var u User
	if err := json.Unmarshal(b, &u); err != nil {
		return nil, errors.Join(errors.New("adminauth: "+filepath.Base(p)), err)
	}
	return &u, nil
}

// List implements Users.
func (f *FileUsers) List(_ context.Context) ([]User, error) {
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		return nil, err
	}
	var out []User
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		u, err := f.read(filepath.Join(f.dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if u != nil {
			out = append(out, *u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Email < out[j].Email })
	return out, nil
}

// ByHandle implements Users.
func (f *FileUsers) ByHandle(ctx context.Context, handle []byte) (*User, error) {
	if len(handle) == 0 {
		return nil, nil
	}
	all, err := f.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if bytes.Equal(all[i].Handle, handle) {
			return &all[i], nil
		}
	}
	return nil, nil
}

// Update implements Users.
func (f *FileUsers) Update(_ context.Context, email string, fn func(u *User) error) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return errors.New("adminauth: empty email")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.path(email)
	u, err := f.read(p)
	if err != nil {
		return err
	}
	now := f.now().UTC().Truncate(time.Second)
	if u == nil {
		u = &User{Email: email, Created: now}
	}
	if err := fn(u); err != nil {
		return err
	}
	u.Email, u.Updated = email, now
	b, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, append(b, '\n'))
}

// writeFileAtomic replaces p with data (0600) so readers see the old
// or the new file, never a torn one.
func writeFileAtomic(p string, data []byte) error {
	dir := filepath.Dir(p)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // after a successful rename: no-op
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, p); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil { // persist the rename
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
