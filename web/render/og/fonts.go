package og

import (
	"fmt"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
)

// Fonts are the parsed typefaces of LayoutPhoto and LayoutBrand.
// A parsed *opentype.Font is safe for concurrent use; the renderer
// builds fresh font.Faces from it per render (faces are not). Nil
// members fall back to the Go fonts.
type Fonts struct {
	Display *opentype.Font // titles
	Label   *opentype.Font // eyebrow, meta lines, text brand
	Body    *opentype.Font // subtitle
}

// ParseFonts parses TrueType/OpenType bytes (TTF or OTF — WOFF and
// WOFF2 are not supported by x/image). A nil or empty slice leaves
// that member nil (→ Go font).
func ParseFonts(display, label, body []byte) (Fonts, error) {
	var f Fonts
	for _, it := range []struct {
		name string
		src  []byte
		dst  **opentype.Font
	}{{"display", display, &f.Display}, {"label", label, &f.Label}, {"body", body, &f.Body}} {
		if len(it.src) == 0 {
			continue
		}
		p, err := opentype.Parse(it.src)
		if err != nil {
			return Fonts{}, fmt.Errorf("og: parse %s font: %w", it.name, err)
		}
		*it.dst = p
	}
	return f, nil
}

var goFonts = sync.OnceValues(func() (*opentype.Font, *opentype.Font) {
	// The embedded Go fonts always parse; a failure here would be a
	// broken x/image release, so it panics rather than limping on.
	b, err := opentype.Parse(gobold.TTF)
	if err != nil {
		panic(err)
	}
	r, err := opentype.Parse(goregular.TTF)
	if err != nil {
		panic(err)
	}
	return b, r
})

func (f Fonts) display() *opentype.Font {
	if f.Display != nil {
		return f.Display
	}
	b, _ := goFonts()
	return b
}

func (f Fonts) label() *opentype.Font {
	if f.Label != nil {
		return f.Label
	}
	b, _ := goFonts()
	return b
}

func (f Fonts) body() *opentype.Font {
	if f.Body != nil {
		return f.Body
	}
	_, r := goFonts()
	return r
}

// face builds a face of fnt (nil → Go Bold) at size px. NewFace only
// fails for invalid options, which this package never passes.
func (f Fonts) face(fnt *opentype.Font, size float64) font.Face {
	if fnt == nil {
		fnt = f.display()
	}
	face, err := opentype.NewFace(fnt, &opentype.FaceOptions{Size: size, DPI: fontDPI, Hinting: font.HintingNone})
	if err != nil {
		panic(fmt.Sprintf("og: build face: %v", err))
	}
	return face
}

// describe identifies the fonts for Theme fingerprints.
func (f Fonts) describe() string {
	out := ""
	var buf sfnt.Buffer
	for _, fnt := range []*opentype.Font{f.Display, f.Label, f.Body} {
		if fnt == nil {
			out += "go|"
			continue
		}
		name, _ := fnt.Name(&buf, sfnt.NameIDFull)
		out += fmt.Sprintf("%s/%d/%d|", name, fnt.NumGlyphs(), fnt.UnitsPerEm())
	}
	return out
}
