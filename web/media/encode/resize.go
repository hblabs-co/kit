package encode

import (
	"image"
	"image/color"

	"golang.org/x/image/draw"
)

// Resize scales src to w×h; src itself when it already has that size.
// Shrinking uses an area-averaging (box) filter that streams the source
// row by row, so its memory is the destination plus two rows: x/image's
// Catmull-Rom keeps a float64 buffer of destination width × source
// height (a 4000×3000 photo scaled to 2048 wide needs ~200 MB there).
// Enlarging (or keeping one axis) falls back to Catmull-Rom.
func Resize(src image.Image, w, h int) image.Image {
	b := src.Bounds()
	if b.Dx() == w && b.Dy() == h {
		return src
	}
	if w <= b.Dx() && h <= b.Dy() {
		return Downscale(src, w, h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return dst
}

// tap is one source pixel's share of a destination pixel.
type tap struct {
	i int
	w float32
}

// coverage maps n source pixels onto m destination pixels (m <= n):
// destination pixel d covers the source interval [d·n/m, (d+1)·n/m),
// each overlapped source pixel weighted by its overlap (weights sum to 1).
func coverage(n, m int) [][]tap {
	out := make([][]tap, m)
	s := float64(n) / float64(m)
	for d := 0; d < m; d++ {
		lo, hi := float64(d)*s, float64(d+1)*s
		for i := int(lo); i < n && float64(i) < hi; i++ {
			ov := min(hi, float64(i+1)) - max(lo, float64(i))
			if ov > 0 {
				out[d] = append(out[d], tap{i, float32(ov / s)})
			}
		}
	}
	return out
}

// Downscale shrinks src to w×h (w, h no larger than src) by area
// averaging in premultiplied RGBA.
func Downscale(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 || sw <= 0 || sh <= 0 {
		return dst
	}
	xs, ys := coverage(sw, w), coverage(sh, h)
	line := make([]float32, sw*4) // one source row
	hrow := make([]float32, w*4)  // that row, shrunk horizontally
	acc := make([]float32, w*4)   // the destination row being built
	cached := -1
	for dy := 0; dy < h; dy++ {
		clear(acc)
		for _, ty := range ys[dy] {
			if ty.i != cached {
				readRow(src, b, ty.i, line)
				for dx := 0; dx < w; dx++ {
					var r, g, bl, a float32
					for _, tx := range xs[dx] {
						p := line[tx.i*4 : tx.i*4+4]
						r += p[0] * tx.w
						g += p[1] * tx.w
						bl += p[2] * tx.w
						a += p[3] * tx.w
					}
					o := hrow[dx*4 : dx*4+4]
					o[0], o[1], o[2], o[3] = r, g, bl, a
				}
				cached = ty.i
			}
			for k, v := range hrow {
				acc[k] += v * ty.w
			}
		}
		pix := dst.Pix[dy*dst.Stride : dy*dst.Stride+w*4]
		for k, v := range acc {
			pix[k] = uint8(min(255, max(0, v+0.5)))
		}
	}
	return dst
}

// readRow converts source row y (relative to b) to premultiplied RGBA
// floats, with fast paths for the decoders' image types.
func readRow(src image.Image, b image.Rectangle, y int, out []float32) {
	sy := b.Min.Y + y
	switch m := src.(type) {
	case *image.YCbCr:
		for x := 0; x < b.Dx(); x++ {
			sx := b.Min.X + x
			yi, ci := m.YOffset(sx, sy), m.COffset(sx, sy)
			r, g, bl := color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
			out[x*4], out[x*4+1], out[x*4+2], out[x*4+3] = float32(r), float32(g), float32(bl), 255
		}
	case *image.RGBA:
		row := m.Pix[m.PixOffset(b.Min.X, sy):]
		for k := 0; k < b.Dx()*4; k++ {
			out[k] = float32(row[k])
		}
	case *image.NRGBA:
		row := m.Pix[m.PixOffset(b.Min.X, sy):]
		for x := 0; x < b.Dx(); x++ {
			a := float32(row[x*4+3]) / 255
			out[x*4], out[x*4+1], out[x*4+2], out[x*4+3] = float32(row[x*4])*a, float32(row[x*4+1])*a, float32(row[x*4+2])*a, float32(row[x*4+3])
		}
	case *image.Gray:
		row := m.Pix[m.PixOffset(b.Min.X, sy):]
		for x := 0; x < b.Dx(); x++ {
			v := float32(row[x])
			out[x*4], out[x*4+1], out[x*4+2], out[x*4+3] = v, v, v, 255
		}
	default:
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, a := src.At(b.Min.X+x, sy).RGBA()
			out[x*4], out[x*4+1], out[x*4+2], out[x*4+3] = float32(r>>8), float32(g>>8), float32(bl>>8), float32(a>>8)
		}
	}
}
