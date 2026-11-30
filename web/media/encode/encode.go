// Package encode is the producing half of the responsive-image
// pipeline whose runtime half is package media: it turns one source
// photo into the hashed derivatives and the media.Image manifest entry
// that media.Picture renders.
//
// One code path serves a build tool and a server alike:
//
//	raw, _ := os.ReadFile("cover.jpg")
//	p, err := encode.Prepare(raw, encode.Limits{}, recipe.MaxWidth())
//	img, err := encode.Build(p, encode.Source{ID: "events/a/cover", Hash: encode.Hash(raw), OG: true},
//		recipe, enc, func(name string, data []byte) error { … store data under the media root … })
//
// Prepare decodes JPEG, PNG or WebP (HEIC/HEIF are refused with
// ErrHEIC: no cgo-free decoder fits a small container's memory),
// enforces Limits (bytes first, then the pixel count from the header,
// before anything is decoded), applies the EXIF orientation and scales
// the photo down to the largest width the recipe emits. Only that
// "master" is kept, so a 40 MP upload never exists as a full-size RGBA
// image. Decoding drops every metadata block (EXIF, GPS, ICC): the
// derivatives are re-encoded pixels only.
//
// Build emits the width ladder (never upscaling), a ~24 px blurred WebP
// placeholder (LQIP) and the average colour, the edge tone
// (media.EdgeTone) and, for share images, a centre-cropped JPEG card.
// The Encoder does the WebP (and optional AVIF) compression: Exec runs
// cwebp/avifenc for build tools, package webpgo is a cgo-free WebP
// encoder for servers. Derivative names carry a hash of the source and
// the recipe, so they are immutable and the same source and recipe
// always yield the same names whichever encoder produced the bytes.
package encode

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"strings"

	"golang.org/x/image/draw"

	"github.com/hblabs-co/kit/web/media"
)

// Encoder compresses images. WebP is required; AVIF is optional.
type Encoder interface {
	// WebP encodes img at quality (0..100), lossy, without metadata.
	WebP(img image.Image, quality int) ([]byte, error)
	// AVIF encodes img at quality (0..100); only called when HasAVIF.
	AVIF(img image.Image, quality int) ([]byte, error)
	// HasAVIF reports whether AVIF can be produced.
	HasAVIF() bool
}

// ErrNoAVIF is returned by AVIF on an encoder without AVIF support.
var ErrNoAVIF = errors.New("encode: no AVIF encoder")

// Recipe is the derivative set. Every field is part of the file-name
// hash (via Version and the qualities), so changing one regenerates
// the names.
type Recipe struct {
	// Widths is the ladder, ascending.
	Widths []int
	// WebPQuality and AVIFQuality are the encoder qualities.
	WebPQuality, AVIFQuality int
	// LQIPWidth is the placeholder width, LQIPQuality its WebP quality.
	LQIPWidth, LQIPQuality int
	// OGWidth × OGHeight is the share card, a JPEG at OGQuality.
	OGWidth, OGHeight, OGQuality int
	// Version names the recipe in the derivative hash; bump it when the
	// processing changes in a way the other fields do not capture.
	Version string
}

// DefaultRecipe is a mobile-first ladder: 400/640 cover phones at
// 1x–2x, 960–1600 tablets and desktops, 2048 a full-bleed hero on large
// retina screens; a 1200×630 share card.
func DefaultRecipe() Recipe {
	return Recipe{
		Widths:      []int{400, 640, 960, 1280, 1600, 2048},
		WebPQuality: 76, AVIFQuality: 55,
		LQIPWidth: 24, LQIPQuality: 30,
		OGWidth: 1200, OGHeight: 630, OGQuality: 82,
		Version: "v1",
	}
}

// MaxWidth is the widest ladder step (the master width Prepare keeps).
func (r Recipe) MaxWidth() int {
	if len(r.Widths) == 0 {
		return 0
	}
	return r.Widths[len(r.Widths)-1]
}

// Ladder returns the widths to emit for a source w pixels wide: every
// step below w, plus w itself when it does not exceed the top step (so
// a small source still gets one exact-size variant). Never upscales.
func (r Recipe) Ladder(w int) []int {
	var out []int
	for _, s := range r.Widths {
		if s < w {
			out = append(out, s)
		}
	}
	if w <= r.MaxWidth() && (len(out) == 0 || out[len(out)-1] != w) {
		out = append(out, w)
	}
	return out
}

// Source names the image being built.
type Source struct {
	// ID is the logical media id ("events/a/cover"); derivative names
	// start with it.
	ID string
	// Path is recorded as media.Image.Source (e.g. the source file
	// relative to the site root); may be empty.
	Path string
	// Hash is the hex sha256 of the source bytes (Hash).
	Hash string
	// OG also emits the share card.
	OG bool
}

