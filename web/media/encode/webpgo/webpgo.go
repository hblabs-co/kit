// Package webpgo is a cgo-free WebP encoder for encode.Build: libwebp
// translated to Go (github.com/gen2brain/webp, wasm2go), so it runs in a
// static, distroless container without cwebp.
//
// Build servers with -tags nodynamic: without it gen2brain/webp links
// purego to try a system libwebp first, which makes a CGO_ENABLED=0
// Linux binary dynamically linked (it then fails to start in a static
// image).
//
// Cost, measured on a 2048×1536 photo: ~0.4 s and ~40 MB transient
// memory per encode. AVIF is not offered: the same approach for libavif
// (gen2brain/avif) peaks above 500 MB, too much for a small pod.
package webpgo

import (
	"bytes"
	"image"

	"github.com/gen2brain/webp"

	"github.com/hblabs-co/kit/web/media/encode"
)

// Method is libwebp's speed/size trade-off (0 fast … 6 small); 4 is
// libwebp's default and about twice as fast as the 5 the Exec encoder
// uses, at a few percent larger files.
const Method = 4

// Encoder is the cgo-free encode.Encoder (WebP only).
type Encoder struct{}

var _ encode.Encoder = Encoder{}

// WebP encodes img lossy at quality, without metadata.
func (Encoder) WebP(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, webp.Options{Quality: quality, Method: Method}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// AVIF always fails with encode.ErrNoAVIF.
func (Encoder) AVIF(image.Image, int) ([]byte, error) { return nil, encode.ErrNoAVIF }

// HasAVIF is false.
func (Encoder) HasAVIF() bool { return false }
