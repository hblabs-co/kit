package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/hblabs-co/kit/web/uikit"
)

func fixture() Source {
	return Source{
		Version: "9.9.9",
		Icons: []Icon{
			{Name: "zeta", Body: `<path d="M1 1"/>`, Tags: []string{"last", "page down"}},
			{Name: "alpha", Body: `<circle cx="12" cy="12" r="1" fill="currentColor"/>`, Tags: []string{"first", "🎉"}},
		},
		Aliases: map[string]string{"alpha-old": "alpha"},
		License: []byte("ISC License\n"),
	}
}

// TestBuild_Deterministic — the same input yields byte-identical files
// regardless of input order, and the Go output is gofmt-clean.
func TestBuild_Deterministic(t *testing.T) {
	a, err := Build(fixture())
	if err != nil {
		t.Fatal(err)
	}
	src := fixture()
	src.Icons[0], src.Icons[1] = src.Icons[1], src.Icons[0]
	b, err := Build(src)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.GoSource, b.GoSource) || !bytes.Equal(a.Index, b.Index) || !bytes.Equal(a.Sprite, b.Sprite) {
		t.Fatal("Build output depends on input order")
	}
	for _, want := range []string{`LucideVersion = "9.9.9"`, `"alpha": `, `"alpha-old": "alpha"`, "DO NOT EDIT"} {
		if !strings.Contains(string(a.GoSource), want) {
			t.Errorf("Go source missing %q", want)
		}
	}
	if got := string(a.Index); !strings.HasPrefix(got, `{"version":"9.9.9","icons":[["alpha","first,🎉"],["zeta","last,page down"]],"aliases":{"alpha-old":"alpha"}}`) {
		t.Errorf("index = %s", got)
	}
	if !strings.Contains(string(a.Sprite), `<symbol id="alpha" viewBox="0 0 24 24"><circle`) ||
		!strings.Contains(string(a.Sprite), `<symbol id="alpha-old" viewBox="0 0 24 24"><use href="#alpha"/></symbol>`) {
		t.Errorf("sprite = %s", a.Sprite)
	}
}

func TestBuild_Rejects(t *testing.T) {
	cases := map[string]func(*Source){
		"empty body":    func(s *Source) { s.Icons[0].Body = " " },
		"duplicate":     func(s *Source) { s.Icons[1].Name = "zeta" },
		"comma tag":     func(s *Source) { s.Icons[0].Tags = []string{"a,b"} },
		"dangling":      func(s *Source) { s.Aliases["x"] = "nope" },
		"shadowing":     func(s *Source) { s.Aliases["zeta"] = "alpha" },
		"backtick body": nil,
	}
	for name, mut := range cases {
		src := fixture()
		if mut == nil {
			// Not an error: a backtick falls back to a quoted literal.
			src.Icons[0].Body = "<path d=\"`\"/>"
			o, err := Build(src)
			if err != nil || !strings.Contains(string(o.GoSource), `"<path d=\"`+"`"+`\"/>"`) {
				t.Errorf("%s: err=%v", name, err)
			}
			continue
		}
		mut(&src)
		if _, err := Build(src); err == nil {
			t.Errorf("%s: Build accepted invalid input", name)
		}
	}
}

func TestInnerSVG(t *testing.T) {
	in := `<!-- @license x -->
<svg class="lucide" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">
  <path d="M1 1 &amp; 2" />
  <g opacity=".5">
    <circle cx="1" cy="2" r="3" />
  </g>
</svg>`
	got, err := innerSVG([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := `<path d="M1 1 &amp; 2"/><g opacity=".5"><circle cx="1" cy="2" r="3"/></g>`
	if got != want {
		t.Errorf("innerSVG =\n%s\nwant\n%s", got, want)
	}
	if _, err := innerSVG([]byte(`<svg></svg>`)); err == nil {
		t.Error("empty svg accepted")
	}
	if _, err := innerSVG([]byte(`<div><p/></div>`)); err == nil {
		t.Error("non-svg root accepted")
	}
}

// TestBuild_FixedPointOnCommittedOutput is the idempotence check on
// the real data, without network: rebuild a Source from what is
// committed (the Go catalog plus the index) and Build must reproduce
// the committed files byte for byte. A hand edit to any generated
// file, or a generator change that was not re-run, fails here.
func TestBuild_FixedPointOnCommittedOutput(t *testing.T) {
	rawIndex, err := fs.ReadFile(uikit.FS, "icons/lucide-index.json")
	if err != nil {
		t.Fatal(err)
	}
	var ix index
	if err := json.Unmarshal(rawIndex, &ix); err != nil {
		t.Fatal(err)
	}
	license, err := fs.ReadFile(uikit.FS, "icons/LICENSE-lucide.txt")
	if err != nil {
		t.Fatal(err)
	}
	src := Source{Version: uikit.LucideVersion, Aliases: ix.Aliases, License: license}
	if len(ix.Aliases) != len(uikit.LucideAliases) {
		t.Errorf("index has %d aliases, LucideAliases %d", len(ix.Aliases), len(uikit.LucideAliases))
	}
	for _, e := range ix.Icons {
		var tags []string
		if e[1] != "" {
			tags = strings.Split(e[1], ",")
		}
		src.Icons = append(src.Icons, Icon{Name: e[0], Body: uikit.LucideSet[e[0]], Tags: tags})
	}
	o, err := Build(src)
	if err != nil {
		t.Fatal(err)
	}
	goSrc, err := os.ReadFile("../../../lucide_data.go")
	if err != nil {
		t.Fatal(err)
	}
	sprite, err := fs.ReadFile(uikit.FS, "icons/lucide-sprite.svg")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(o.GoSource, goSrc) {
		t.Error("lucide_data.go is not what the generator produces; run go generate in web/uikit")
	}
	if !bytes.Equal(o.Index, rawIndex) {
		t.Error("lucide-index.json is not what the generator produces")
	}
	if !bytes.Equal(o.Sprite, sprite) {
		t.Error("lucide-sprite.svg is not what the generator produces")
	}
}

func TestVerify(t *testing.T) {
	if err := verify([]byte("not the tarball")); err == nil {
		t.Error("verify accepted a wrong tarball")
	}
}
