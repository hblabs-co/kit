package media

import "image"

// Image tones (Image.Tone).
const (
	ToneLight = "light"
	ToneDark  = "dark"
)

// Edge-tone thresholds: a frame pixel counts as light at a luma of at
// least LightLuma (0..1, Rec. 709 weights on the sRGB values), and the
// image is ToneLight when at least LightShare of its frame is light. A
// logo on white or a studio shot on a pale backdrop qualifies; a photo
// with a bright sky only along the top edge does not.
const (
	LightLuma  = 0.86
	LightShare = 0.5
)

// EdgeTone classifies the outer frame of img (the outer 8 % on every
// side, where a light photo would meet a light card and where card
// badges usually overlap it) as ToneLight or ToneDark. Fully
// transparent pixels count as light: the surface behind shows through.
// It samples a grid of at most ~96 points per axis, so it is cheap on
// a full-size source. An empty image is ToneDark.
func EdgeTone(img image.Image) string {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return ToneDark
	}
	fx := max(1, w*8/100)
	fy := max(1, h*8/100)
	sx := max(1, w/96)
	sy := max(1, h/96)
	var light, n int
	for y := b.Min.Y; y < b.Max.Y; y += sy {
		inY := y-b.Min.Y < fy || b.Max.Y-1-y < fy
		for x := b.Min.X; x < b.Max.X; x += sx {
			if !inY && x-b.Min.X >= fx && b.Max.X-1-x >= fx {
				continue
			}
			n++
			r, g, bl, a := img.At(x, y).RGBA()
			if a < 0x8000 {
				light++
				continue
			}
			// Un-premultiply, then Rec. 709 luma on 0..1.
			luma := (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(bl)) / float64(a)
			if luma >= LightLuma {
				light++
			}
		}
	}
	if n > 0 && float64(light) >= LightShare*float64(n) {
		return ToneLight
	}
	return ToneDark
}
