package og

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/math/fixed"
)

// testPhoto is a deterministic gradient so crops are observable.
func testPhoto(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), 0x80, 0xff})
		}
	}
	return img
}

func solid(w, h int, c color.Color) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill(img, img.Bounds(), c)
	return img
}

func brandTheme(t *testing.T) Theme {
	t.Helper()
	th, err := NewTheme(ThemeOptions{
		Display: gobold.TTF, Label: gobold.TTF, Body: goregular.TTF,
		Palette: Palette{
			Background: color.White,
			Surface:    color.RGBA{0xff, 0xf8, 0xf5, 0xff},
			Title:      color.RGBA{0x1a, 0x12, 0x65, 0xff},
			Accent:     color.RGBA{0xdb, 0x00, 0x7e, 0xff},
		},
		Logo:     solid(300, 100, color.RGBA{0x1a, 0x12, 0x65, 0xff}),
		Mark:     solid(200, 260, color.RGBA{0xdb, 0x00, 0x7e, 0xff}),
		Wordmark: solid(240, 100, color.RGBA{0x1a, 0x12, 0x65, 0xff}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func photoGen(t *testing.T, photos map[string]image.Image) *Generator {
	t.Helper()
	g, err := New(Options{
		Themes: map[string]Theme{"brand": brandTheme(t)},
		Photos: func(_ context.Context, id string) (image.Image, error) {
			if img, ok := photos[id]; ok {
				return img, nil
			}
			return nil, errors.New("no such photo")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func decode(t *testing.T, b []byte, ctype string) image.Image {
	t.Helper()
	var (
		img image.Image
		err error
	)
	switch ctype {
	case jpegContentType:
		img, err = jpeg.Decode(bytes.NewReader(b))
	default:
		img, err = png.Decode(bytes.NewReader(b))
	}
	if err != nil {
		t.Fatalf("decode %s: %v", ctype, err)
	}
	return img
}

var layoutCards = map[string]Card{
	"photo-right": {Theme: "brand", Layout: LayoutPhoto, Photo: "p", Eyebrow: "Sat, 19 December 2026", Title: "The Blue Sofa", Subtitle: "Intimate live concerts", Meta: []string{"20:00 · Living room, Hamburg"}},
	"photo-left":  {Theme: "brand", Layout: LayoutPhoto, Photo: "p", Placement: PhotoLeft, Title: "Left", Focus: &Focus{X: 0.2, Y: 0.1}},
	"photo-full":  {Theme: "brand", Layout: LayoutPhoto, Photo: "p", Placement: PhotoFull, Brand: "Brand", Title: "Full bleed", Meta: []string{"a", "", "b"}},
	"brand":       {Theme: "brand", Layout: LayoutBrand, Eyebrow: "Production", Title: "Your vision. Our production.", Subtitle: "Concerts · Booking · Light & sound"},
	"brand-plain": {Layout: LayoutBrand, Brand: "Text brand", Title: "Default theme, no logo, no mark"},
}

func TestLayouts_DimensionsAndFormat(t *testing.T) {
	g := photoGen(t, map[string]image.Image{"p": testPhoto(800, 1400)})
	for name, c := range layoutCards {
		t.Run(name, func(t *testing.T) {
			b, err := g.Render(c)
			if err != nil {
				t.Fatal(err)
			}
			ctype := g.ContentType(c)
			wantJPEG := c.Layout == LayoutPhoto
			if (ctype == jpegContentType) != wantJPEG {
				t.Fatalf("content type %s for %s", ctype, name)
			}
			if wantJPEG != (g.Ext(c) == "jpg") {
				t.Fatalf("ext %s", g.Ext(c))
			}
			img := decode(t, b, ctype)
			if img.Bounds().Dx() != Width || img.Bounds().Dy() != Height {
				t.Fatalf("size %v", img.Bounds())
			}
		})
	}
}

func TestLayouts_Deterministic(t *testing.T) {
	g := photoGen(t, map[string]image.Image{"p": testPhoto(640, 480)})
	for name, c := range layoutCards {
		a, err := g.Render(c)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := g.Render(c)
		if !bytes.Equal(a, b) {
			t.Fatalf("%s: renders differ", name)
		}
	}
}

func TestLayouts_ConcurrentRenders(t *testing.T) {
	g := photoGen(t, map[string]image.Image{"p": testPhoto(300, 300)})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := layoutCards["photo-right"]
			if i%2 == 0 {
				c = Card{Title: "legacy text card"}
			}
			if _, err := g.Render(c); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
}

func TestLayoutPhoto_MissingPhotoFallsBackToBrand(t *testing.T) {
	g := photoGen(t, nil)
	c := Card{Theme: "brand", Layout: LayoutPhoto, Photo: "gone", Title: "No photo", Eyebrow: "x"}
	got, err := g.Render(c)
	if err != nil {
		t.Fatal(err)
	}
	if g.ContentType(c) != jpegContentType {
		t.Fatalf("content type must not depend on the load result")
	}
	want := c
	want.Layout, want.Photo, want.Encoding = LayoutBrand, "", EncodingJPEG
	wantB, _ := g.Render(want)
	if !bytes.Equal(got, wantB) {
		t.Fatal("missing photo did not render the brand layout")
	}

	// No loader at all: brand layout, PNG.
	g2, _ := New(Options{Themes: map[string]Theme{"brand": brandTheme(t)}})
	if g2.ContentType(c) != pngContentType {
		t.Fatal("without a loader a photo card is a flat PNG")
	}
	b, err := g2.Render(c)
	if err != nil {
		t.Fatal(err)
	}
	decode(t, b, pngContentType)

	// Empty image counts as missing.
	g3 := photoGen(t, map[string]image.Image{"e": image.NewRGBA(image.Rect(0, 0, 0, 0))})
	c.Photo = "e"
	if _, err := g3.Render(c); err != nil {
		t.Fatal(err)
	}
}

func TestLayoutPhoto_PhotoActuallyDrawn(t *testing.T) {
	red := solid(100, 100, color.RGBA{0xff, 0, 0, 0xff})
	g := photoGen(t, map[string]image.Image{"red": red})
	c := Card{Theme: "brand", Layout: LayoutPhoto, Photo: "red", Title: "T", Encoding: EncodingPNG}
	b, err := g.Render(c)
	if err != nil {
		t.Fatal(err)
	}
	img := decode(t, b, pngContentType)
	if r, gg, bb, _ := img.At(Width-10, Height/2).RGBA(); r>>8 != 0xff || gg != 0 || bb != 0 {
		t.Fatalf("right column is not the photo: %v", img.At(Width-10, Height/2))
	}
	if r, gg, bb, _ := img.At(5, 5).RGBA(); r>>8 != 0xff || gg>>8 != 0xff || bb>>8 != 0xff {
		t.Fatalf("text column is not the background: %v", img.At(5, 5))
	}
}

func TestKey_ChangesWithEveryInput(t *testing.T) {
	g := photoGen(t, nil)
	base := Card{Theme: "brand", Layout: LayoutPhoto, Photo: "a", Title: "T", Subtitle: "S", Eyebrow: "E", Meta: []string{"m"}, Lang: "de", Brand: "B"}
	mut := map[string]func(*Card){
		"title":     func(c *Card) { c.Title = "T2" },
		"subtitle":  func(c *Card) { c.Subtitle = "S2" },
		"eyebrow":   func(c *Card) { c.Eyebrow = "E2" },
		"meta":      func(c *Card) { c.Meta = []string{"m2"} },
		"meta-len":  func(c *Card) { c.Meta = []string{"m", ""} },
		"photo":     func(c *Card) { c.Photo = "b" },
		"focus":     func(c *Card) { c.Focus = &Focus{X: 0.5, Y: 0.2} },
		"placement": func(c *Card) { c.Placement = PhotoFull },
		"layout":    func(c *Card) { c.Layout = LayoutBrand },
		"encoding":  func(c *Card) { c.Encoding = EncodingPNG },
		"lang":      func(c *Card) { c.Lang = "en" },
		"brand":     func(c *Card) { c.Brand = "B2" },
		"theme":     func(c *Card) { c.Theme = "" },
	}
	seen := map[string]string{g.Key(base): "base"}
	for name, f := range mut {
		c := base
		f(&c)
		k := g.Key(c)
		if prev, dup := seen[k]; dup {
			t.Fatalf("%s: key collides with %s", name, prev)
		}
		seen[k] = name
	}
	f1, f2 := base, base
	f1.Focus, f2.Focus = &Focus{X: 0.1, Y: 0.2}, &Focus{X: 0.1, Y: 0.2}
	if g.Key(f1) != g.Key(f2) {
		t.Fatal("equal focus values must give equal keys")
	}
}

func TestKey_CoversThemeAssets(t *testing.T) {
	th := brandTheme(t)
	g1, _ := New(Options{Themes: map[string]Theme{"brand": th}})
	th2 := th
	th2.Logo = solid(300, 100, color.RGBA{0, 0, 0, 0xff})
	g2, _ := New(Options{Themes: map[string]Theme{"brand": th2}})
	th3 := th
	th3.Palette.Accent = color.RGBA{0, 0x80, 0, 0xff}
	g3, _ := New(Options{Themes: map[string]Theme{"brand": th3}})
	c := Card{Theme: "brand", Layout: LayoutBrand, Title: "x"}
	if g1.Key(c) == g2.Key(c) || g1.Key(c) == g3.Key(c) {
		t.Fatal("theme assets must be part of the key")
	}
	other, _ := NewTheme(ThemeOptions{Display: goregular.TTF})
	g4, _ := New(Options{Themes: map[string]Theme{"brand": other}})
	if g1.Key(c) == g4.Key(c) {
		t.Fatal("fonts must be part of the key")
	}
}

func TestWrapLimited_EllipsizesAndBreaksLongWords(t *testing.T) {
	fonts := Fonts{}
	face := fonts.face(fonts.display(), 40)
	maxW := fixed.I(300)
	long := strings.Repeat("word ", 40)
	lines, cut := wrapLimited(face, long, maxW, 3, 0)
	if !cut || len(lines) != 3 || !strings.HasSuffix(lines[2], ellipsis) {
		t.Fatalf("lines=%q cut=%v", lines, cut)
	}
	for _, l := range lines {
		if measureWidth(face, l) > maxW {
			t.Fatalf("line %q overflows", l)
		}
	}
	lines, cut = wrapLimited(face, "Supercalifragilisticexpialidocious", maxW, 0, 2)
	if cut || len(lines) < 2 {
		t.Fatalf("long word not broken: %q", lines)
	}
	for _, l := range lines {
		if measureTracked(face, l, 2) > maxW {
			t.Fatalf("chunk %q overflows", l)
		}
	}
	if l, _ := wrapLimited(face, "   ", maxW, 2, 0); l != nil {
		t.Fatal("blank text must give no lines")
	}
	if got := ellipsize(face, "WWWWWWWWWW", fixed.I(1), 0); got != ellipsis {
		t.Fatalf("ellipsize tiny width = %q", got)
	}
	if got := ellipsize(face, "alpha beta gamma deltaepsilon", measureWidth(face, "alpha beta gamma delt…"), 0); got != "alpha beta gamma…" {
		t.Fatalf("ellipsize must prefer a word boundary, got %q", got)
	}
	if got := truncateLine(face, "short", maxW, 0); got != "short" {
		t.Fatal(got)
	}
	if got := fitPrefix(face, "W", fixed.I(1), 0); got != "W" {
		t.Fatalf("fitPrefix must keep at least one rune, got %q", got)
	}
}

func TestDrawable_DropsMissingGlyphs(t *testing.T) {
	fonts := Fonts{}
	face := fonts.face(fonts.body(), 20)
	if got := truncateLine(face, "\U0001FAA9 Disco\u00a0Bingo \u2728", fixed.I(1000), 0); got != "Disco Bingo" {
		t.Fatalf("got %q", got)
	}
	lines, _ := wrapLimited(face, "\U0001FAA9\U0001FAA9 hi", fixed.I(1000), 2, 0)
	if len(lines) != 1 || lines[0] != "hi" {
		t.Fatalf("got %q", lines)
	}
}

func TestWrapBalanced_AvoidsOrphans(t *testing.T) {
	fonts := Fonts{}
	face := fonts.face(fonts.display(), 60)
	text := "Todos a los noventa"
	maxW := measureWidth(face, "Todos a los")
	greedy, _ := wrapLimited(face, text, maxW, 3, 0)
	bal, cut := wrapBalanced(face, text, maxW, 3, 0)
	if cut || len(bal) != len(greedy) {
		t.Fatalf("balanced %q vs greedy %q", bal, greedy)
	}
	diff := func(l []string) fixed.Int26_6 {
		a, b := measureWidth(face, l[0]), measureWidth(face, l[len(l)-1])
		if a > b {
			return a - b
		}
		return b - a
	}
	if diff(bal) > diff(greedy) {
		t.Fatalf("balanced lines %q are less even than %q", bal, greedy)
	}
}

func TestLayout_LongTitleStaysInsideCanvas(t *testing.T) {
	g := photoGen(t, map[string]image.Image{"p": testPhoto(100, 100)})
	c := Card{
		Theme: "brand", Layout: LayoutPhoto, Photo: "p", Encoding: EncodingPNG,
		Title:    strings.Repeat("Extraordinarily long event title ", 12),
		Subtitle: strings.Repeat("and an equally long description ", 12),
		Eyebrow:  strings.Repeat("eyebrow ", 30),
		Meta:     []string{strings.Repeat("meta ", 40), "two", "three", "four"},
	}
	if _, err := g.Render(c); err != nil {
		t.Fatal(err)
	}
	// The plan itself must respect the limits.
	th := brandTheme(t)
	sub := th.Fonts.face(th.Fonts.body(), subtitleSize)
	plan := fitStack(c, th.Fonts, fixed.I(500), 300, photoTitleSizes, sub, 38)
	if len(plan.titleLines) > maxTitleLines || len(plan.subLines) > maxSubtitleLines {
		t.Fatalf("plan exceeds limits: %d title, %d sub", len(plan.titleLines), len(plan.subLines))
	}
	if !strings.HasSuffix(plan.titleLines[len(plan.titleLines)-1], ellipsis) {
		t.Fatalf("overlong title not ellipsized: %q", plan.titleLines)
	}
	// Tiny space: the title shrinks to what fits, never below one line.
	plan = fitStack(c, th.Fonts, fixed.I(500), 10, photoTitleSizes, sub, 38)
	if len(plan.titleLines) != 1 || len(plan.subLines) != 0 {
		t.Fatalf("tiny plan = %d title, %d sub", len(plan.titleLines), len(plan.subLines))
	}
}

func TestCoverRect_Focus(t *testing.T) {
	tall := image.Rect(0, 0, 100, 400)
	if r := coverRect(tall, 100, 100, nil); r != image.Rect(0, 150, 100, 250) {
		t.Fatalf("centre crop %v", r)
	}
	if r := coverRect(tall, 100, 100, &Focus{X: 0.5, Y: 0}); r != image.Rect(0, 0, 100, 100) {
		t.Fatalf("top crop %v", r)
	}
	if r := coverRect(tall, 100, 100, &Focus{X: 0.5, Y: 2}); r != image.Rect(0, 300, 100, 400) {
		t.Fatalf("clamped bottom crop %v", r)
	}
	wide := image.Rect(10, 10, 410, 110)
	if r := coverRect(wide, 100, 100, &Focus{X: 0, Y: 0.5}); r != image.Rect(10, 10, 110, 110) {
		t.Fatalf("left crop %v", r)
	}
	nan := 0.0
	nan /= nan
	if r := coverRect(wide, 100, 100, &Focus{X: nan, Y: 0.5}); r != image.Rect(160, 10, 260, 110) {
		t.Fatalf("NaN focus %v", r)
	}
	if w, h := fitSize(0, 10, 5, 5); w != 0 || h != 0 {
		t.Fatal("degenerate fitSize")
	}
}

func TestParseFonts_Errors(t *testing.T) {
	if _, err := ParseFonts([]byte("nope"), nil, nil); err == nil {
		t.Fatal("bad display font accepted")
	}
	if _, err := NewTheme(ThemeOptions{Body: []byte("nope")}); err == nil {
		t.Fatal("bad body font accepted")
	}
	f, err := ParseFonts(nil, nil, nil)
	if err != nil || f.Display != nil {
		t.Fatal("nil fonts must stay nil (Go fallback)")
	}
	if !strings.Contains(f.describe(), "go|") {
		t.Fatal(f.describe())
	}
}

func TestRender_JPEGEncodeError(t *testing.T) {
	prev := encodeJPEG
	encodeJPEG = func(io.Writer, image.Image, int) error { return errors.New("disk full") }
	defer func() { encodeJPEG = prev }()
	g := photoGen(t, nil)
	if _, err := g.Render(Card{Theme: "brand", Layout: LayoutBrand, Encoding: EncodingJPEG}); err == nil {
		t.Fatal("expected encode error")
	}
}

func TestNew_JPEGQuality(t *testing.T) {
	g, _ := New(Options{JPEGQuality: 500})
	if g.jpegQuality != defaultJPEGQuality {
		t.Fatal(g.jpegQuality)
	}
	g, _ = New(Options{JPEGQuality: 60})
	if g.jpegQuality != 60 {
		t.Fatal(g.jpegQuality)
	}
}

func TestHandler_ETagAndContentType(t *testing.T) {
	g := photoGen(t, map[string]image.Image{"p": testPhoto(50, 50)})
	c := Card{Theme: "brand", Layout: LayoutPhoto, Photo: "p", Title: "x"}
	h := NewHandler(HandlerOptions{
		Generator: g,
		Storage:   NewMemoryStorage("/og"),
		Resolver:  func(*http.Request) (Card, bool) { return c, true },
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/og/x.jpg", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != jpegContentType {
		t.Fatalf("code %d type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	etag := rec.Header().Get("ETag")
	if etag != `"`+g.Key(c)+`"` {
		t.Fatalf("etag %q", etag)
	}
	req := httptest.NewRequest(http.MethodGet, "/og/x.jpg", nil)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("conditional GET: %d", rec.Code)
	}
	// Second plain GET is a storage hit with the stored type.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/og/x.jpg", nil))
	if rec.Header().Get("Content-Type") != jpegContentType {
		t.Fatalf("cached type %q", rec.Header().Get("Content-Type"))
	}
}

func TestPalette_Fallbacks(t *testing.T) {
	th := Theme{TitleColor: color.Black}
	p := th.palette()
	if p.Background != color.White || p.Text != color.Black || p.Accent != color.Black || p.Surface != color.White {
		t.Fatalf("%+v", p)
	}
	if rgba(nil) != "-" || imageDigest(nil) != "-" {
		t.Fatal("nil digests")
	}
}
