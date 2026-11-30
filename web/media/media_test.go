package media

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func sample() *Image {
	return &Image{
		Width: 1600, Height: 900, Color: "#112233", LQIP: "data:image/webp;base64,AAA",
		Variants: []Variant{
			{Width: 400, Height: 225, WebP: "a-400.h.webp", AVIF: "a-400.h.avif"},
			{Width: 1600, Height: 900, WebP: "a-1600.h.webp", AVIF: "a-1600.h.avif"},
		},
		OG: &OGImage{Path: "a-og.h.jpg", Width: 1200, Height: 630},
	}
}

func TestPicture(t *testing.T) {
	html := string(Picture(sample(), PictureOptions{Alt: `Noche "Latina"`, Sizes: "50vw", Class: "x"}))
	for _, want := range []string{
		`<picture class="x">`,
		`<source type="image/avif" srcset="/media/a-400.h.avif 400w, /media/a-1600.h.avif 1600w" sizes="50vw">`,
		`<source type="image/webp" srcset="/media/a-400.h.webp 400w, /media/a-1600.h.webp 1600w"`,
		`src="/media/a-1600.h.webp"`, `width="1600" height="900"`, `alt="Noche &#34;Latina&#34;"`,
		`loading="lazy" decoding="async"`, `url(data:image/webp;base64,AAA)`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in %s", want, html)
		}
	}
	lcp := string(Picture(sample(), PictureOptions{LCP: true}))
	if !strings.Contains(lcp, `fetchpriority="high" loading="eager"`) || strings.Contains(lcp, `loading="lazy"`) || !strings.Contains(lcp, `sizes="100vw"`) {
		t.Errorf("LCP attrs wrong: %s", lcp)
	}
	noAVIF := sample()
	noAVIF.Variants[1].AVIF = ""
	if strings.Contains(string(Picture(noAVIF, PictureOptions{})), "image/avif") {
		t.Error("partial AVIF ladder must not emit an avif source")
	}
	if !strings.Contains(string(Picture(nil, PictureOptions{Alt: "x"})), "data-media-missing") {
		t.Error("missing image placeholder")
	}
	if got := string(Picture(&Image{}, PictureOptions{Alt: `a"b`, Class: "c"})); got != `<span class="c" data-media-missing role="img" aria-label="a&#34;b"></span>` {
		t.Errorf("placeholder = %s", got)
	}
}

func TestRenderer(t *testing.T) {
	r := Renderer{URLPrefix: "/img", FallbackWidth: 300}
	html := string(r.Picture(sample(), PictureOptions{}))
	if !strings.Contains(html, `src="/img/a-400.h.webp"`) || !strings.Contains(html, `srcset="/img/a-400.h.webp 400w, /img/a-1600.h.webp 1600w"`) {
		t.Errorf("custom renderer: %s", html)
	}
	if got := r.URL("/x.webp"); got != "/img/x.webp" {
		t.Errorf("URL = %q", got)
	}
	if got := URL("x.webp"); got != "/media/x.webp" {
		t.Errorf("default URL = %q", got)
	}
	if got := (Renderer{URLPrefix: "https://cdn.test/m/"}).URL("x.webp"); got != "https://cdn.test/m/x.webp" {
		t.Errorf("CDN URL = %q", got)
	}
}

func TestManifestRoundTrip(t *testing.T) {
	m := New()
	m.Images["events/a/cover"] = sample()
	m.Images["events/a/gallery/002"] = sample()
	m.Images["events/a/gallery/001"] = sample()
	raw, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Load(fstest.MapFS{"manifest.json": {Data: raw}}, "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if ids := got.IDsWithPrefix("events/a/gallery/"); len(ids) != 2 || ids[0] != "events/a/gallery/001" {
		t.Errorf("IDsWithPrefix = %v", ids)
	}
	if !got.Has("events/a/cover") || got.Has("nope") || got.Get("nope") != nil {
		t.Error("Has/Get")
	}
	if f := got.Files(); !f["a-og.h.jpg"] || !f["a-400.h.avif"] || len(f) != 5 {
		t.Errorf("Files = %v", f)
	}
	img := got.Get("events/a/cover")
	if v := img.Closest(500); v.Width != 1600 {
		t.Errorf("Closest(500) = %d", v.Width)
	}
	if v := img.Closest(5000); v.Width != 1600 {
		t.Errorf("Closest(5000) = %d", v.Width)
	}
	if v := (&Image{}).Largest(); v != (Variant{}) {
		t.Errorf("Largest of empty = %+v", v)
	}
	empty, err := Load(fstest.MapFS{}, "manifest.json")
	if err != nil || len(empty.Images) != 0 || empty.Version != ManifestVersion {
		t.Error("missing manifest should load empty")
	}
	if _, err := Load(fstest.MapFS{"manifest.json": {Data: []byte(`{`)}}, "manifest.json"); err == nil {
		t.Error("bad JSON must fail")
	}
	noImages, err := Load(fstest.MapFS{"manifest.json": {Data: []byte(`{"version":1}`)}}, "manifest.json")
	if err != nil || noImages.Images == nil {
		t.Errorf("manifest without images: %v %v", noImages, err)
	}
}

