package adminauth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileUsers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "users")
	users, err := NewFileUsers(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if u, err := users.Get(ctx, "julia@example.com"); u != nil || err != nil {
		t.Fatalf("empty store: %v %v", u, err)
	}
	if err := users.Update(ctx, "Julia@Example.com", func(u *User) error {
		u.Handle = []byte("handle-1")
		return u.SetPassword("correct horse battery")
	}); err != nil {
		t.Fatal(err)
	}
	_ = users.Update(ctx, "ana@example.com", func(u *User) error { return nil })

	u, err := users.Get(ctx, "julia@example.com")
	if err != nil || u == nil || u.Email != "julia@example.com" || u.Password == "" || u.Created.IsZero() || !u.HasLogin() {
		t.Fatalf("get: %+v %v", u, err)
	}
	if u, _ := users.Get(ctx, "ana@example.com"); u.HasLogin() {
		t.Error("ana has a login")
	}
	if u, _ := users.ByHandle(ctx, []byte("handle-1")); u == nil || u.Email != "julia@example.com" {
		t.Errorf("by handle: %+v", u)
	}
	if u, _ := users.ByHandle(ctx, []byte("nope")); u != nil {
		t.Error("unknown handle found")
	}
	if u, _ := users.ByHandle(ctx, nil); u != nil {
		t.Error("empty handle found")
	}
	all, err := users.List(ctx)
	if err != nil || len(all) != 2 || all[0].Email != "ana@example.com" {
		t.Errorf("list: %+v %v", all, err)
	}

	// Files are private and nothing else is left behind.
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("%d files", len(entries))
	}
	for _, e := range entries {
		fi, _ := e.Info()
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", e.Name(), fi.Mode())
		}
	}

	// An error from fn stores nothing.
	boom := errors.New("boom")
	if err := users.Update(ctx, "julia@example.com", func(u *User) error { u.Password = ""; return boom }); !errors.Is(err, boom) {
		t.Errorf("update err: %v", err)
	}
	if u, _ := users.Get(ctx, "julia@example.com"); u.Password == "" {
		t.Error("aborted update was stored")
	}
	if err := users.Update(ctx, "  ", func(*User) error { return nil }); err == nil {
		t.Error("empty email accepted")
	}
}

func TestUserPasskeyHelpers(t *testing.T) {
	u := &User{Passkeys: []Passkey{{ID: "a", Name: "iPhone"}, {ID: "b", Name: "Mac"}}}
	if !u.RenamePasskey("a", "  Julias   iPhone ") || u.Passkeys[0].Name != "Julias iPhone" {
		t.Errorf("rename: %+v", u.Passkeys[0])
	}
	if !u.RenamePasskey("b", "   ") || u.Passkeys[1].Name != "Mac" {
		t.Errorf("empty rename changed the name: %+v", u.Passkeys[1])
	}
	if u.RenamePasskey("zz", "x") || u.RemovePasskey("zz") {
		t.Error("unknown id matched")
	}
	if !u.RemovePasskey("a") || len(u.Passkeys) != 1 || u.Passkeys[0].ID != "b" {
		t.Errorf("remove: %+v", u.Passkeys)
	}
	if !u.HasLogin() {
		t.Error("one passkey is a login")
	}
	now := time.Now()
	u.Setup = &PendingSetup{Expires: now.Add(time.Minute)}
	if !u.SetupPending(now) || u.SetupPending(now.Add(2*time.Minute)) {
		t.Error("SetupPending")
	}
}
