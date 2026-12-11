package encode

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/hblabs-co/kit/web/media"
)

// fakeEncoder returns "<fmt> <w>x<h> q<quality>" so tests can see what
// was encoded.
type fakeEncoder struct{ avif bool }

func (f fakeEncoder) WebP(img image.Image, q int) ([]byte, error) {
	return []byte(fmt.Sprintf("webp %dx%d q%d", img.Bounds().Dx(), img.Bounds().Dy(), q)), nil
}

func (f fakeEncoder) AVIF(img image.Image, q int) ([]byte, error) {
	if !f.avif {
		return nil, ErrNoAVIF
	}
	return []byte(fmt.Sprintf("avif %dx%d q%d", img.Bounds().Dx(), img.Bounds().Dy(), q)), nil
}

func (f fakeEncoder) HasAVIF() bool { return f.avif }

func photo(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func encJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// withOrientation inserts an EXIF APP1 segment with orientation o right
// after the SOI marker of a JPEG.
func withOrientation(jpg []byte, o uint16) []byte {
	var tiff bytes.Buffer
	bo := binary.LittleEndian
	tiff.WriteString("II")
	_ = binary.Write(&tiff, bo, uint16(42))
	_ = binary.Write(&tiff, bo, uint32(8))
	_ = binary.Write(&tiff, bo, uint16(1))
	_ = binary.Write(&tiff, bo, uint16(0x0112))
	_ = binary.Write(&tiff, bo, uint16(3))
	_ = binary.Write(&tiff, bo, uint32(1))
	_ = binary.Write(&tiff, bo, o)
	_ = binary.Write(&tiff, bo, uint16(0))
	_ = binary.Write(&tiff, bo, uint32(0))
	seg := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	app := []byte{0xFF, 0xE1}
	app = binary.BigEndian.AppendUint16(app, uint16(len(seg)+2))
	app = append(app, seg...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, app...)
	return append(out, jpg[2:]...)
}

func TestLadder(t *testing.T) {
	r := DefaultRecipe()
	for w, want := range map[int][]int{
		300:  {300},
		500:  {400, 500},
		640:  {400, 640},
		4000: {400, 640, 960, 1280, 1600, 2048},
		2048: {400, 640, 960, 1280, 1600, 2048},
	} {
		if got := r.Ladder(w); !reflect.DeepEqual(got, want) {
			t.Errorf("Ladder(%d) = %v, want %v", w, got, want)
		}
	}
}

func TestSniff(t *testing.T) {
	var g bytes.Buffer
	_ = gif.Encode(&g, photo(2, 2, color.RGBA{A: 255}), nil)
	for want, raw := range map[string][]byte{
		FormatJPEG: encJPEG(t, photo(2, 2, color.RGBA{A: 255})),
		FormatPNG:  encPNG(t, photo(2, 2, color.RGBA{A: 255})),
		FormatWebP: []byte("RIFF\x00\x00\x00\x00WEBPVP8 "),
		FormatHEIC: []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"),
		FormatAVIF: []byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avifmif1miaf"),
		FormatGIF:  g.Bytes(),
		"":         []byte("hello world, not an image"),
	} {
		if got := Sniff(raw); got != want {
			t.Errorf("Sniff = %q, want %q", got, want)
		}
	}
}

func TestPrepareLimitsAndFormats(t *testing.T) {
	jpg := encJPEG(t, photo(100, 50, color.RGBA{200, 10, 10, 255}))
	if _, err := Prepare(jpg, Limits{MaxBytes: 10}, 0); !errors.Is(err, ErrTooLarge) {
		t.Errorf("bytes limit: %v", err)
	}
	if _, err := Prepare(jpg, Limits{MaxPixels: 4999}, 0); !errors.Is(err, ErrTooManyPx) {
		t.Errorf("pixel limit: %v", err)
	}
	if _, err := Prepare(jpg, Limits{MaxPixels: 5000}, 0); err != nil {
		t.Errorf("at the pixel limit: %v", err)
	}
	if _, err := Prepare([]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"), UploadLimits, 0); !errors.Is(err, ErrCorrupt) {
		t.Errorf("heic without images: %v", err)
	}
	for _, raw := range [][]byte{
		[]byte("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avifmif1miaf"),
		[]byte("\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isomiso2"), // an MP4 video
	} {
		if _, err := Prepare(raw, UploadLimits, 0); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%q: %v", raw[4:12], err)
		}
	}
	var g bytes.Buffer
	_ = gif.Encode(&g, photo(2, 2, color.RGBA{A: 255}), nil)
	if _, err := Prepare(g.Bytes(), UploadLimits, 0); !errors.Is(err, ErrUnsupported) {
		t.Errorf("gif: %v", err)
	}
	if _, err := Prepare(jpg[:40], UploadLimits, 0); !errors.Is(err, ErrCorrupt) {
		t.Errorf("truncated: %v", err)
	}
	p, err := Prepare(encPNG(t, photo(30, 20, color.RGBA{1, 2, 3, 255})), UploadLimits, 0)
	if err != nil || p.Format != FormatPNG || p.Width != 30 || p.Master.Bounds().Dx() != 30 {
		t.Errorf("png: %+v %v", p, err)
	}
}