// Hash returns the hex sha256 of raw (Source.Hash).
func Hash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// PutFunc stores one derivative; name is relative to the media root
// ("events/a/cover-400.<hash>.webp").
type PutFunc func(name string, data []byte) error

// Files is a PutFunc target that keeps the derivatives in memory.
type Files map[string][]byte

// Put stores data under name.
func (f Files) Put(name string, data []byte) error { f[name] = data; return nil }

// Build encodes p into the recipe's derivatives, hands each file to
// put and returns the manifest entry.
func Build(p *Prepared, src Source, r Recipe, enc Encoder, put PutFunc) (*media.Image, error) {
	if p == nil || p.Master == nil {
		return nil, errors.New("encode: nothing prepared")
	}
	if src.ID == "" || src.Hash == "" {
		return nil, errors.New("encode: Source.ID and Source.Hash are required")
	}
	out := &media.Image{
		Source:     src.Path,
		SourceHash: src.Hash,
		Width:      p.Width,
		Height:     p.Height,
		Tone:       media.EdgeTone(p.Master),
	}
	avif := enc.HasAVIF()
	for _, w := range r.Ladder(p.Width) {
		h := int(float64(p.Height) * float64(w) / float64(p.Width))
		scaled := Resize(p.Master, w, max(1, h))
		tag := shortHash(src.Hash, r.Version, fmt.Sprint(w), fmt.Sprint(r.WebPQuality), fmt.Sprint(r.AVIFQuality))
		v := media.Variant{Width: w, Height: h, WebP: fmt.Sprintf("%s-%d.%s.webp", src.ID, w, tag)}
		data, err := enc.WebP(scaled, r.WebPQuality)
		if err != nil {
			return nil, fmt.Errorf("encode: webp %d: %w", w, err)
		}
		if err := put(v.WebP, data); err != nil {
			return nil, err
		}
		if avif {
			v.AVIF = fmt.Sprintf("%s-%d.%s.avif", src.ID, w, tag)
			data, err := enc.AVIF(scaled, r.AVIFQuality)
			if err != nil {
				return nil, fmt.Errorf("encode: avif %d: %w", w, err)
			}
			if err := put(v.AVIF, data); err != nil {
				return nil, err
			}
		}
		out.Variants = append(out.Variants, v)
	}

	// Placeholder + average colour.
	lw := max(1, r.LQIPWidth)
	lh := max(1, int(float64(p.Height)*float64(lw)/float64(p.Width)))
	tiny := Resize(p.Master, lw, lh)
	out.Color = AvgColor(tiny)
	lq, err := enc.WebP(tiny, r.LQIPQuality)
	if err != nil {
		return nil, fmt.Errorf("encode: lqip: %w", err)
	}
	out.LQIP = "data:image/webp;base64," + base64.StdEncoding.EncodeToString(lq)

	if src.OG {
		og := media.OGImage{
			Path:  fmt.Sprintf("%s-og.%s.jpg", src.ID, shortHash(src.Hash, r.Version, "og", fmt.Sprint(r.OGQuality))),
			Width: r.OGWidth, Height: r.OGHeight,
		}
		data, err := ShareCard(p.Master, r.OGWidth, r.OGHeight, r.OGQuality)
		if err != nil {
			return nil, err
		}
		if err := put(og.Path, data); err != nil {
			return nil, err
		}
		out.OG = &og
	}
	return out, nil
}

func shortHash(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(h[:])[:10]
}

// Resize scales src to w×h (Catmull-Rom); src itself when it already
// has that size.
func Resize(src image.Image, w, h int) image.Image {
	b := src.Bounds()
	if b.Dx() == w && b.Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return dst
}

// ShareCard crops src to the w:h aspect (horizontally centred,
// vertically biased upwards: faces and stage banners sit in the upper
// third far more often than the lower), scales it to w×h and encodes
// it as JPEG, the one format every share-preview crawler accepts.
func ShareCard(src image.Image, w, h, quality int) ([]byte, error) {
	b := src.Bounds()
	target := float64(w) / float64(h)
	cw, ch := b.Dx(), b.Dy()
	if float64(cw)/float64(ch) > target {
		cw = int(float64(ch) * target)
	} else {
		ch = int(float64(cw) / target)
	}
	x0 := b.Min.X + (b.Dx()-cw)/2
	y0 := b.Min.Y + (b.Dy()-ch)/3
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, image.Rect(x0, y0, x0+cw, y0+ch), draw.Src, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// AvgColor is the mean colour of img as "#rrggbb" ("#808080" when
// empty). Meant for a tiny image such as the LQIP.
func AvgColor(img image.Image) string {
	b := img.Bounds()
	var r, g, bl, n uint64
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			r += uint64(cr >> 8)
			g += uint64(cg >> 8)
			bl += uint64(cb >> 8)
			n++
		}
	}
	if n == 0 {
		return "#808080"
	}
	return fmt.Sprintf("#%02x%02x%02x", r/n, g/n, bl/n)
}