func TestLoadVersionMismatch(t *testing.T) {
	fsys := fstest.MapFS{"manifest.json": {Data: []byte(`{"version":99}`)}}
	_, err := Load(fsys, "manifest.json")
	if !errors.Is(err, ErrVersion) || !strings.Contains(err.Error(), "rerun the media build") {
		t.Errorf("default generator: %v", err)
	}
	_, err = Load(fsys, "manifest.json", LoadOptions{Generator: "heylu-media build"})
	if !errors.Is(err, ErrVersion) || !strings.Contains(err.Error(), "rerun heylu-media build") {
		t.Errorf("named generator: %v", err)
	}
}

func TestNilManifest(t *testing.T) {
	var m *Manifest
	if m.Get("x") != nil || m.Has("x") || m.IDsWithPrefix("") != nil || len(m.Files()) != 0 {
		t.Error("nil manifest must behave as empty")
	}
}

// TestFormatCompatibility pins the wire format: a manifest written by
// the heylu.de media build (testdata, ids renamed) decodes and
// re-encodes to the identical bytes.
func TestFormatCompatibility(t *testing.T) {
	want, err := os.ReadFile("testdata/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := Load(os.DirFS("testdata"), "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Images) != 2 || m.Get("events/party-a/cover").OG == nil {
		t.Fatalf("decoded = %+v", m)
	}
	got, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("re-encoded manifest differs from the fixture:\n%s", got)
	}
}

func TestHandler(t *testing.T) {
	fsys := fstest.MapFS{
		"manifest.json":         {Data: []byte(`{"version":1}`)},
		"events/a/cover.h.webp": {Data: []byte("RIFF....WEBP")},
		"events/a/cover.h.avif": {Data: []byte("....ftypavif")},
	}
	mux := http.NewServeMux()
	mux.Handle("/media/", http.StripPrefix("/media/", Handler(fsys)))

	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	rec := get("/media/events/a/cover.h.webp")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != ImmutableCacheControl || rec.Body.String() != "RIFF....WEBP" {
		t.Errorf("webp: %d %v %q", rec.Code, rec.Header(), rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/webp" {
		t.Errorf("webp Content-Type = %q", ct)
	}
	if ct := get("/media/events/a/cover.h.avif").Header().Get("Content-Type"); ct != "image/avif" {
		t.Errorf("avif Content-Type = %q", ct)
	}
	if rec := get("/media/events/a/cover.h.webp", "Range", "bytes=0-3"); rec.Code != http.StatusPartialContent || rec.Body.String() != "RIFF" {
		t.Errorf("range: %d %q", rec.Code, rec.Body.String())
	}
	for _, p := range []string{
		"/media/", "/media/events/", "/media/events/a", "/media/manifest.json",
		"/media/missing.webp", "/media/events/a/cover.h.webp/",
	} {
		if rec := get(p); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", p, rec.Code)
		}
	}

	// ServeMux cleans ".." itself (redirect); without a mux in front
	// the handler refuses it.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = "events/../manifest.json"
	Handler(fsys).ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("dot-dot path = %d, want 404", rec.Code)
	}
}

func TestMerge(t *testing.T) {
	built := New()
	built.Images["a"] = &Image{Width: 1}
	built.Images["b"] = &Image{Width: 1}
	uploads := New()
	uploads.Images["b"] = &Image{Width: 2}
	uploads.Images["c"] = &Image{Width: 2}
	m := Merge(built, nil, uploads)
	if len(m.Images) != 3 || m.Get("a").Width != 1 || m.Get("b").Width != 2 || m.Get("c").Width != 2 || m.Version != ManifestVersion {
		t.Errorf("merged = %+v", m.Images)
	}
	if len(built.Images) != 2 || built.Get("b").Width != 1 {
		t.Error("Merge must not modify its inputs")
	}
}
