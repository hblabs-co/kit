// Package media is the runtime half of a responsive-image pipeline:
// it reads the manifest an offline build step writes, renders
// <picture> markup with AVIF/WebP srcsets from it, and serves the
// derivative files with immutable caching.
//
// The manifest (by convention media/manifest.json) maps a logical
// image id such as "events/noche-latina/cover" to its intrinsic size,
// an average colour, a blur placeholder (LQIP) and a ladder of width
// variants in WebP and, when the encoder was available, AVIF:
//
//	{
//	  "version": 1,
//	  "images": {
//	    "events/a/cover": {
//	      "source": "content/events/a/cover.png",
//	      "source_hash": "<sha256 of the source>",
//	      "width": 1600, "height": 900,
//	      "color": "#874aba",
//	      "lqip": "data:image/webp;base64,…",
//	      "tone": "dark",
//	      "variants": [{"w": 400, "h": 225, "webp": "events/a/cover-400.<hash>.webp", "avif": "…"}],
//	      "og": {"path": "events/a/cover-og.<hash>.jpg", "w": 1200, "h": 630}
//	    }
//	  }
//	}
//
// Variant file names carry a content hash, so every URL is immutable
// and Handler caches them for a year. The package only reads and
// renders; package encode produces the derivatives (decoding,
// resizing, encoding) for a build tool or an upload handler, which
// writes the manifest with Manifest.Marshal so the format stays
// byte-stable.
package media

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

// ManifestVersion is bumped when the JSON shape changes.
const ManifestVersion = 1

// ManifestFile is the conventional manifest name inside the media
// root. Handler never serves it.
const ManifestFile = "manifest.json"

// ErrVersion is returned (wrapped) by Load when the manifest was
// written for another ManifestVersion.
var ErrVersion = errors.New("media: unsupported manifest version")

// Manifest is the decoded manifest file.
type Manifest struct {
	Version int               `json:"version"`
	Images  map[string]*Image `json:"images"`
}

// Image is one source picture and its derivatives.
type Image struct {
	Source     string `json:"source"`      // source path relative to the site root
	SourceHash string `json:"source_hash"` // sha256 of the source bytes (incremental builds)
	Width      int    `json:"width"`       // intrinsic width after EXIF orientation
	Height     int    `json:"height"`
	Color      string `json:"color"` // average colour, "#rrggbb"
	LQIP       string `json:"lqip"`  // tiny blurred data: URI
	// Tone is the brightness of the image's outer frame, ToneLight or
	// ToneDark (EdgeTone); empty in manifests written before the field
	// existed. Picture exposes it as data-tone so a site can outline a
	// light photo that would otherwise melt into a light card.
	Tone     string    `json:"tone,omitempty"`
	Variants []Variant `json:"variants"`
	OG       *OGImage  `json:"og,omitempty"` // social share card, when the build made one
}

// Variant is one width of the ladder, smallest first. Paths are
// relative to the media root (no leading slash).
type Variant struct {
	Width  int    `json:"w"`
	Height int    `json:"h"`
	WebP   string `json:"webp"`
	AVIF   string `json:"avif,omitempty"`
}

// OGImage is the social share card (typically a 1200×630 JPEG)
// derived from the image.
type OGImage struct {
	Path   string `json:"path"`
	Width  int    `json:"w"`
	Height int    `json:"h"`
}

// New returns an empty manifest of the current version.
func New() *Manifest { return &Manifest{Version: ManifestVersion, Images: map[string]*Image{}} }

// LoadOptions tunes Load. The zero value is fine.
type LoadOptions struct {
	// Generator names the tool that writes the manifest, for the
	// version-mismatch error ("rerun <Generator>"). Default: "the
	// media build".
	Generator string
}

// Load reads and decodes the manifest name from fsys. A missing file
// yields an empty manifest (a fresh checkout before the first media
// build); a manifest of another version fails with ErrVersion.
func Load(fsys fs.FS, name string, opts ...LoadOptions) (*Manifest, error) {
	var o LoadOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Generator == "" {
		o.Generator = "the media build"
	}
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return New(), nil
		}
		return nil, fmt.Errorf("media: read %s: %w", name, err)
	}
	m := New()
	if err := json.Unmarshal(raw, m); err != nil {
		return nil, fmt.Errorf("media: parse %s: %w", name, err)
	}
	if m.Version != ManifestVersion {
		return nil, fmt.Errorf("%w: %s has version %d, want %d — rerun %s", ErrVersion, name, m.Version, ManifestVersion, o.Generator)
	}
	if m.Images == nil {
		m.Images = map[string]*Image{}
	}
	return m, nil
}

// Marshal returns the canonical encoding: two-space indented JSON with
// sorted keys and a trailing newline, so rebuilding an unchanged
// manifest produces an identical file.
func (m *Manifest) Marshal() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Merge returns a new manifest holding the images of every manifest
// in ms; for an id present in several, the later manifest wins. Nil
// manifests are skipped. Typical use: the manifest built into a site,
// overlaid by the entries of images uploaded at runtime.
func Merge(ms ...*Manifest) *Manifest {
	out := New()
	for _, m := range ms {
		if m == nil {
			continue
		}
		for id, img := range m.Images {
			out.Images[id] = img
		}
	}
	return out
}

// Get returns the image or nil. Safe on a nil manifest.
func (m *Manifest) Get(id string) *Image {
	if m == nil {
		return nil
	}
	return m.Images[id]
}

// Has reports whether id has at least one derivative.
func (m *Manifest) Has(id string) bool {
	img := m.Get(id)
	return img != nil && len(img.Variants) > 0
}

// IDsWithPrefix returns all ids starting with prefix, sorted.
func (m *Manifest) IDsWithPrefix(prefix string) []string {
	if m == nil {
		return nil
	}
	var out []string
	for id := range m.Images {
		if strings.HasPrefix(id, prefix) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// Files lists every derivative path the manifest references (variants
// in both formats and OG cards), e.g. to prune stale files.
func (m *Manifest) Files() map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	for _, img := range m.Images {
		for _, v := range img.Variants {
			out[v.WebP] = true
			if v.AVIF != "" {
				out[v.AVIF] = true
			}
		}
		if img.OG != nil {
			out[img.OG.Path] = true
		}
	}
	return out
}

// Largest returns the widest variant (the zero Variant when there are
// none).
func (img *Image) Largest() Variant {
	if len(img.Variants) == 0 {
		return Variant{}
	}
	return img.Variants[len(img.Variants)-1]
}

// Closest returns the smallest variant at least w wide, or the
// largest when none is.
func (img *Image) Closest(w int) Variant {
	for _, v := range img.Variants {
		if v.Width >= w {
			return v
		}
	}
	return img.Largest()
}
