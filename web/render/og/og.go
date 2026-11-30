package og

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"strconv"
	"sync"
)

// encodePNG is the seam for the final encoding step. png.Encode of a
// valid *image.RGBA is essentially infallible in stdlib, so the
// error branch is only reachable through this swap — without the
// seam the branch would be permanently uncovered.
var encodePNG = func(w io.Writer, m image.Image) error { return png.Encode(w, m) }

// encodeJPEG is the JPEG twin of encodePNG.
var encodeJPEG = func(w io.Writer, m image.Image, q int) error {
	return jpeg.Encode(w, m, &jpeg.Options{Quality: q})
}

// Layout picks how a Card is composed.
type Layout string

const (
	// LayoutText is the original card: brand line, big title,
	// subtitle, accent bar, all on the theme background. "" means
	// LayoutText so existing Cards render unchanged.
	LayoutText Layout = "text"
	// LayoutPhoto places Card.Photo beside the text (PhotoRight /
	// PhotoLeft) or full-bleed under a gradient scrim (PhotoFull).
	// Without a photo (no ID, no loader, load error) the card falls
	// back to LayoutBrand.
	LayoutPhoto Layout = "photo"
	// LayoutBrand is a flat brand card: logo, eyebrow, a large
	// display title, subtitle and meta lines on the palette
	// background, with the theme's Mark (if any) on the right.
	LayoutBrand Layout = "brand"
)

// PhotoPlacement positions the photo of a LayoutPhoto card.
type PhotoPlacement string

// Photo placements; "" means PhotoRight.
const (
	PhotoRight PhotoPlacement = "right"
	PhotoLeft  PhotoPlacement = "left"
	PhotoFull  PhotoPlacement = "full"
)

// Encoding is the output format of a rendered card.
type Encoding string

const (
	// EncodingAuto (the zero value) is JPEG for LayoutPhoto cards
	// with a photo ID and PNG for flat cards.
	EncodingAuto Encoding = ""
	EncodingPNG  Encoding = "png"
	EncodingJPEG Encoding = "jpeg"
)

// Focus is a focal point in a photo as fractions of its width and
// height (0,0 = top-left, 1,1 = bottom-right). Cover-cropping keeps
// it as close to the centre of the visible area as the crop allows.
type Focus struct {
	X, Y float64
}

// Card is the content of one OG image. Two Cards with identical
// fields (and identical photo bytes behind Card.Photo) produce
// byte-identical images, so Generator.Key is a stable content hash
// that doubles as the storage filename.
type Card struct {
	Title    string
	Subtitle string
	Brand    string
	Lang     string
	// Theme picks one of the named themes registered on the
	// Generator. "" (or unknown) → the "default" theme.
	Theme string

	// Layout selects the composition; "" → LayoutText.
	Layout Layout
	// Eyebrow is the small uppercase line above the title
	// (LayoutPhoto, LayoutBrand), e.g. a date or a section name.
	Eyebrow string
	// Meta are short detail lines under the subtitle (LayoutPhoto,
	// LayoutBrand), e.g. time and venue. At most maxMetaLines are
	// drawn; each is cut with an ellipsis when too wide.
	Meta []string

	// Photo identifies the picture of a LayoutPhoto card. The
	// Generator resolves it through Options.Photos at render time,
	// so the Card stays plain data and Key never decodes an image.
	// The ID must change whenever the pixels change (a content-hashed
	// path is ideal): it is what Key hashes.
	Photo string
	// Focus is the photo's focal point; nil → centre.
	Focus *Focus
	// Placement positions the photo; "" → PhotoRight.
	Placement PhotoPlacement

	// Encoding overrides the output format; "" → EncodingAuto.
	Encoding Encoding
}

// Standard OG dimensions. Twitter, Slack, LinkedIn, WhatsApp all
// recommend 1200x630 — going smaller crops on retina previews,
// going larger gets downsized server-side anyway.
const (
	Width  = 1200
	Height = 630
)

