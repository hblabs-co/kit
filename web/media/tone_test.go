package media

import (
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"strings"
	"testing"
)

func filled(w, h int, frame, center color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{frame}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(w/5, h/5, w*4/5, h*4/5), &image.Uniform{center}, image.Point{}, draw.Src)
	return img
}

func TestEdgeTone(t *testing.T) {
	white := color.RGBA{255, 255, 255, 255}
	paper := color.RGBA{240, 236, 228, 255}
	night := color.RGBA{26, 18, 101, 255}
	for name, tc := range map[string]struct {
		img  image.Image
		want string
	}{
		"logo on white":         {filled(940, 788, white, night), ToneLight},
		"pale backdrop":         {filled(300, 400, paper, night), ToneLight},
		"dark photo":            {filled(800, 600, night, white), ToneDark},
		"transparent png frame": {filled(200, 200, color.RGBA{}, night), ToneLight},
		"one pixel":             {filled(1, 1, white, white), ToneLight},
		"empty":                 {image.NewRGBA(image.Rect(0, 0, 0, 0)), ToneDark},
	} {
		if got := EdgeTone(tc.img); got != tc.want {
			t.Errorf("%s: EdgeTone = %q, want %q", name, got, tc.want)
		}
	}
	// Bright sky only along the top edge: still dark.
	sky := filled(800, 600, night, night)
	draw.Draw(sky, image.Rect(0, 0, 800, 60), &image.Uniform{white}, image.Point{}, draw.Src)
	if got := EdgeTone(sky); got != ToneDark {
		t.Errorf("sky strip: %q", got)
	}
}

func TestPictureTone(t *testing.T) {
	img := sample()
	if strings.Contains(string(Picture(img, PictureOptions{})), "data-tone") {
		t.Error("no tone, no attribute")
	}
	img.Tone = ToneLight
	if got := string(Picture(img, PictureOptions{Class: "x"})); !strings.HasPrefix(got, `<picture class="x" data-tone="light">`) {
		t.Errorf("tone attribute: %s", got)
	}
}

func TestToneJSON(t *testing.T) {
	b, _ := json.Marshal(&Image{Color: "#fff"})
	if strings.Contains(string(b), "tone") {
		t.Errorf("empty tone must be omitted: %s", b)
	}
	var img Image
	if err := json.Unmarshal([]byte(`{"color":"#fff","tone":"light","variants":[]}`), &img); err != nil || img.Tone != ToneLight {
		t.Errorf("decode tone: %+v %v", img, err)
	}
}
