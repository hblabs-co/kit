package og

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
)

// Theme is the visual style of an OG card. Values are concrete (not
// pointers) so a Theme is safe to copy into the Generator's map; the
// font.Faces inside are also goroutine-safe by design.
//
// Sizes are integer pixel offsets so the renderer can stay in
// integer math throughout. PaddingX/PaddingY are uniform inner
// margins; AccentBar is the height of the bottom band (set to 0 to
// disable).
type Theme struct {
	Background    color.Color
	BrandColor    color.Color
	TitleColor    color.Color
	SubtitleColor color.Color
	AccentColor   color.Color

	BrandFace    font.Face
	TitleFace    font.Face
	SubtitleFace font.Face

	PaddingX int
	PaddingY int

	TitleLineGap     int // extra space between wrapped title lines
	SubtitleLineGap  int // extra space between wrapped subtitle lines
	TitleSubtitleGap int // gap between the title block and the subtitle block

	AccentBar int // bottom accent strip height; 0 = none

	// The fields below drive LayoutPhoto and LayoutBrand; LayoutText
	// ignores them. NewTheme fills all of them from bytes.

	// Fonts are the typefaces of the newer layouts. Zero → the Go
	// fonts (bold display + label, regular body).
	Fonts Fonts
	// Palette colours the newer layouts. Zero fields fall back to
	// the legacy colours above (see Palette).
	Palette Palette
	// Logo is drawn at the top of photo/brand cards on light
	// backgrounds (keep the alpha channel). nil → Card.Brand as text.
	Logo image.Image
	// LogoOnDark is used over a PhotoFull scrim. nil → Card.Brand
	// as white text.
	LogoOnDark image.Image
	// Mark is a large brand symbol drawn on the right of LayoutBrand
	// cards. nil → the text uses the full width.
	Mark image.Image
	// Wordmark replaces Logo on LayoutBrand cards that show Mark,
	// so the symbol is not drawn twice (typically the logo without
	// its symbol). nil → Logo.
	Wordmark image.Image
	// LogoHeight is the drawn logo height in px; 0 → 64.
	LogoHeight int
	// PhotoWidth is the photo column of PhotoRight/PhotoLeft in px;
	// 0 → 520.
	PhotoWidth int

	// ID is an opaque version tag hashed into Generator.Key. NewTheme
	// sets it to a digest of the font bytes; a hand-built Theme
	// should set (and bump) it when it swaps fonts, since parsed fonts
	// are only fingerprinted by name and glyph count.
	ID string
}

// Palette colours LayoutPhoto and LayoutBrand. Nil fields fall back:
// Background → Theme.Background, Title → Theme.TitleColor, Text →
// Theme.SubtitleColor, Muted → Text, Accent → Theme.AccentColor,
// Surface → Background, OnPhoto → white, Scrim → near-black.
type Palette struct {
	Background color.Color // card background
	Surface    color.Color // the LayoutBrand mark panel
	Title      color.Color // display title
	Text       color.Color // subtitle
	Muted      color.Color // meta lines
	Accent     color.Color // eyebrow, rules
	OnPhoto    color.Color // text over a PhotoFull scrim
	Scrim      color.Color // the PhotoFull gradient colour (alpha ignored)
}

// loadFaceFn is the seam tests swap to drive DefaultTheme's error
// branches deterministically. Production always uses the real
// loadFace; tests can replace it with a counter-based fake that
// fails on the Nth call to exercise each error path independently.
var loadFaceFn = loadFace

// Font sizes (in points) and layout offsets (in pixels) for the
// built-in default theme. Pulled out so each value is named once
// and DefaultTheme reads as a configuration, not a wall of
// integers. Tweak when the design system lands.
const (
	defaultTitleFontSize    = 76
	defaultSubtitleFontSize = 36
	defaultBrandFontSize    = 28

	defaultPaddingX         = 80
	defaultPaddingY         = 70
	defaultTitleLineGap     = 6
	defaultSubtitleLineGap  = 4
	defaultTitleSubtitleGap = 24
	defaultAccentBar        = 12
)

