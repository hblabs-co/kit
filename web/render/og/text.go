package og

import (
	"image"
	"image/color"
	"image/draw"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// ellipsis ends a line that had to be cut.
const ellipsis = "…"

// renderText is LayoutText: the original card (brand line, centred
// title + subtitle block, bottom accent strip).
func renderText(c Card, theme Theme) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(img, img.Bounds(), &image.Uniform{theme.Background}, image.Point{}, draw.Src)

	if theme.AccentBar > 0 {
		barRect := image.Rect(0, Height-theme.AccentBar, Width, Height)
		draw.Draw(img, barRect, &image.Uniform{theme.AccentColor}, image.Point{}, draw.Src)
	}

	maxTextWidth := fixed.I(Width - 2*theme.PaddingX)

	if c.Brand != "" {
		brandY := theme.PaddingY + theme.BrandFace.Metrics().Ascent.Round()
		drawText(img, theme.BrandFace, theme.BrandColor, c.Brand, theme.PaddingX, brandY)
	}

	titleLines := wrapText(theme.TitleFace, c.Title, maxTextWidth)
	subLines := wrapText(theme.SubtitleFace, c.Subtitle, maxTextWidth)

	titleLineH := theme.TitleFace.Metrics().Height.Round() + theme.TitleLineGap
	subLineH := theme.SubtitleFace.Metrics().Height.Round() + theme.SubtitleLineGap

	titleBlockH := len(titleLines) * titleLineH
	subBlockH := 0
	if len(subLines) > 0 {
		subBlockH = len(subLines)*subLineH + theme.TitleSubtitleGap
	}
	totalH := titleBlockH + subBlockH

	// Vertically center the title+subtitle block in the area below
	// the brand line, leaving padding at top and the accent bar at
	// the bottom.
	availTop := theme.PaddingY*2 + theme.BrandFace.Metrics().Height.Round()
	availBottom := Height - theme.PaddingY - theme.AccentBar
	startY := availTop + (availBottom-availTop-totalH)/2
	if startY < availTop {
		startY = availTop
	}

	titleAscent := theme.TitleFace.Metrics().Ascent.Round()
	for i, line := range titleLines {
		y := startY + titleAscent + i*titleLineH
		drawText(img, theme.TitleFace, theme.TitleColor, line, theme.PaddingX, y)
	}

	if len(subLines) > 0 {
		subStart := startY + titleBlockH + theme.TitleSubtitleGap
		subAscent := theme.SubtitleFace.Metrics().Ascent.Round()
		for i, line := range subLines {
			y := subStart + subAscent + i*subLineH
			drawText(img, theme.SubtitleFace, theme.SubtitleColor, line, theme.PaddingX, y)
		}
	}
	return img
}

// drawText writes s onto dst using face/col. (x, y) is the baseline
// of the first glyph — adjust by face.Metrics().Ascent if you want
// y to be the top of the line.
func drawText(dst *image.RGBA, face font.Face, col color.Color, s string, x, y int) {
	d := &font.Drawer{
		Dst:  dst,
		Src:  &image.Uniform{col},
		Face: face,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(s)
}

// wrapText breaks text into lines that fit within maxWidth using the
// face's actual glyph advances (so it tracks kerning, not just byte
// counts). Returns nil for empty input. Words longer than maxWidth
// are placed alone on a line — the result will overflow rather than
// hyphenate. LayoutText keeps this behaviour; the newer layouts use
// textBox, which breaks long words and ellipsizes.
func wrapText(face font.Face, text string, maxWidth fixed.Int26_6) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	words := strings.Fields(text)
	var lines []string
	current := words[0]
	for _, w := range words[1:] {
		candidate := current + " " + w
		if measureWidth(face, candidate) > maxWidth {
			lines = append(lines, current)
			current = w
		} else {
			current = candidate
		}
	}
	return append(lines, current)
}

// measureWidth sums advances + kerning for s in face. Mirrors
// font.Drawer.MeasureString without forcing a Drawer instance.
func measureWidth(face font.Face, s string) fixed.Int26_6 {
	return measureTracked(face, s, 0)
}

// measureTracked is measureWidth plus tracking (extra pixels between
// glyphs, as CSS letter-spacing). Trailing tracking is not counted.
func measureTracked(face font.Face, s string, tracking int) fixed.Int26_6 {
	var w fixed.Int26_6
	var prev rune
	first := true
	for _, r := range s {
		if !first {
			w += face.Kern(prev, r) + fixed.I(tracking)
		}
		first = false
		adv, ok := face.GlyphAdvance(r)
		if !ok {
			continue
		}
		w += adv
		prev = r
	}
	return w
}