// defaultThemeName is the registered name of the always-available
// theme. Card.Theme = "" routes here, and registering a Theme under
// this name overrides the built-in palette.
const defaultThemeName = "default"

// keyHashChars is the prefix length (in hex chars) of the SHA-256
// digest used as the storage key. 16 hex chars = 64 bits — large
// enough that callers won't see a collision across distinct cards
// within a deployment, small enough that filenames stay tidy.
const keyHashChars = 16

// fieldSeparator separates fields hashed by Generator.Key. NUL is
// used so two Cards with the same concatenated text but different
// splits ("ab"+"c" vs "a"+"bc") still hash differently.
const fieldSeparator byte = 0

// renderVersion is hashed into every Key. Bump it whenever the
// drawing code changes the pixels of an existing Card, so cached
// cards (and immutable URLs) roll over with the release.
const renderVersion = "og2"

// defaultJPEGQuality balances photo detail and size (a 1200x630
// card lands around 100-200 KB).
const defaultJPEGQuality = 88

// PhotoLoader resolves Card.Photo to an image. Returning an error
// (or a nil/empty image) makes a LayoutPhoto card fall back to
// LayoutBrand; the error is not fatal to the render.
type PhotoLoader func(ctx context.Context, id string) (image.Image, error)

// Options configures a Generator at boot.
type Options struct {
	// Themes registers extra themes alongside the implicit "default"
	// theme. nil → just the default. A theme set with name "default"
	// here overrides the built-in palette.
	Themes map[string]Theme

	// Photos resolves Card.Photo. nil → every LayoutPhoto card
	// renders as LayoutBrand.
	Photos PhotoLoader

	// JPEGQuality for JPEG output; 0 (or out of range) → 88.
	JPEGQuality int
}

// Generator turns Cards into image bytes. Stateless w.r.t. the
// request — share one instance across goroutines.
type Generator struct {
	themes       map[string]Theme
	fingerprints map[string]string
	photos       PhotoLoader
	jpegQuality  int

	// legacyMu serialises LayoutText renders: its faces come
	// pre-built on the Theme and an opentype face is not safe for
	// concurrent use. The other layouts build their faces per render.
	legacyMu sync.Mutex
}

// New builds a Generator with the default theme always available
// under the name "default", plus any extras passed in Options.Themes.
func New(opts Options) (*Generator, error) {
	themes := map[string]Theme{}
	for k, v := range opts.Themes {
		themes[k] = v
	}
	if _, ok := themes[defaultThemeName]; !ok {
		def, err := DefaultTheme()
		if err != nil {
			return nil, fmt.Errorf("og: build default theme: %w", err)
		}
		themes[defaultThemeName] = def
	}
	fps := make(map[string]string, len(themes))
	for name, t := range themes {
		fps[name] = t.fingerprint()
	}
	q := opts.JPEGQuality
	if q <= 0 || q > 100 {
		q = defaultJPEGQuality
	}
	return &Generator{themes: themes, fingerprints: fps, photos: opts.Photos, jpegQuality: q}, nil
}

// Render produces the image bytes for c (ContentType tells the
// format). The output is deterministic per (Card, theme, photo).
func (g *Generator) Render(c Card) ([]byte, error) {
	return g.RenderContext(context.Background(), c)
}

// RenderContext is Render with a context for the photo loader.
func (g *Generator) RenderContext(ctx context.Context, c Card) ([]byte, error) {
	theme, ok := g.themes[themeName(c)]
	if !ok {
		return nil, fmt.Errorf("og: unknown theme %q", themeName(c))
	}
	img := g.compose(ctx, c, theme)
	var buf bytes.Buffer
	if g.encoding(c) == EncodingJPEG {
		if err := encodeJPEG(&buf, img, g.jpegQuality); err != nil {
			return nil, fmt.Errorf("og: encode jpeg: %w", err)
		}
		return buf.Bytes(), nil
	}
	if err := encodePNG(&buf, img); err != nil {
		return nil, fmt.Errorf("og: encode png: %w", err)
	}
	return buf.Bytes(), nil
}

