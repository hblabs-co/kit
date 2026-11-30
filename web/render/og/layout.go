package og

import (
	"image"
	"image/color"
	stddraw "image/draw"
	"math"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Geometry of LayoutPhoto / LayoutBrand (px on the 1200x630 canvas).
const (
	marginX           = 64
	marginTop         = 56
	marginBottom      = 56
	defaultLogoHeight = 64
	defaultPhotoWidth = 520
	markPanelWidth    = 400
	accentRuleW       = 56
	accentRuleH       = 6
	maxTitleLines     = 3
	maxSubtitleLines  = 3
	maxMetaLines      = 3

	eyebrowSize     = 22
	eyebrowTracking = 3
	subtitleSize    = 28
	metaSize        = 24

	titleLeading    = 1.08
	subtitleLeading = 1.38
	metaLeading     = 1.45

	gapLogo     = 36 // logo → content
	gapEyebrow  = 18 // eyebrow → title
	gapTitle    = 22 // title → subtitle
	gapMeta     = 28 // content → meta
	gapRule     = 22 // accent rule → eyebrow
	scrimMaxA   = 0.88
	scrimFloorA = 0.18
)

// Title sizes tried largest-first until the title fits.
var (
	photoTitleSizes = []float64{68, 60, 54, 48, 42, 38}
	brandTitleSizes = []float64{92, 80, 70, 62, 54, 48, 42}
)

// column is the text area of a card.
type column struct {
	x0, x1, top, bottom int
}

func (c column) width() int { return c.x1 - c.x0 }

// colours of one text stack.
type ink struct {
	title, text, muted, accent color.Color
}

// renderPhoto composes LayoutPhoto with a loaded photo.
func renderPhoto(c Card, t Theme, photo image.Image) *image.RGBA {
	p := t.palette()
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	fill(img, img.Bounds(), p.Background)

	pw := t.PhotoWidth
	if pw <= 0 {
		pw = defaultPhotoWidth
	}
	switch c.Placement {
	case PhotoFull:
		coverDraw(img, img.Bounds(), photo, c.Focus)
		scrim(img, p.Scrim)
		col := column{x0: marginX, x1: Width * 62 / 100, top: marginTop, bottom: Height - marginBottom}
		on := ink{title: p.OnPhoto, text: p.OnPhoto, muted: p.OnPhoto, accent: p.OnPhoto}
		drawLogo(img, c, t, col, t.LogoOnDark, p.OnPhoto)
		drawStack(img, c, t, col, on, photoTitleSizes)
		return img
	case PhotoLeft:
		coverDraw(img, image.Rect(0, 0, pw, Height), photo, c.Focus)
		col := column{x0: pw + marginX, x1: Width - marginX, top: marginTop, bottom: Height - marginBottom}
		drawLogo(img, c, t, col, t.Logo, p.Title)
		drawStack(img, c, t, col, ink{p.Title, p.Text, p.Muted, p.Accent}, photoTitleSizes)
		return img
	default:
		coverDraw(img, image.Rect(Width-pw, 0, Width, Height), photo, c.Focus)
		col := column{x0: marginX, x1: Width - pw - marginX, top: marginTop, bottom: Height - marginBottom}
		drawLogo(img, c, t, col, t.Logo, p.Title)
		drawStack(img, c, t, col, ink{p.Title, p.Text, p.Muted, p.Accent}, photoTitleSizes)
		return img
	}
}

// renderBrand composes LayoutBrand.
func renderBrand(c Card, t Theme) *image.RGBA {
	p := t.palette()
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	fill(img, img.Bounds(), p.Background)
	col := column{x0: marginX, x1: Width - marginX, top: marginTop, bottom: Height - marginBottom}
	if t.Mark != nil {
		panel := image.Rect(Width-markPanelWidth, 0, Width, Height)
		fill(img, panel, p.Surface)
		mb := t.Mark.Bounds()
		maxW, maxH := markPanelWidth-2*marginX, Height*58/100
		w, h := fitSize(mb.Dx(), mb.Dy(), maxW, maxH)
		x := panel.Min.X + (markPanelWidth-w)/2
		y := (Height - h) / 2
		xdraw.CatmullRom.Scale(img, image.Rect(x, y, x+w, y+h), t.Mark, mb, xdraw.Over, nil)
		col.x1 = panel.Min.X - marginX
		logo := t.Logo
		if t.Wordmark != nil {
			logo = t.Wordmark
		}
		drawLogo(img, c, t, col, logo, p.Title)
	} else {
		drawLogo(img, c, t, col, t.Logo, p.Title)
	}
	drawStack(img, c, t, col, ink{p.Title, p.Text, p.Muted, p.Accent}, brandTitleSizes)
	return img
}

// drawLogo draws the logo (or the Brand text) at the top of col and
// moves col.top below it.
func drawLogo(img *image.RGBA, c Card, t Theme, col column, logo image.Image, textColor color.Color) {
	lh := t.LogoHeight
	if lh <= 0 {
		lh = defaultLogoHeight
	}
	if logo != nil {
		b := logo.Bounds()
		w, h := fitSize(b.Dx(), b.Dy(), col.width(), lh)
		xdraw.CatmullRom.Scale(img, image.Rect(col.x0, col.top, col.x0+w, col.top+h), logo, b, xdraw.Over, nil)
		return
	}
	if c.Brand == "" {
		return
	}
	face := t.Fonts.face(t.Fonts.label(), 30)
	m := face.Metrics()
	y := col.top + (lh-m.Height.Round())/2 + m.Ascent.Round()
	drawTracked(img, face, textColor, truncateLine(face, c.Brand, fixed.I(col.width()), 0), col.x0, y, 0)
}

// stackPlan is the measured text of one card.
type stackPlan struct {
	title      font.Face
	titleLines []string
	titleLH    int
	subLines   []string
}

// drawStack lays out eyebrow, title and subtitle in the middle of
// col (below the logo band) and the meta lines at its bottom.
func drawStack(img *image.RGBA, c Card, t Theme, col column, in ink, sizes []float64) {
	lh := t.LogoHeight
	if lh <= 0 {
		lh = defaultLogoHeight
	}
	maxW := fixed.I(col.width())
	fonts := t.Fonts

	// Meta lines, anchored to the bottom.
	metaFace := fonts.face(fonts.label(), metaSize)
	metaLH := int(math.Round(metaSize * metaLeading))
	var meta []string
	for _, m := range c.Meta {
		if strings.TrimSpace(m) == "" {
			continue
		}
		if len(meta) == maxMetaLines {
			break
		}
		meta = append(meta, truncateLine(metaFace, m, maxW, 0))
	}
	bottom := col.bottom
	if len(meta) > 0 {
		metaTop := col.bottom - len(meta)*metaLH
		asc := metaFace.Metrics().Ascent.Round()
		half := (metaLH - metaFace.Metrics().Height.Round()) / 2
		for i, m := range meta {
			drawTracked(img, metaFace, in.muted, m, col.x0, metaTop+i*metaLH+half+asc, 0)
		}
		bottom = metaTop - gapMeta
	}

	// Eyebrow.
	eyeFace := fonts.face(fonts.label(), eyebrowSize)
	eyebrow := ""
	if e := strings.TrimSpace(c.Eyebrow); e != "" {
		eyebrow = truncateLine(eyeFace, strings.ToUpper(e), maxW, eyebrowTracking)
	}
	eyeH := 0
	if eyebrow != "" {
		eyeH = eyeFace.Metrics().Height.Round() + gapEyebrow
	}
	ruleH := accentRuleH + gapRule

	top := col.top + lh + gapLogo
	avail := bottom - top

	subFace := fonts.face(fonts.body(), subtitleSize)
	subLH := int(math.Round(subtitleSize * subtitleLeading))
	plan := fitStack(c, fonts, maxW, avail-eyeH-ruleH, sizes, subFace, subLH)

	titleH := len(plan.titleLines) * plan.titleLH
	subH := 0
	if len(plan.subLines) > 0 {
		subH = gapTitle + len(plan.subLines)*subLH
	}
	total := ruleH + eyeH + titleH + subH
	y := top + (avail-total)/2
	if y < top {
		y = top
	}

	// Accent rule.
	fill(img, image.Rect(col.x0, y, col.x0+accentRuleW, y+accentRuleH), in.accent)
	y += ruleH
	if eyebrow != "" {
		drawTracked(img, eyeFace, in.accent, eyebrow, col.x0, y+eyeFace.Metrics().Ascent.Round(), eyebrowTracking)
		y += eyeH
	}
	asc := plan.title.Metrics().Ascent.Round()
	// Display fonts carry generous line gaps; centre the glyphs in
	// the tighter leading.
	off := (plan.titleLH - plan.title.Metrics().Height.Round()) / 2
	for i, line := range plan.titleLines {
		drawTracked(img, plan.title, in.title, line, col.x0, y+i*plan.titleLH+asc+off, 0)
	}
	y += titleH
	if len(plan.subLines) > 0 {
		y += gapTitle
		sAsc := subFace.Metrics().Ascent.Round()
		sOff := (subLH - subFace.Metrics().Height.Round()) / 2
		for i, line := range plan.subLines {
			drawTracked(img, subFace, in.text, line, col.x0, y+i*subLH+sAsc+sOff, 0)
		}
	}
}

// fitStack picks the largest title size whose title (uncut) plus as
// many subtitle lines as possible fit avail. Fallback: the smallest
// size, ellipsized, with the subtitle trimmed to what still fits.
func fitStack(c Card, fonts Fonts, maxW fixed.Int26_6, avail int, sizes []float64, subFace font.Face, subLH int) stackPlan {
	title := strings.TrimSpace(c.Title)
	subAll, _ := wrapBalanced(subFace, c.Subtitle, maxW, maxSubtitleLines, 0)
	subFor := func(room int) []string {
		if len(subAll) == 0 {
			return nil
		}
		n := (room - gapTitle) / subLH
		if n <= 0 {
			return nil
		}
		if n >= len(subAll) {
			return subAll
		}
		lines, _ := wrapBalanced(subFace, c.Subtitle, maxW, n, 0)
		return lines
	}
	for i, size := range sizes {
		face := fonts.face(fonts.display(), size)
		lh := int(math.Round(size * titleLeading))
		lines, cut := wrapBalanced(face, title, maxW, maxTitleLines, 0)
		titleH := len(lines) * lh
		last := i == len(sizes)-1
		if (cut || titleH > avail) && !last {
			continue
		}
		sub := subFor(avail - titleH)
		// Prefer a smaller title over dropping the subtitle entirely
		// while smaller sizes remain.
		if len(subAll) > 0 && len(sub) < min(2, len(subAll)) && !last {
			continue
		}
		if titleH > avail {
			n := max(1, avail/lh)
			lines, _ = wrapBalanced(face, title, maxW, n, 0)
		}
		return stackPlan{title: face, titleLines: lines, titleLH: lh, subLines: sub}
	}
	return stackPlan{} // unreachable: sizes is never empty
}

// fitSize scales (w, h) to fit (maxW, maxH) keeping the aspect ratio.
func fitSize(w, h, maxW, maxH int) (int, int) {
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	s := math.Min(float64(maxW)/float64(w), float64(maxH)/float64(h))
	return max(1, int(math.Round(float64(w)*s))), max(1, int(math.Round(float64(h)*s)))
}

// coverDraw scales src to cover dst (cropping the overflow) and keeps
// focus as close to the centre of dst as the crop allows.
func coverDraw(img *image.RGBA, dst image.Rectangle, src image.Image, focus *Focus) {
	sr := coverRect(src.Bounds(), dst.Dx(), dst.Dy(), focus)
	xdraw.CatmullRom.Scale(img, dst, src, sr, xdraw.Src, nil)
}

// coverRect is the source rectangle that, scaled to dw x dh, covers
// it exactly: the largest rect of that aspect ratio inside b, centred
// on the focal point and clamped to b.
func coverRect(b image.Rectangle, dw, dh int, focus *Focus) image.Rectangle {
	fx, fy := 0.5, 0.5
	if focus != nil {
		fx, fy = clamp01(focus.X), clamp01(focus.Y)
	}
	sw, sh := b.Dx(), b.Dy()
	cw, ch := sw, sh
	if float64(sw)*float64(dh) > float64(sh)*float64(dw) {
		cw = int(math.Round(float64(sh) * float64(dw) / float64(dh)))
	} else {
		ch = int(math.Round(float64(sw) * float64(dh) / float64(dw)))
	}
	x := int(math.Round(fx*float64(sw) - float64(cw)/2))
	y := int(math.Round(fy*float64(sh) - float64(ch)/2))
	x = max(0, min(x, sw-cw))
	y = max(0, min(y, sh-ch))
	return image.Rect(b.Min.X+x, b.Min.Y+y, b.Min.X+x+cw, b.Min.Y+y+ch)
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0.5
	}
	return math.Max(0, math.Min(1, v))
}

