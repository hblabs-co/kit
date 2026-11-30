package uikit

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
)

// lucideIndex mirrors assets/icons/lucide-index.json.
type lucideIndex struct {
	Version string            `json:"version"`
	Icons   [][2]string       `json:"icons"`
	Aliases map[string]string `json:"aliases"`
}

func readLucideIndex(t *testing.T) lucideIndex {
	t.Helper()
	raw, err := fs.ReadFile(FS, "icons/lucide-index.json")
	if err != nil {
		t.Fatalf("read icons/lucide-index.json: %v", err)
	}
	var ix lucideIndex
	if err := json.Unmarshal(raw, &ix); err != nil {
		t.Fatalf("parse lucide-index.json: %v", err)
	}
	return ix
}

// TestLucideSet_Catalog pins the size of the vendored release and the
// icons the HB Labs sites are known to want.
func TestLucideSet_Catalog(t *testing.T) {
	if LucideVersion != "1.73.0" {
		t.Errorf("LucideVersion = %q; update this test with the bump", LucideVersion)
	}
	if n := len(LucideSet); n != 2055 {
		t.Errorf("len(LucideSet) = %d, want 2055 for lucide %s", n, LucideVersion)
	}
	if n := len(LucideAliases); n < 100 {
		t.Errorf("len(LucideAliases) = %d, expected the deprecated-name table", n)
	}
	// "music" is a deprecated name since Lucide 1.x (now
	// "eighth-notes"); it must keep resolving through LucideAliases.
	if LucideAliases["music"] != "eighth-notes" {
		t.Errorf(`LucideAliases["music"] = %q, want eighth-notes`, LucideAliases["music"])
	}
	for _, name := range []string{"party-popper", "music", "mic", "camera", "lightbulb", "speaker", "users", "calendar"} {
		body, ok := lucideBody(name)
		if !ok {
			t.Errorf("Lucide does not resolve %q", name)
			continue
		}
		if !strings.HasPrefix(body, "<") || strings.Contains(body, "<svg") || strings.Contains(body, "class=") {
			t.Errorf("LucideSet[%q] is not bare inner markup: %s", name, body)
		}
	}
	for name, body := range LucideSet {
		if strings.TrimSpace(body) == "" {
			t.Errorf("LucideSet[%q] is empty", name)
		}
	}
	for alias, canonical := range LucideAliases {
		if _, ok := LucideSet[canonical]; !ok {
			t.Errorf("alias %q -> %q: target missing", alias, canonical)
		}
		if _, ok := LucideSet[alias]; ok {
			t.Errorf("alias %q shadows a canonical icon", alias)
		}
	}
}

// TestIcon_IconSetWinsOverLucide — every existing IconSet name keeps
// rendering its own markup even where Lucide has the same name
// ("users", "calendar", …), so adding Lucide changes no live page.
func TestIcon_IconSetWinsOverLucide(t *testing.T) {
	for name, body := range IconSet {
		got := string(Icon(name, 16))
		if !strings.Contains(got, body) {
			t.Errorf("Icon(%q) no longer renders the IconSet body", name)
		}
	}
}

// TestIcon_ResolvesLucide — names only Lucide knows, and deprecated
// Lucide names, render through the same wrapper.
func TestIcon_ResolvesLucide(t *testing.T) {
	got := string(Icon("party-popper", 20))
	if !strings.Contains(got, `width="20"`) || !strings.Contains(got, LucideSet["party-popper"]) {
		t.Errorf("Icon(party-popper) = %s", got)
	}
	for alias, canonical := range LucideAliases {
		if _, inIconSet := IconSet[alias]; inIconSet {
			continue
		}
		if got := string(Icon(alias, 16)); !strings.Contains(got, LucideSet[canonical]) {
			t.Errorf("Icon(%q) did not resolve to %q", alias, canonical)
		}
		break // one is enough; the table itself is checked above
	}
	if got := Icon("not-an-icon-anywhere", 16); got != "" {
		t.Errorf("unknown name rendered %q", got)
	}
}

// TestWithLucide — base wins, Lucide and its aliases fill the rest,
// base is left untouched.
func TestWithLucide(t *testing.T) {
	base := map[string]string{"users": "<mine/>", "custom": "<c/>"}
	got := WithLucide(base)
	if got["users"] != "<mine/>" || got["custom"] != "<c/>" {
		t.Error("base entries must override Lucide")
	}
	if got["party-popper"] != LucideSet["party-popper"] {
		t.Error("Lucide icon missing from merged catalog")
	}
	for alias, canonical := range LucideAliases {
		if got[alias] != LucideSet[canonical] {
			t.Errorf("alias %q missing from merged catalog", alias)
		}
	}
	if len(base) != 2 {
		t.Error("WithLucide mutated base")
	}
	all := AllIcons()
	for name, body := range IconSet {
		if all[name] != body {
			t.Errorf("AllIcons()[%q] differs from IconSet", name)
		}
	}
	if len(all) < len(LucideSet)+len(LucideAliases) {
		t.Errorf("AllIcons has %d entries", len(all))
	}
}

// TestLucideAssets_MatchCatalog — the browser index and sprite list
// exactly the Go catalog's icons, and the license ships next to them.
func TestLucideAssets_MatchCatalog(t *testing.T) {
	ix := readLucideIndex(t)
	if ix.Version != LucideVersion {
		t.Errorf("index version %q != LucideVersion %q", ix.Version, LucideVersion)
	}
	if len(ix.Icons) != len(LucideSet) {
		t.Errorf("index has %d icons, LucideSet %d", len(ix.Icons), len(LucideSet))
	}
	sprite, err := fs.ReadFile(FS, "icons/lucide-sprite.svg")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ix.Icons {
		body, ok := LucideSet[e[0]]
		if !ok {
			t.Errorf("index icon %q not in LucideSet", e[0])
			continue
		}
		sym := `<symbol id="` + e[0] + `" viewBox="0 0 24 24">` + body + `</symbol>`
		if !strings.Contains(string(sprite), sym) {
			t.Errorf("sprite symbol for %q missing or differs", e[0])
		}
	}
	for alias, canonical := range LucideAliases {
		if ix.Aliases[alias] != canonical {
			t.Errorf("index alias %q = %q, want %q", alias, ix.Aliases[alias], canonical)
		}
		if !strings.Contains(string(sprite), `<symbol id="`+alias+`" viewBox="0 0 24 24"><use href="#`+canonical+`"/></symbol>`) {
			t.Errorf("sprite alias symbol %q missing", alias)
		}
	}
	lic, err := fs.ReadFile(FS, "icons/LICENSE-lucide.txt")
	if err != nil || !strings.Contains(string(lic), "ISC License") {
		t.Errorf("LICENSE-lucide.txt missing or not ISC: %v", err)
	}
}
