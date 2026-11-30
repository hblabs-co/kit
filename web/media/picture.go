package media

import (
	"html/template"
	"strconv"
	"strings"
)

// Rendering defaults, used by the zero Renderer.
const (
	// DefaultURLPrefix is where Handler is usually mounted.
	DefaultURLPrefix = "/media/"

	// DefaultFallbackWidth picks the <img src> for browsers that
	// ignore srcset: the smallest variant at least this wide.
	DefaultFallbackWidth = 800

	// DefaultSizes is the sizes attribute when PictureOptions.Sizes
	// is empty.
	DefaultSizes = "100vw"
)

// Renderer turns manifest entries into URLs and markup. The zero value
// uses the defaults above; the package-level URL and Picture use it.
type Renderer struct {
	// URLPrefix is the public path the media root is served under,
	// with a trailing slash. Default DefaultURLPrefix.
	URLPrefix string

	// FallbackWidth selects the variant for <img src>. Default
	// DefaultFallbackWidth.
	FallbackWidth int
}

func (r Renderer) prefix() string {
	if r.URLPrefix == "" {
		return DefaultURLPrefix
	}
	if !strings.HasSuffix(r.URLPrefix, "/") {
		return r.URLPrefix + "/"
	}
	return r.URLPrefix
}

// URL returns the public URL of a media-relative path.
func (r Renderer) URL(p string) string { return r.prefix() + strings.TrimPrefix(p, "/") }

// URL returns the public URL of a media-relative path under
// DefaultURLPrefix.
func URL(p string) string { return Renderer{}.URL(p) }

// PictureOptions controls <picture> rendering.
type PictureOptions struct {
	Alt   string
	Sizes string // the sizes attribute; default DefaultSizes
	Class string // class on the <picture> (or the placeholder)
	// LCP marks the Largest-Contentful-Paint image: eager loading +
	// fetchpriority=high instead of lazy/async.
	LCP bool
}

// Picture renders img with the zero Renderer; see Renderer.Picture.
func Picture(img *Image, o PictureOptions) template.HTML { return Renderer{}.Picture(img, o) }

// Picture renders responsive markup for img: an AVIF <source> when
// every variant has one, a WebP <source>, and an <img> carrying the
// intrinsic size (no layout shift), the alt text, lazy or LCP loading
// hints and the colour + LQIP as background while loading. When the
// manifest knows the image's edge tone, the <picture> carries it as
// data-tone="light" | "dark" (see EdgeTone).
//
// A nil img, or one without variants, renders an empty <span
// data-media-missing role="img"> with the alt text as aria-label, so
// a missing derivative never breaks the layout; the site's boot check
// is expected to report it.
func (r Renderer) Picture(img *Image, o PictureOptions) template.HTML {
	esc := template.HTMLEscapeString
	sizes := o.Sizes
	if sizes == "" {
		sizes = DefaultSizes
	}
	class := ""
	if o.Class != "" {
		class = ` class="` + esc(o.Class) + `"`
	}
	if img == nil || len(img.Variants) == 0 {
		return template.HTML(`<span` + class + ` data-media-missing role="img" aria-label="` + esc(o.Alt) + `"></span>`) //nolint:gosec // escaped
	}
	fw := r.FallbackWidth
	if fw <= 0 {
		fw = DefaultFallbackWidth
	}
	var b strings.Builder
	tone := ""
	if img.Tone != "" {
		tone = ` data-tone="` + esc(img.Tone) + `"`
	}
	b.WriteString("<picture" + class + tone + ">")
	if avif := r.Srcset(img, true); avif != "" {
		b.WriteString(`<source type="image/avif" srcset="` + esc(avif) + `" sizes="` + esc(sizes) + `">`)
	}
	b.WriteString(`<source type="image/webp" srcset="` + esc(r.Srcset(img, false)) + `" sizes="` + esc(sizes) + `">`)
	b.WriteString(`<img src="` + esc(r.URL(img.Closest(fw).WebP)) + `"`)
	b.WriteString(` width="` + strconv.Itoa(img.Width) + `" height="` + strconv.Itoa(img.Height) + `"`)
	b.WriteString(` alt="` + esc(o.Alt) + `"`)
	if o.LCP {
		b.WriteString(` fetchpriority="high" loading="eager" decoding="sync"`)
	} else {
		b.WriteString(` loading="lazy" decoding="async"`)
	}
	if img.LQIP != "" {
		b.WriteString(` style="background:` + esc(img.Color) + ` url(` + esc(img.LQIP) + `) center/cover no-repeat"`)
	}
	b.WriteString("></picture>")
	return template.HTML(b.String()) //nolint:gosec // every dynamic value escaped above
}

// Srcset returns the srcset value for img's WebP ladder, or for its
// AVIF ladder when avif is true ("" unless every variant has an AVIF
// file, so a partial ladder never reaches the browser).
func (r Renderer) Srcset(img *Image, avif bool) string {
	parts := make([]string, 0, len(img.Variants))
	for _, v := range img.Variants {
		p := v.WebP
		if avif {
			if v.AVIF == "" {
				return ""
			}
			p = v.AVIF
		}
		parts = append(parts, r.URL(p)+" "+strconv.Itoa(v.Width)+"w")
	}
	return strings.Join(parts, ", ")
}
