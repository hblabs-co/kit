package adminauth

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

type setupEnv struct {
	sl      *SetupLinks
	users   *FileUsers
	allowed map[string]bool
	now     time.Time
}

func newSetupEnv(t *testing.T) *setupEnv {
	t.Helper()
	users, err := NewFileUsers(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &setupEnv{users: users, allowed: map[string]bool{"julia@example.com": true, "ana@example.com": true}, now: time.Now()}
	e.sl = &SetupLinks{
		Sessions: newTestSessions(t), Users: users,
		Allow: func(_ context.Context, email string) bool { return e.allowed[email] },
		URL:   "https://admin.example.com/setup",
		now:   func() time.Time { return e.now },
	}
	return e
}

func tokenFrom(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil || u.Host != "admin.example.com" || u.Path != "/setup" {
		t.Fatalf("link %q", link)
	}
	return u.Query().Get("t")
}

func TestSetupLinkSingleUse(t *testing.T) {
	e := newSetupEnv(t)
	ctx := context.Background()
	link, exp, err := e.sl.Create(ctx, " Julia@Example.com", "link")
	if err != nil {
		t.Fatal(err)
	}
	if d := exp.Sub(e.now); d < DefaultSetupTTL-time.Second || d > DefaultSetupTTL {
		t.Errorf("expiry in %v", d)
	}
	tok := tokenFrom(t, link)
	u, err := e.sl.Check(ctx, tok)
	if err != nil || u.Email != "julia@example.com" || u.Setup.By != "link" {
		t.Fatalf("check: %+v %v", u, err)
	}
	if strings.Contains(string(mustJSON(t, u)), tok) || strings.Contains(string(mustJSON(t, u)), strings.Split(tok, ".")[0]) {
		t.Error("the stored account contains the token")
	}
	// fn's error keeps the link usable.
	boom := errors.New("boom")
	if _, err := e.sl.Use(ctx, tok, func(*User) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("use with failing fn: %v", err)
	}
	email, err := e.sl.Use(ctx, tok, func(u *User) error { return u.SetPassword("correct horse battery") })
	if err != nil || email != "julia@example.com" {
		t.Fatalf("use: %q %v", email, err)
	}
	u, _ = e.users.Get(ctx, email)
	if u.Password == "" || u.Setup != nil {
		t.Errorf("after use: %+v", u)
	}
	// Second use, and Check after use.
	if _, err := e.sl.Use(ctx, tok, nil); !errors.Is(err, ErrInvalidLink) {
		t.Errorf("second use: %v", err)
	}
	if _, err := e.sl.Check(ctx, tok); !errors.Is(err, ErrInvalidLink) {
		t.Errorf("check after use: %v", err)
	}
}

func TestSetupLinkInvalid(t *testing.T) {
	e := newSetupEnv(t)
	ctx := context.Background()
	if _, _, err := e.sl.Create(ctx, "stranger@example.com", "x"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("not allowed: %v", err)
	}
	if _, _, err := e.sl.Create(ctx, "Julia <julia@example.com>", "x"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("display name: %v", err)
	}

	// A newer link replaces the older one.
	l1, _, _ := e.sl.Create(ctx, "julia@example.com", "x")
	l2, _, _ := e.sl.Create(ctx, "julia@example.com", "x")
	if _, err := e.sl.Check(ctx, tokenFrom(t, l1)); !errors.Is(err, ErrInvalidLink) {
		t.Errorf("replaced link: %v", err)
	}
	t2 := tokenFrom(t, l2)
	if _, err := e.sl.Check(ctx, t2); err != nil {
		t.Errorf("newer link: %v", err)
	}

	// Tampered, foreign, garbage.
	for _, bad := range []string{"", "x.y", t2[:len(t2)-2] + "AA", "eyJlbWFpbCI6Imp1bGlhQGV4YW1wbGUuY29tIn0.AAAA"} {
		if _, err := e.sl.Check(ctx, bad); !errors.Is(err, ErrInvalidLink) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// A link of one account does not work for another one's token.
	la, _, _ := e.sl.Create(ctx, "ana@example.com", "x")
	if _, err := e.sl.Use(ctx, tokenFrom(t, la), nil); err != nil {
		t.Errorf("ana: %v", err)
	}

	// Removed from Allow: dead.
	e.allowed["julia@example.com"] = false
	if _, err := e.sl.Check(ctx, t2); !errors.Is(err, ErrInvalidLink) {
		t.Errorf("not allowed any more: %v", err)
	}
	e.allowed["julia@example.com"] = true

	// Expired.
	e.now = e.now.Add(DefaultSetupTTL + time.Minute)
	if _, err := e.sl.Use(ctx, t2, nil); !errors.Is(err, ErrInvalidLink) {
		t.Errorf("expired: %v", err)
	}
}

func TestSetupLinkRevoke(t *testing.T) {
	e := newSetupEnv(t)
	ctx := context.Background()
	l, _, _ := e.sl.Create(ctx, "julia@example.com", "x")
	if err := e.sl.Revoke(ctx, "julia@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sl.Check(ctx, tokenFrom(t, l)); !errors.Is(err, ErrInvalidLink) {
		t.Errorf("revoked: %v", err)
	}
	if err := e.sl.Revoke(ctx, "nobody@example.com"); err != nil {
		t.Errorf("revoke without account: %v", err)
	}
	if u, _ := e.users.Get(ctx, "nobody@example.com"); u != nil {
		t.Error("revoke created an account")
	}
	if _, _, err := (&SetupLinks{}).Create(ctx, "julia@example.com", ""); err == nil {
		t.Error("misconfigured Create")
	}
}
