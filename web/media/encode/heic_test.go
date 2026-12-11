package encode

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"os"
	"testing"

	"github.com/gen2brain/h265/heic"
)

// testdata/quad.heic is what an iPhone writes, shrunk: macOS `sips -s
// format heic` from a 96×64 JPEG with EXIF orientation 6, so the pixels
// are stored sideways (red top-left, green top-right, blue bottom-left,
// white bottom-right) with irot 3 (a quarter turn clockwise).
func quadHEIC(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/quad.heic")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPrepareHEIC(t *testing.T) {
	raw := quadHEIC(t)
	if f, err := Check(raw, UploadLimits); f != FormatHEIC || err != nil {
		t.Fatalf("Check = %q, %v", f, err)
	}
	if _, err := Check(raw, Limits{MaxPixels: 96*64 - 1}); !errors.Is(err, ErrTooManyPx) {
		t.Errorf("pixel limit: %v", err)
	}
	if got := heifOrientation(raw); got != 6 {
		t.Errorf("heifOrientation = %d, want 6", got)
	}
	p, err := Prepare(raw, UploadLimits, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != FormatHEIC || p.Width != 64 || p.Height != 96 || p.Master.Bounds().Size() != image.Pt(64, 96) {
		t.Fatalf("upright %d×%d, master %v", p.Width, p.Height, p.Master.Bounds())
	}
	for _, c := range []struct {
		x, y    int
		r, g, b uint32
	}{
		{48, 24, 220, 30, 30},   // red: stored top-left, now top-right
		{48, 72, 30, 200, 30},   // green: bottom-right
		{16, 24, 30, 30, 220},   // blue: top-left
		{16, 72, 240, 240, 240}, // white: bottom-left
	} {
		r, g, b, _ := p.Master.At(c.x, c.y).RGBA()
		if !near(r>>8, c.r) || !near(g>>8, c.g) || !near(b>>8, c.b) {
			t.Errorf("(%d,%d) = %d,%d,%d, want %d,%d,%d", c.x, c.y, r>>8, g>>8, b>>8, c.r, c.g, c.b)
		}
	}
	// Scaled to a master width like any upload.
	if p, err := Prepare(raw, UploadLimits, 32); err != nil || p.Master.Bounds().Size() != image.Pt(32, 48) || p.Width != 64 {
		t.Errorf("master: %v %v", p.Master.Bounds(), err)
	}
	if _, err := Prepare(raw[:len(raw)-100], UploadLimits, 0); !errors.Is(err, ErrCorrupt) {
		t.Errorf("truncated: %v", err)
	}
}

// TestHEIFOrientation checks every irot × imir combination against the
// decoder's own AutoRotate. The fixture's irot payload is rewritten in
// place, and its pixi property (associated with the primary image,
// 16 bytes) becomes an imir box of the same size.
func TestHEIFOrientation(t *testing.T) {
	raw := quadHEIC(t)
	irot := bytes.Index(raw, []byte("irot")) + 4
	pixi := bytes.Index(raw, []byte("\x00\x00\x00\x10pixi"))
	if irot < 4 || pixi < 0 {
		t.Fatal("fixture layout changed")
	}
	for angle := range 4 {
		for axis := -1; axis <= 1; axis++ {
			f := bytes.Clone(raw)
			f[irot] = byte(angle)
			if axis >= 0 {
				copy(f[pixi:], []byte("\x00\x00\x00\x10imir"))
				f[pixi+8] = byte(axis)
			}
			want, err := heic.Decode(bytes.NewReader(f), heic.Options{AutoRotate: true})
			if err != nil {
				t.Fatal(err)
			}
			p, err := Prepare(f, Limits{}, 0)
			if err != nil {
				t.Fatal(err)
			}
			if p.Master.Bounds().Size() != want.Bounds().Size() {
				t.Errorf("irot %d imir %d: size %v, want %v", angle, axis, p.Master.Bounds().Size(), want.Bounds().Size())
				continue
			}
			b := want.Bounds()
			for _, pt := range []image.Point{{b.Dx() / 4, b.Dy() / 4}, {b.Dx() * 3 / 4, b.Dy() / 4}, {b.Dx() / 4, b.Dy() * 3 / 4}} {
				wr, wg, wb, _ := want.At(pt.X, pt.Y).RGBA()
				r, g, bl, _ := p.Master.At(pt.X, pt.Y).RGBA()
				if !near(r>>8, wr>>8) || !near(g>>8, wg>>8) || !near(bl>>8, wb>>8) {
					t.Errorf("irot %d imir %d at %v: %d,%d,%d, want %d,%d,%d", angle, axis, pt, r>>8, g>>8, bl>>8, wr>>8, wg>>8, wb>>8)
				}
			}
		}
	}
}

// TestPrepareHEICColor: files the planes cannot be read as full-range
// BT.601 from (limited range here) are converted by the decoder, and a
// HEIC above 8 bits counts deepHEICCost times against the pixel limit.
func TestPrepareHEICColor(t *testing.T) {
	src := photo(64, 64, color.RGBA{30, 200, 60, 255})
	enc := func(o heic.EncodeOptions) []byte {
		var buf bytes.Buffer
		if err := heic.Encode(&buf, src, o); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	check := func(name string, raw []byte) {
		t.Helper()
		want, err := heic.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		p, err := Prepare(raw, UploadLimits, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wr, wg, wb, _ := want.At(32, 32).RGBA()
		r, g, b, _ := p.Master.At(32, 32).RGBA()
		if !near(r>>8, wr>>8) || !near(g>>8, wg>>8) || !near(b>>8, wb>>8) {
			t.Errorf("%s: %d,%d,%d, decoder says %d,%d,%d", name, r>>8, g>>8, b>>8, wr>>8, wg>>8, wb>>8)
		}
	}
	full := enc(heic.EncodeOptions{Quality: 90})
	check("8-bit", full)

	limited := bytes.Clone(full)
	nclx := bytes.Index(limited, []byte("colrnclx"))
	if nclx < 0 {
		t.Fatal("no nclx colr box")
	}
	limited[nclx+14] &^= 0x80 // full_range_flag off
	check("limited range", limited)

	deep := enc(heic.EncodeOptions{Quality: 90, BitDepth: 10})
	check("10-bit", deep)
	if _, err := Check(deep, Limits{MaxPixels: 64 * 64 * deepHEICCost}); err != nil {
		t.Errorf("10-bit at its limit: %v", err)
	}
	if _, err := Check(deep, Limits{MaxPixels: 64*64*deepHEICCost - 1}); !errors.Is(err, ErrTooManyPx) {
		t.Errorf("10-bit over its limit: %v", err)
	}
}

func near(a, b uint32) bool { return a+6 >= b && b+6 >= a }