// compose draws the card.
func (g *Generator) compose(ctx context.Context, c Card, theme Theme) *image.RGBA {
	switch c.Layout {
	case LayoutPhoto:
		if photo := g.loadPhoto(ctx, c.Photo); photo != nil {
			return renderPhoto(c, theme, photo)
		}
		return renderBrand(c, theme)
	case LayoutBrand:
		return renderBrand(c, theme)
	default:
		g.legacyMu.Lock()
		defer g.legacyMu.Unlock()
		return renderText(c, theme)
	}
}

func (g *Generator) loadPhoto(ctx context.Context, id string) image.Image {
	if id == "" || g.photos == nil {
		return nil
	}
	img, err := g.photos(ctx, id)
	if err != nil || img == nil || img.Bounds().Empty() {
		return nil
	}
	return img
}

// encoding resolves EncodingAuto. It is decided from the Card alone
// (not from whether the photo loaded), so ContentType, Ext and the
// bytes always agree — a LayoutPhoto card whose photo is missing is
// drawn as LayoutBrand but still encoded as JPEG.
func (g *Generator) encoding(c Card) Encoding {
	switch c.Encoding {
	case EncodingPNG, EncodingJPEG:
		return c.Encoding
	}
	if c.Layout == LayoutPhoto && c.Photo != "" && g.photos != nil {
		return EncodingJPEG
	}
	return EncodingPNG
}

// ContentType is the MIME type Render produces for c.
func (g *Generator) ContentType(c Card) string {
	if g.encoding(c) == EncodingJPEG {
		return jpegContentType
	}
	return pngContentType
}

// Ext is the file extension (without dot) matching ContentType.
func (g *Generator) Ext(c Card) string {
	if g.encoding(c) == EncodingJPEG {
		return "jpg"
	}
	return "png"
}

func themeName(c Card) string {
	if c.Theme == "" {
		return defaultThemeName
	}
	return c.Theme
}

// Key returns a 16-hex-char SHA-256 prefix over every input of the
// rendered image: the Card's fields, the render code version and a
// fingerprint of the theme (colours, sizes, fonts, logo pixels and
// Theme.ID). Same inputs → same Key, so it's safe to use as the
// storage filename and as the cache-buster in URLs.
//
// Card.Photo is hashed by ID only — callers must use IDs that change
// when the photo changes.
func (g *Generator) Key(c Card) string {
	h := sha256.New()
	writeField(h, renderVersion)
	writeField(h, c.Theme)
	writeField(h, g.fingerprints[themeName(c)])
	writeField(h, c.Lang)
	writeField(h, c.Brand)
	writeField(h, c.Title)
	writeField(h, c.Subtitle)
	writeField(h, string(c.Layout))
	writeField(h, c.Eyebrow)
	writeField(h, strconv.Itoa(len(c.Meta)))
	for _, m := range c.Meta {
		writeField(h, m)
	}
	writeField(h, c.Photo)
	focus := ""
	if c.Focus != nil {
		focus = strconv.FormatFloat(c.Focus.X, 'g', -1, 64) + "," + strconv.FormatFloat(c.Focus.Y, 'g', -1, 64)
	}
	writeField(h, focus)
	writeField(h, string(c.Placement))
	writeField(h, string(g.encoding(c)))
	writeField(h, strconv.FormatBool(g.photos != nil))
	writeField(h, strconv.Itoa(g.jpegQuality))
	return hex.EncodeToString(h.Sum(nil))[:keyHashChars]
}

// writeField writes s plus the field separator so the boundaries
// between Card fields contribute to the hash — see fieldSeparator.
func writeField(h interface{ Write(p []byte) (int, error) }, s string) {
	_, _ = h.Write([]byte(s))
	_, _ = h.Write([]byte{fieldSeparator})
}