// drawTracked draws s with extra spacing between glyphs. tracking 0
// is equivalent to drawText.
func drawTracked(dst *image.RGBA, face font.Face, col color.Color, s string, x, y, tracking int) {
	if tracking == 0 {
		drawText(dst, face, col, s, x, y)
		return
	}
	d := &font.Drawer{Dst: dst, Src: &image.Uniform{col}, Face: face, Dot: fixed.P(x, y)}
	var prev rune
	first := true
	for _, r := range s {
		if !first {
			d.Dot.X += face.Kern(prev, r) + fixed.I(tracking)
		}
		first = false
		d.DrawString(string(r))
		prev = r
	}
}

// wrapLimited wraps text into at most maxLines lines no wider than
// maxWidth. Words wider than a line are broken between runes. When
// the text does not fit, the last line ends with an ellipsis and
// cut=true. maxLines <= 0 means unlimited.
func wrapLimited(face font.Face, text string, maxWidth fixed.Int26_6, maxLines, tracking int) (lines []string, cut bool) {
	words := strings.Fields(drawable(face, text))
	if len(words) == 0 {
		return nil, false
	}
	fits := func(s string) bool { return measureTracked(face, s, tracking) <= maxWidth }
	var all []string
	current := ""
	for _, w := range words {
		candidate := w
		if current != "" {
			candidate = current + " " + w
		}
		if fits(candidate) {
			current = candidate
			continue
		}
		if current != "" {
			all = append(all, current)
		}
		// Break an overlong word into line-sized chunks.
		for !fits(w) {
			head := fitPrefix(face, w, maxWidth, tracking)
			all = append(all, head)
			w = w[len(head):]
		}
		current = w
	}
	if current != "" {
		all = append(all, current)
	}
	if maxLines <= 0 || len(all) <= maxLines {
		return all, false
	}
	lines = all[:maxLines]
	last := strings.Join(all[maxLines-1:], " ")
	lines[maxLines-1] = ellipsize(face, last, maxWidth, tracking)
	return lines, true
}

// wrapBalanced is wrapLimited with balanced line lengths (as CSS
// text-wrap: balance): when the text fits in n >= 2 lines, it uses
// the narrowest width that still gives n lines, so the last line is
// not a lonely word.
func wrapBalanced(face font.Face, text string, maxWidth fixed.Int26_6, maxLines, tracking int) ([]string, bool) {
	lines, cut := wrapLimited(face, text, maxWidth, maxLines, tracking)
	n := len(lines)
	if cut || n < 2 {
		return lines, cut
	}
	lo, hi := maxWidth/fixed.Int26_6(n), maxWidth
	best := lines
	for hi-lo > fixed.I(2) {
		mid := (lo + hi) / 2
		l, c := wrapLimited(face, text, mid, n, tracking)
		if c || len(l) > n || brokeWord(l, text) {
			lo = mid
			continue
		}
		best, hi = l, mid
	}
	return best, false
}

// brokeWord reports whether lines split a word of text (wrapLimited
// breaks words only when one is wider than the line).
func brokeWord(lines []string, text string) bool {
	return len(strings.Fields(strings.Join(lines, " "))) != len(strings.Fields(text))
}

// drawable drops the runes face has no glyph for (emoji, variation
// selectors, scripts the font lacks) so no .notdef boxes are drawn.
// Whitespace is kept for word breaking.
func drawable(face font.Face, s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if _, ok := face.GlyphAdvance(r); !ok {
			return -1
		}
		return r
	}, s)
}

// fitPrefix returns the longest prefix of s (at least one rune) that
// fits maxWidth.
func fitPrefix(face font.Face, s string, maxWidth fixed.Int26_6, tracking int) string {
	end := 0
	for i := range s {
		if i > 0 && measureTracked(face, s[:i], tracking) > maxWidth {
			break
		}
		end = i
	}
	if end == 0 {
		_, size := utf8.DecodeRuneInString(s)
		return s[:size]
	}
	if measureTracked(face, s, tracking) <= maxWidth {
		return s
	}
	return s[:end]
}

// ellipsize cuts s so that s+"…" fits maxWidth, preferring a word
// boundary when one is reasonably close to the end.
func ellipsize(face font.Face, s string, maxWidth fixed.Int26_6, tracking int) string {
	s = strings.TrimSpace(s)
	full := s
	for s != "" {
		candidate := strings.TrimRight(s, " ,.;:–-") + ellipsis
		if measureTracked(face, candidate, tracking) <= maxWidth {
			// Cut mid-word? Back off to the last space when that keeps
			// at least half of the line.
			if len(s) < len(full) && full[len(s)] != ' ' {
				if i := strings.LastIndexByte(s, ' '); i > len(s)/2 {
					return strings.TrimRight(s[:i], " ,.;:–-") + ellipsis
				}
			}
			return candidate
		}
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return ellipsis
}

// truncateLine fits one line into maxWidth, ellipsizing if needed.
func truncateLine(face font.Face, s string, maxWidth fixed.Int26_6, tracking int) string {
	s = strings.Join(strings.Fields(drawable(face, s)), " ")
	if measureTracked(face, s, tracking) <= maxWidth {
		return s
	}
	return ellipsize(face, s, maxWidth, tracking)
}
