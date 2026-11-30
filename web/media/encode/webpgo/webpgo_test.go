package webpgo

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"testing"

	"golang.org/x/image/webp"

	"github.com/hblabs-co/kit/web/media/encode"
)

func TestEncode(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 2), uint8(y * 3), 90, 255})
		}
	}
	var enc encode.Encoder = Encoder{}
	out, err := enc.WebP(img, 76)
	if err != nil {
		t.Fatal(err)
	}
	if encode.Sniff(out) != encode.FormatWebP {
		t.Fatal("not a WebP")
	}
	back, err := webp.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := back.Bounds(); b.Dx() != 120 || b.Dy() != 80 {
		t.Errorf("decoded %v", b)
	}
	if r, _, _, _ := back.At(100, 10).RGBA(); r>>8 < 170 || r>>8 > 230 {
		t.Errorf("pixel drifted: r=%d", r>>8)
	}
	if enc.HasAVIF() {
		t.Error("no AVIF")
	}
	if _, err := enc.AVIF(img, 50); !errors.Is(err, encode.ErrNoAVIF) {
		t.Error(err)
	}
	files := encode.Files{}
	p, err := encode.Prepare(must(enc.WebP(img, 90)), encode.UploadLimits, 2048)
	if err != nil {
		t.Fatal(err)
	}
	m, err := encode.Build(p, encode.Source{ID: "u/x", Hash: "abc"}, encode.DefaultRecipe(), enc, files.Put)
	if err != nil || len(m.Variants) != 1 || len(files) != 1 {
		t.Fatalf("build from a WebP source: %+v %v", m, err)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
