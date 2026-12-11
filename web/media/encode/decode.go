package encode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg" // register decoders
	_ "image/png"

	_ "github.com/gen2brain/h265/heic"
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
// 20 MB and 50 megapixels (a 48 MP iPhone photo, 8064×6048).
var UploadLimits = Limits{MaxBytes: 20 << 20, MaxPixels: 50_000_000}

// Prepare errors; test with errors.Is.
var (
	ErrTooLarge    = errors.New("encode: file too large")
	ErrTooManyPx   = errors.New("encode: too many pixels")
	ErrUnsupported = errors.New("encode: unsupported image format")
	ErrCorrupt     = errors.New("encode: image cannot be decoded")
)

// Formats Sniff recognises.
const (
	FormatJPEG = "jpeg"
	FormatPNG  = "png"
	FormatWebP = "webp"
	FormatHEIC = "heic" // HEIF with HEVC images (iPhone photos)
	FormatAVIF = "avif" // HEIF with AV1 images: recognised, not decoded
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
		return ftypFormat(raw)
	}
	return ""
}

// ftypFormat tells HEIC from AVIF (and from MP4/MOV videos, which share
// the container) by the brands of the leading ftyp box.
func ftypFormat(raw []byte) string {
	n := min(int(binary.BigEndian.Uint32(raw)), len(raw))
	var hevc, av1, generic bool
	for i := 8; i+4 <= n; i += 4 {
		if i == 12 { // minor version, not a brand
			continue
		}
		switch string(raw[i : i+4]) {
		case "heic", "heix", "heim", "heis", "hevc", "hevx", "hevm", "hevs":
			hevc = true
		case "avif", "avis":
			av1 = true
		case "mif1", "msf1":
			generic = true
		}
	}
	switch {
	case hevc:
		return FormatHEIC
	case av1:
		return FormatAVIF
	case generic:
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

// Check runs the checks Prepare makes before decoding: the byte limit,
// a supported format (JPEG, PNG, WebP, HEIC), a readable header and the
// pixel limit. It returns the format. A server can call it while the
// upload is still on screen and Prepare later in a worker.
func Check(raw []byte, lim Limits) (string, error) {
	if lim.MaxBytes > 0 && int64(len(raw)) > lim.MaxBytes {
		return "", fmt.Errorf("%w: %d bytes, limit %d", ErrTooLarge, len(raw), lim.MaxBytes)
	}
	format := Sniff(raw)
	switch format {
	case FormatJPEG, FormatPNG, FormatWebP, FormatHEIC:
	default:
		return "", ErrUnsupported
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return "", ErrCorrupt
	}
	px := cfg.Width * cfg.Height
	if format == FormatHEIC && cfg.ColorModel == color.NRGBA64Model {
		px *= deepHEICCost
	}
	if lim.MaxPixels > 0 && px > lim.MaxPixels {
		return "", fmt.Errorf("%w: %d×%d, limit %d", ErrTooManyPx, cfg.Width, cfg.Height, lim.MaxPixels)
	}
	return format, nil
}

// Prepare checks raw against lim (Check), decodes it, applies the
// orientation (JPEG EXIF, HEIC irot/imir) and scales it down to at most
// maxWidth (0 = keep the full size). The scaling (area averaging,
// streamed row by row) happens before the rotation, so only the master
// is ever held as RGBA: a 48 MP JPEG or HEIC peaks at its decoded YCbCr
// planes (~75 MB) plus the master.
func Prepare(raw []byte, lim Limits, maxWidth int) (*Prepared, error) {
	format, err := Check(raw, lim)
	if err != nil {
		return nil, err
	}
	var src image.Image
	o := 1
	switch format {
	case FormatHEIC:
		src, err = decodeHEIC(raw, lim)
		o = heifOrientation(raw)
	case FormatJPEG:
		src, _, err = image.Decode(bytes.NewReader(raw))
		o = Orientation(raw)
	default:
		src, _, err = image.Decode(bytes.NewReader(raw))
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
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
	master := Resize(src, sw, sh) // area average: no full-size buffers
	return &Prepared{Master: Orient(master, o), Width: w, Height: h, Format: format}, nil
}