// fontDPI is the dots-per-inch the renderer assumes when converting
// point sizes to pixels. 72 is the typographic standard ("1 point =
// 1 pixel at 72 DPI") and the de-facto default in golang.org/x/image.
const fontDPI = 72

// DefaultTheme returns the built-in palette: deep navy background,
// warm-orange brand mark, white title, muted-grey subtitle, orange
// accent strip at the bottom. Uses the Go fonts (gobold + goregular)
// so the binary stays self-contained — no font asset to embed.
//
// Tweak the colours and font sizes here when the design system lands;
// services that want a different look register their own Theme via
// Options.Themes and pass the name through Card.Theme.
func DefaultTheme() (Theme, error) {
	title, err := loadFaceFn(gobold.TTF, defaultTitleFontSize)
	if err != nil {
		return Theme{}, err
	}
	subtitle, err := loadFaceFn(goregular.TTF, defaultSubtitleFontSize)
	if err != nil {
		return Theme{}, err
	}
	brand, err := loadFaceFn(gobold.TTF, defaultBrandFontSize)
	if err != nil {
		return Theme{}, err
	}
	return Theme{
		Background:       color.RGBA{0x0a, 0x0e, 0x1a, 0xff},
		BrandColor:       color.RGBA{0xff, 0xa6, 0x39, 0xff},
		TitleColor:       color.RGBA{0xff, 0xff, 0xff, 0xff},
		SubtitleColor:    color.RGBA{0xc6, 0xcd, 0xd9, 0xff},
		AccentColor:      color.RGBA{0xff, 0xa6, 0x39, 0xff},
		BrandFace:        brand,
		TitleFace:        title,
		SubtitleFace:     subtitle,
		PaddingX:         defaultPaddingX,
		PaddingY:         defaultPaddingY,
		TitleLineGap:     defaultTitleLineGap,
		SubtitleLineGap:  defaultSubtitleLineGap,
		TitleSubtitleGap: defaultTitleSubtitleGap,
		AccentBar:        defaultAccentBar,
	}, nil
}

// newFontFace is the seam for the second-stage face construction so
// tests can drive the failure branch of loadFace without crafting a
// malformed font that would happen to fail opentype.NewFace.
var newFontFace = opentype.NewFace

