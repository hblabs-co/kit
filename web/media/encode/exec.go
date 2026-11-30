package encode

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
)

// Exec is an Encoder that runs the reference command-line encoders, for
// build tools on a developer machine or in CI: cwebp (required) and,
// for AVIF, avifenc or macOS sips. Each call writes the image as an
// uncompressed PNG to a temporary directory and reads the result back.
type Exec struct {
	CWebP   string // path of cwebp
	AVIFEnc string // path of avifenc ("" = none)
	Sips    string // path of macOS sips, the AVIF fallback ("" = none)
}

// HasAVIF reports whether avifenc or sips is set.
func (e Exec) HasAVIF() bool { return e.AVIFEnc != "" || e.Sips != "" }

// WebP runs cwebp -q quality -m 5 -sharp_yuv -metadata none.
func (e Exec) WebP(img image.Image, quality int) ([]byte, error) {
	if e.CWebP == "" {
		return nil, fmt.Errorf("encode: cwebp not configured")
	}
	return e.run(img, ".webp", func(in, out string) *exec.Cmd {
		return exec.Command(e.CWebP, "-quiet", "-q", fmt.Sprint(quality), "-m", "5", "-metadata", "none", "-sharp_yuv", in, "-o", out)
	})
}

// AVIF runs avifenc -q quality -s 6, or sips when there is no avifenc.
func (e Exec) AVIF(img image.Image, quality int) ([]byte, error) {
	switch {
	case e.AVIFEnc != "":
		return e.run(img, ".avif", func(in, out string) *exec.Cmd {
			return exec.Command(e.AVIFEnc, "-q", fmt.Sprint(quality), "-s", "6", in, out)
		})
	case e.Sips != "":
		return e.run(img, ".avif", func(in, out string) *exec.Cmd {
			return exec.Command(e.Sips, "-s", "format", "avif", "-s", "formatOptions", fmt.Sprint(quality), in, "--out", out)
		})
	}
	return nil, ErrNoAVIF
}

func (e Exec) run(img image.Image, ext string, cmd func(in, out string) *exec.Cmd) ([]byte, error) {
	dir, err := os.MkdirTemp("", "kit-encode-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "in.png"), filepath.Join(dir, "out"+ext)
	f, err := os.Create(in)
	if err != nil {
		return nil, err
	}
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(f, img); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	c := cmd(in, out)
	if b, err := c.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("encode: %s: %v: %s", filepath.Base(c.Path), err, b)
	}
	return os.ReadFile(out)
}
