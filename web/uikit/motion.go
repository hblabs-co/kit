package uikit

import (
	"html/template"
)

// MotionIcon renders Icon(name, size) inside the wrapper that
// assets/css/icon-motion.css animates:
//
//	<span class="hb-icon-motion" data-hb-icon-motion="disc-3" aria-hidden="true"><svg …></span>
//
// Include css/icon-motion.css in the page; mark a card (or any
// ancestor) with class hb-motion-host or data-hb-motion-host to make
// hovering it play the stronger version. The wrapper is aria-hidden,
// like the SVG, so the icon stays decorative. Returns empty HTML for
// an unknown name, like Icon.
//
// Templates that already have their own icon box (or render icons
// through web/site's IconCatalog) can skip the helper and add the
// data-hb-icon-motion attribute to that box instead.
func MotionIcon(name string, size int) template.HTML {
	svg := Icon(name, size)
	if svg == "" {
		return ""
	}
	return template.HTML(`<span class="hb-icon-motion" data-hb-icon-motion="` +
		template.HTMLEscapeString(name) + `" aria-hidden="true">` + string(svg) + `</span>`)
}