// loadFace parses a TTF byte slice and builds a font.Face at the
// requested point size. Hinting is set to Full so glyph edges stay
// crisp at the modest sizes we use.
func loadFace(ttf []byte, size float64) (font.Face, error) {
	f, err := opentype.Parse(ttf)
	if err != nil {
		return nil, fmt.Errorf("og: parse ttf: %w", err)
	}
	face, err := newFontFace(f, &opentype.FaceOptions{
		Size:    size,
		DPI:     fontDPI,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil, fmt.Errorf("og: build face: %w", err)
	}
	return face, nil
}

// resolved fills the Palette's nil fields from the legacy colours.
func (t Theme) palette() Palette {
	p := t.Palette
	or := func(c, def color.Color) color.Color {
		if c != nil {
			return c
		}
		return def
	}
	p.Background = or(p.Background, or(t.Background, color.White))
	p.Title = or(p.Title, or(t.TitleColor, color.Black))
	p.Text = or(p.Text, or(t.SubtitleColor, p.Title))
	p.Muted = or(p.Muted, p.Text)
	p.Accent = or(p.Accent, or(t.AccentColor, p.Title))
	p.Surface = or(p.Surface, p.Background)
	p.OnPhoto = or(p.OnPhoto, color.White)
	p.Scrim = or(p.Scrim, color.RGBA{0x0a, 0x0a, 0x12, 0xff})
	return p
}

// fingerprint digests everything about t that affects pixels:
// colours, sizes, fonts (by name/glyph count), image pixels, ID.
// Computed once per theme in New.
func (t Theme) fingerprint() string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%v|%v|%v|%v|%v|%d|%d|%d|%d|%d|%d|%d|%d|",
		t.ID, rgba(t.Background), rgba(t.BrandColor), rgba(t.TitleColor), rgba(t.SubtitleColor), rgba(t.AccentColor),
		t.PaddingX, t.PaddingY, t.TitleLineGap, t.SubtitleLineGap, t.TitleSubtitleGap, t.AccentBar, t.LogoHeight, t.PhotoWidth)
	p := t.Palette
	for _, c := range []color.Color{p.Background, p.Surface, p.Title, p.Text, p.Muted, p.Accent, p.OnPhoto, p.Scrim} {
		fmt.Fprintf(h, "%v|", rgba(c))
	}
	for _, f := range []font.Face{t.BrandFace, t.TitleFace, t.SubtitleFace} {
		if f != nil {
			m := f.Metrics()
			fmt.Fprintf(h, "%d/%d|", m.Height, m.Ascent)
		}
	}
	h.Write([]byte(t.Fonts.describe()))
	for _, img := range []image.Image{t.Logo, t.LogoOnDark, t.Mark, t.Wordmark} {
		h.Write([]byte(imageDigest(img)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// rgba renders a possibly-nil colour for hashing.
func rgba(c color.Color) string {
	if c == nil {
		return "-"
	}
	r, g, b, a := c.RGBA()
	return fmt.Sprintf("%04x%04x%04x%04x", r, g, b, a)
}

// imageDigest hashes the pixels of img ("" for nil).
func imageDigest(img image.Image) string {
	if img == nil {
		return "-"
	}
	h := sha256.New()
	b := img.Bounds()
	var buf [16]byte
	binary.BigEndian.PutUint32(buf[0:], uint32(b.Dx()))
	binary.BigEndian.PutUint32(buf[4:], uint32(b.Dy()))
	h.Write(buf[:8])
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			binary.BigEndian.PutUint32(buf[0:], r)
			binary.BigEndian.PutUint32(buf[4:], g)
			binary.BigEndian.PutUint32(buf[8:], bl)
			binary.BigEndian.PutUint32(buf[12:], a)
			h.Write(buf[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ThemeOptions builds a Theme from raw assets (see NewTheme).
type ThemeOptions struct {
	// Display, Label and Body are TrueType/OpenType (TTF/OTF, not
	// WOFF/WOFF2) font files: Display for titles, Label for the
	// eyebrow, meta lines and the text brand, Body for subtitles.
	// nil → Go Bold (Display, Label) / Go Regular (Body).
	Display, Label, Body []byte

	Palette    Palette
	Logo       image.Image
	LogoOnDark image.Image
	Mark       image.Image
	Wordmark   image.Image
	LogoHeight int
	PhotoWidth int
}

// NewTheme parses the fonts and returns a Theme usable by every
// layout: the legacy LayoutText faces are built from the same fonts
// and colours, and ID is set to a digest of the font bytes.
func NewTheme(o ThemeOptions) (Theme, error) {
	fonts, err := ParseFonts(o.Display, o.Label, o.Body)
	if err != nil {
		return Theme{}, err
	}
	base := Theme{Palette: o.Palette}
	p := base.palette()
	t := Theme{
		Background:       p.Background,
		BrandColor:       p.Accent,
		TitleColor:       p.Title,
		SubtitleColor:    p.Text,
		AccentColor:      p.Accent,
		BrandFace:        fonts.face(fonts.Label, defaultBrandFontSize),
		TitleFace:        fonts.face(fonts.Display, defaultTitleFontSize),
		SubtitleFace:     fonts.face(fonts.Body, defaultSubtitleFontSize),
		PaddingX:         defaultPaddingX,
		PaddingY:         defaultPaddingY,
		TitleLineGap:     defaultTitleLineGap,
		SubtitleLineGap:  defaultSubtitleLineGap,
		TitleSubtitleGap: defaultTitleSubtitleGap,
		AccentBar:        defaultAccentBar,
		Fonts:            fonts,
		Palette:          o.Palette,
		Logo:             o.Logo,
		LogoOnDark:       o.LogoOnDark,
		Mark:             o.Mark,
		Wordmark:         o.Wordmark,
		LogoHeight:       o.LogoHeight,
		PhotoWidth:       o.PhotoWidth,
	}
	h := sha256.New()
	for _, b := range [][]byte{o.Display, o.Label, o.Body} {
		s := sha256.Sum256(b)
		h.Write(s[:])
	}
	t.ID = hex.EncodeToString(h.Sum(nil))[:16]
	return t, nil
}
