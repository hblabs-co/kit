package encode

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // register decoders
	_ "image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Limits bound what Prepare accepts. Zero fields mean no limit.
type Limits struct {
	// MaxBytes caps the encoded source size.
	MaxBytes int64
	// MaxPixels caps width × height, checked on the header before the
	// image is decoded (a 40 MP JPEG decodes to ~60 MB, a PNG of the same
	// size to 160 MB).
	MaxPixels int
}

// UploadLimits suit uploads from phones and cameras on a small server:
// 20 MB and 40 megapixels.
var UploadLimits = Limits{MaxBytes: 20 << 20, MaxPixels: 40_000_000}

// Prepare errors; test with errors.Is.
var (
	ErrTooLarge    = errors.New("encode: file too large")
	ErrTooManyPx   = errors.New("encode: too many pixels")
	ErrHEIC        = errors.New("encode: HEIC/HEIF is not supported")
	ErrUnsupported = errors.New("encode: unsupported image format")
	ErrCorrupt     = errors.New("encode: image cannot be decoded")
)

// Formats Sniff recognises.
const (
	FormatJPEG = "jpeg"
	FormatPNG  = "png"
	FormatWebP = "webp"
	FormatHEIC = "heic" // HEIC/HEIF/AVIF containers (ISO BMFF "ftyp")
	FormatGIF  = "gif"
)

// Sniff names the format of raw from its magic bytes ("" when unknown).
func Sniff(raw []byte) string {
	switch {
	case len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF:
		return FormatJPEG
	case bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")):
		return FormatPNG
	case len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP":
		return FormatWebP
	case bytes.HasPrefix(raw, []byte("GIF8")):
		return FormatGIF
	case len(raw) >= 12 && string(raw[4:8]) == "ftyp":
		return FormatHEIC
	}
	return ""
}

// Prepared is a decoded source ready for Build.
type Prepared struct {
	// Master is the upright image, at most the maxWidth given to Prepare.
	Master image.Image
	// Width and Height are the upright size of the full source (the
	// manifest's intrinsic size).
	Width, Height int
	// Format is what Sniff found.
	Format string
}

// Prepare checks raw against lim, decodes it, applies the JPEG EXIF
// orientation and scales it down to at most maxWidth (0 = keep the full
// size). The scaling happens before the rotation, so only the master is
// ever held as RGBA.
func Prepare(raw []byte, lim Limits, maxWidth int) (*Prepared, error) {
	if lim.MaxBytes > 0 && int64(len(raw)) > lim.MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", ErrTooLarge, len(raw), lim.MaxBytes)
	}
	format := Sniff(raw)
	switch format {
	case FormatJPEG, FormatPNG, FormatWebP:
	case FormatHEIC:
		return nil, ErrHEIC
	default:
		return nil, ErrUnsupported
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrCorrupt
	}
	if lim.MaxPixels > 0 && cfg.Width*cfg.Height > lim.MaxPixels {
		return nil, fmt.Errorf("%w: %d×%d, limit %d", ErrTooManyPx, cfg.Width, cfg.Height, lim.MaxPixels)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	o := 1
	if format == FormatJPEG {
		o = Orientation(raw)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if o >= 5 { // rotated by 90°: upright width is the stored height
		w, h = h, w
	}
	mw, mh := w, h
	if maxWidth > 0 && w > maxWidth {
		mw = maxWidth
		mh = max(1, int(float64(h)*float64(mw)/float64(w)))
	}
	sw, sh := mw, mh
	if o >= 5 {
		sw, sh = mh, mw
	}
	var master image.Image
	if sw == b.Dx() && sh == b.Dy() {
		master = src
	} else {
		dst := image.NewRGBA(image.Rect(0, 0, sw, sh))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
		master = dst
	}
	return &Prepared{Master: Orient(master, o), Width: w, Height: h, Format: format}, nil
}