// scrim darkens the left side and the bottom of a full-bleed photo
// so light text stays readable: alpha falls from scrimMaxA at the
// left edge to scrimFloorA at the right, plus a bottom ramp.
func scrim(img *image.RGBA, c color.Color) {
	r, g, b, _ := c.RGBA()
	cr, cg, cb := float64(r>>8), float64(g>>8), float64(b>>8)
	for x := 0; x < Width; x++ {
		t := float64(x) / float64(Width-1)
		ax := scrimFloorA + (scrimMaxA-scrimFloorA)*(1-smoothstep(0.15, 0.85, t))
		for y := 0; y < Height; y++ {
			ay := 0.55 * smoothstep(0.55, 1, float64(y)/float64(Height-1))
			a := 1 - (1-ax)*(1-ay)
			i := img.PixOffset(x, y)
			px := img.Pix[i : i+3 : i+3]
			px[0] = uint8(math.Round(float64(px[0])*(1-a) + cr*a))
			px[1] = uint8(math.Round(float64(px[1])*(1-a) + cg*a))
			px[2] = uint8(math.Round(float64(px[2])*(1-a) + cb*a))
		}
	}
}

func smoothstep(e0, e1, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-e0)/(e1-e0)))
	return t * t * (3 - 2*t)
}

func fill(img *image.RGBA, r image.Rectangle, c color.Color) {
	stddraw.Draw(img, r, &image.Uniform{c}, image.Point{}, stddraw.Src)
}
