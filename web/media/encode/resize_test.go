package encode

import (
	"image"
	"image/color"
	"testing"
)

func TestDownscale(t *testing.T) {
	// A 4×2 checkerboard of black/white 2×2 blocks averages to two greys.
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			if x < 2 {
				src.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
			} else {
				src.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
			}
		}
	}
	d := Downscale(src, 2, 1)
	if c := d.RGBAAt(0, 0); c.R != 255 || c.A != 255 {
		t.Errorf("left = %v", c)
	}
	if c := d.RGBAAt(1, 0); c.R != 0 {
		t.Errorf("right = %v", c)
	}
	// Non-integer ratio: 3 → 2 splits the middle pixel.
	row := image.NewGray(image.Rect(0, 0, 3, 1))
	row.Pix = []uint8{0, 90, 180}
	g := Downscale(row, 2, 1)
	if l, r := g.RGBAAt(0, 0).R, g.RGBAAt(1, 0).R; l != 30 || r != 150 {
		t.Errorf("3→2 = %d, %d", l, r)
	}
	// YCbCr (JPEG) and NRGBA paths agree with At().
	yc := image.NewYCbCr(image.Rect(0, 0, 8, 8), image.YCbCrSubsampleRatio420)
	for i := range yc.Y {
		yc.Y[i] = 200
	}
	for i := range yc.Cb {
		yc.Cb[i], yc.Cr[i] = 100, 160
	}
	want := color.RGBAModel.Convert(yc.At(0, 0)).(color.RGBA)
	if c := Downscale(yc, 3, 3).RGBAAt(1, 1); c != want {
		t.Errorf("ycbcr = %v, want %v", c, want)
	}
	nr := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for i := range nr.Pix {
		nr.Pix[i] = 200
	}
	if c := Downscale(nr, 1, 1).RGBAAt(0, 0); c.A != 200 || c.R != 157 {
		t.Errorf("nrgba premultiplied = %v", c)
	}
	if r := Resize(src, 8, 4).Bounds(); r.Dx() != 8 {
		t.Error("upscale path")
	}
	if Resize(src, 4, 2) != image.Image(src) {
		t.Error("same size returns src")
	}
}
