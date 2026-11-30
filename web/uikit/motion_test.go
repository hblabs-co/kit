package uikit

import (
	"html/template"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func readMotionCSS(t *testing.T) string {
	t.Helper()
	body, err := fs.ReadFile(FS, "css/icon-motion.css")
	if err != nil {
		t.Fatalf("read css/icon-motion.css: %v", err)
	}
	return string(body)
}

// TestIconMotionCSS_Contract pins the markup hooks, theming
// properties and the reduced-motion guard sites rely on.
func TestIconMotionCSS_Contract(t *testing.T) {
	css := readMotionCSS(t)
	for _, n := range []string{
		"[data-hb-icon-motion]", ".hb-motion-host", "[data-hb-motion-host]", ":focus-within",
		`[data-hb-icon-motion-idle="off"]`, ".hb-icon-motion",
		"--hb-icon-motion-cycle", "--hb-icon-motion-beat", "--hb-icon-motion-spin,",
		"--hb-icon-motion-spin-slow", "--hb-icon-motion-spin-hover", "--hb-icon-motion-eq",
		"--hb-icon-motion-delay", "--hb-icon-motion-glow",
		"transform-box: fill-box", "transform-box: view-box",
		"prefers-reduced-motion: reduce",
	} {
		if !strings.Contains(css, n) {
			t.Errorf("icon-motion.css missing %q", n)
		}
	}
	// Standalone: every public property has a fallback.
	for _, m := range regexp.MustCompile(`var\(--hb-[a-z-]+\)`).FindAllString(css, -1) {
		t.Errorf("icon-motion.css: property without fallback: %s", m)
	}
}

// TestIconMotionCSS_NamesExist parses every data-hb-icon-motion="…"
// selector and checks the name is an icon Icon can render, so a typo
// or a Lucide rename cannot leave a dead rule behind.
func TestIconMotionCSS_NamesExist(t *testing.T) {
	css := readMotionCSS(t)
	names := regexp.MustCompile(`\[data-hb-icon-motion="([^"]*)"\]`).FindAllStringSubmatch(css, -1)
	if len(names) < 15 {
		t.Fatalf("found only %d named rules; selector syntax changed?", len(names))
	}
	seen := map[string]bool{}
	for _, m := range names {
		name := m[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		if _, ok := iconBody(name); !ok {
			t.Errorf("icon-motion.css animates %q, which is neither in IconSet nor in Lucide", name)
		}
	}
	for _, want := range []string{"disc-3", "cassette-tape", "lightbulb", "mic", "mic-vocal", "sofa", "piano", "sun", "audio-lines", "sparkles", "camera", "users", "party-popper", "music"} {
		if !seen[want] {
			t.Errorf("icon-motion.css has no rule for %q", want)
		}
	}
}

// TestIconMotionCSS_KeyframesDefined checks every animation name used
// has a matching @keyframes block and no keyframes are left unused.
func TestIconMotionCSS_KeyframesDefined(t *testing.T) {
	css := readMotionCSS(t)
	defined := map[string]bool{}
	for _, m := range regexp.MustCompile(`@keyframes (hb-im-[a-z0-9-]+)`).FindAllStringSubmatch(css, -1) {
		defined[m[1]] = true
	}
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`animation: (hb-im-[a-z0-9-]+)`).FindAllStringSubmatch(css, -1) {
		used[m[1]] = true
		if !defined[m[1]] {
			t.Errorf("animation %q has no @keyframes", m[1])
		}
	}
	for k := range defined {
		if !used[k] {
			t.Errorf("@keyframes %q is never used", k)
		}
	}
}

func TestMotionIcon(t *testing.T) {
	out := string(MotionIcon("disc-3", 32))
	if !strings.HasPrefix(out, `<span class="hb-icon-motion" data-hb-icon-motion="disc-3" aria-hidden="true"><svg width="32"`) ||
		!strings.HasSuffix(out, `</svg></span>`) {
		t.Errorf("MotionIcon(disc-3, 32) = %s", out)
	}
	if out := MotionIcon("no-such-icon", 24); out != "" {
		t.Errorf("unknown icon should render nothing, got %s", out)
	}
	fn, ok := FuncMap()["motionIcon"].(func(string, int) template.HTML)
	if !ok {
		t.Fatal("FuncMap missing 'motionIcon' helper (or wrong signature)")
	}
	if fn("sun", 20) == "" {
		t.Error("motionIcon(sun, 20) rendered nothing")
	}
}