func TestPrepareOrientationAndMaster(t *testing.T) {
	// Stored 400×200 with orientation 6 (rotate 90° CW): upright 200×400.
	src := photo(400, 200, color.RGBA{20, 20, 20, 255})
	for x := 0; x < 40; x++ { // a bright block at the stored top-left
		for y := 0; y < 40; y++ {
			src.SetRGBA(x, y, color.RGBA{250, 250, 250, 255})
		}
	}
	raw := withOrientation(encJPEG(t, src), 6)
	if o := Orientation(raw); o != 6 {
		t.Fatalf("Orientation = %d", o)
	}
	p, err := Prepare(raw, UploadLimits, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.Width != 200 || p.Height != 400 || p.Master.Bounds().Dx() != 200 {
		t.Fatalf("upright size = %d×%d, master %v", p.Width, p.Height, p.Master.Bounds())
	}
	if r, _, _, _ := p.Master.At(190, 10).RGBA(); r>>8 < 200 {
		t.Error("the stored top-left block must end up top-right")
	}
	// Downscaled before rotating: master 100 wide, full size kept.
	p, err = Prepare(raw, UploadLimits, 100)
	if err != nil {
		t.Fatal(err)
	}
	if b := p.Master.Bounds(); b.Dx() != 100 || b.Dy() != 200 || p.Width != 200 || p.Height != 400 {
		t.Errorf("master %v, size %d×%d", b, p.Width, p.Height)
	}
	if r, _, _, _ := p.Master.At(95, 5).RGBA(); r>>8 < 200 {
		t.Error("downscaled master lost the orientation")
	}
}

func TestBuild(t *testing.T) {
	light := photo(2100, 1050, color.RGBA{250, 250, 250, 255})
	p, err := Prepare(encPNG(t, light), Limits{}, DefaultRecipe().MaxWidth())
	if err != nil {
		t.Fatal(err)
	}
	if p.Master.Bounds().Dx() != 2048 || p.Width != 2100 {
		t.Fatalf("master %v", p.Master.Bounds())
	}
	files := Files{}
	src := Source{ID: "events/a/cover", Path: "content/events/a/cover.png", Hash: Hash([]byte("x")), OG: true}
	img, err := Build(p, src, DefaultRecipe(), fakeEncoder{}, files.Put)
	if err != nil {
		t.Fatal(err)
	}
	if img.Width != 2100 || img.Height != 1050 || img.Tone != media.ToneLight || img.Source != src.Path || img.SourceHash != src.Hash {
		t.Errorf("image = %+v", img)
	}
	if len(img.Variants) != 6 || img.Variants[0].Width != 400 || img.Variants[0].Height != 200 || img.Variants[0].AVIF != "" {
		t.Errorf("variants = %+v", img.Variants)
	}
	if got := string(files[img.Variants[5].WebP]); got != "webp 2048x1024 q76" {
		t.Errorf("top variant encoded as %q", got)
	}
	if !strings.HasPrefix(img.Variants[0].WebP, "events/a/cover-400.") || !strings.HasSuffix(img.Variants[0].WebP, ".webp") {
		t.Errorf("name = %s", img.Variants[0].WebP)
	}
	if img.OG == nil || files[img.OG.Path] == nil || Sniff(files[img.OG.Path]) != FormatJPEG {
		t.Errorf("og = %+v", img.OG)
	}
	if img.Color != "#fafafa" || !strings.HasPrefix(img.LQIP, "data:image/webp;base64,") {
		t.Errorf("color %s lqip %s", img.Color, img.LQIP)
	}
	if len(files) != 7 {
		t.Errorf("files = %d", len(files))
	}

	// Same source + recipe → same names, whatever the encoder; AVIF
	// joins when the encoder has it.
	files2 := Files{}
	img2, err := Build(p, src, DefaultRecipe(), fakeEncoder{avif: true}, files2.Put)
	if err != nil {
		t.Fatal(err)
	}
	if img2.Variants[0].WebP != img.Variants[0].WebP || img2.Variants[0].AVIF == "" || len(files2) != 13 {
		t.Errorf("avif build: %+v (%d files)", img2.Variants[0], len(files2))
	}
	// Another recipe version renames everything.
	r := DefaultRecipe()
	r.Version = "v2"
	img3, _ := Build(p, Source{ID: src.ID, Hash: src.Hash}, r, fakeEncoder{}, Files{}.Put)
	if img3.Variants[0].WebP == img.Variants[0].WebP || img3.OG != nil {
		t.Error("recipe version must change the names; no OG unless asked")
	}
	if _, err := Build(p, Source{ID: "x"}, r, fakeEncoder{}, Files{}.Put); err == nil {
		t.Error("missing hash accepted")
	}

	// Small sources keep their size: one exact variant, no upscaling.
	small, _ := Prepare(encPNG(t, photo(300, 200, color.RGBA{10, 10, 10, 255})), Limits{}, 2048)
	img4, _ := Build(small, Source{ID: "s", Hash: "h"}, DefaultRecipe(), fakeEncoder{}, Files{}.Put)
	if len(img4.Variants) != 1 || img4.Variants[0].Width != 300 || img4.Tone != media.ToneDark {
		t.Errorf("small = %+v", img4)
	}
}

func TestExec(t *testing.T) {
	cwebp, err := exec.LookPath("cwebp")
	if err != nil {
		t.Skip("cwebp not installed")
	}
	e := Exec{CWebP: cwebp}
	out, err := e.WebP(photo(64, 32, color.RGBA{9, 99, 199, 255}), 70)
	if err != nil || Sniff(out) != FormatWebP {
		t.Fatalf("cwebp: %v", err)
	}
	if e.HasAVIF() {
		t.Error("no AVIF tool configured")
	}
	if _, err := e.AVIF(photo(2, 2, color.RGBA{}), 50); !errors.Is(err, ErrNoAVIF) {
		t.Errorf("AVIF without a tool: %v", err)
	}
}
