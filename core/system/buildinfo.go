package system

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hblabs-co/kit/core/constants"
)

// buildVersion and buildTime are package-level ldflags injection
// targets. Services that want their binary stamped at build time
// hand the linker:
//
//	go build -ldflags="\
//	  -X github.com/hblabs-co/kit/core/system.buildVersion=v1.0.487 \
//	  -X github.com/hblabs-co/kit/core/system.buildTime=2026-05-25T18:23:00Z" .
//
// Boot promotes whichever of these is non-empty into the
// HB_BUILD_VERSION / HB_BUILD_TIME env vars before resolving the
// build info, so the rest of the framework (banner log line,
// ReadBuildInfo helper, template helpers reading via env) sees a
// single source. Empty defaults are intentional — when ldflags
// didn't inject AND env vars aren't set, the boot banner stays
// quiet and the footer helper returns "" instead of a stale
// "dev" stamp.
//
// Services that prefer Boot options or env vars don't need to
// touch these — system.Build(version, time) and the HB_BUILD_*
// env vars work the same way they always did.
var (
	buildVersion = ""
	buildTime    = ""
)

// BuildInfoData carries the three forms of the build stamp a
// typical service needs at render time:
//
//   - Version    — raw HB_BUILD_VERSION ("v1.0.487").
//   - Time       — raw HB_BUILD_TIME in RFC 3339
//     ("2026-05-25T16:57:32Z"). Suitable for the
//     `datetime` attribute of an HTML <time> tag
//     so client-side JS can localise the stamp
//     with `new Date(datetime).toLocaleString()`.
//   - TimePretty — "YYYY-MM-DD HH:MM UTC" — server-rendered
//     fallback shown to no-JS visitors and to
//     crawlers. A parse failure falls back to the
//     raw env string so a hand-edited HB_BUILD_TIME
//     still surfaces instead of vanishing silently.
//
// Use Version + Time directly in HTML templates that wrap the
// time in <time datetime="...">; use BuildInfo() for the combined
// "version · pretty-UTC" string in boot logs and non-HTML contexts.
type BuildInfoData struct {
	Version    string
	Time       string
	TimePretty string
}

// ReadBuildInfo snapshots the build stamp from the HB_BUILD_*
// env vars (which system.Boot promotes from the BuildVersion /
// BuildTime options or any pre-existing env). Cheap enough to
// call per request, but typically captured once at startup and
// reused via closure so the env reads + RFC-3339 parse don't
// re-run on every render.
func ReadBuildInfo() BuildInfoData {
	v := strings.TrimSpace(os.Getenv(constants.EnvBuildVersion))
	t := strings.TrimSpace(os.Getenv(constants.EnvBuildTime))
	pretty := t
	if t != "" {
		if ts, err := time.Parse(time.RFC3339, t); err == nil {
			pretty = ts.UTC().Format("2006-01-02 15:04 UTC")
		}
	}
	return BuildInfoData{Version: v, Time: t, TimePretty: pretty}
}

// BuildInfo returns the combined "<version> · <pretty time>"
// string for boot logs and any non-HTML context that wants both
// pieces at once. HTML templates should call ReadBuildInfo()
// instead so the time can be wrapped in <time> and localised by
// JS. Returns "" when both halves are empty so callers can
// branch without painting a lonely separator.
func BuildInfo() string {
	bi := ReadBuildInfo()
	switch {
	case bi.Version != "" && bi.TimePretty != "":
		return bi.Version + " · " + bi.TimePretty
	case bi.Version != "":
		return bi.Version
	default:
		return bi.TimePretty
	}
}

// DevVersion is what VersionOr callers and HandleVersionArg show
// for a binary nobody stamped (plain `go build`, `go run`).
const DevVersion = "dev"

// Version returns the build version and works before Boot: the
// ldflags target (buildVersion) first, then HB_BUILD_VERSION.
// After Boot it equals ReadBuildInfo().Version unless the service
// overrode the stamp with the BuildVersion option. Returns "" for
// an unstamped binary. An HB_BUILD_VERSION that only lives in a
// .env file is not visible before Boot has loaded that file.
func Version() string {
	if v := strings.TrimSpace(buildVersion); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(constants.EnvBuildVersion))
}

// VersionOr is Version with a fallback for unstamped binaries,
// for callers that report the version to another system and do
// not want an empty field: system.VersionOr(system.DevVersion).
func VersionOr(fallback string) string {
	if v := Version(); v != "" {
		return v
	}
	return fallback
}

// HandleVersionArg implements the `version` subcommand: when the
// first command-line argument is "version", "-v" or "--version"
// it prints "<service> <version>" to stdout and returns true, so
// main can return before Boot:
//
//	if system.HandleVersionArg(serviceName) {
//		return
//	}
//
// An unstamped binary prints DevVersion.
func HandleVersionArg(service string) bool {
	return handleVersionArg(os.Stdout, service, os.Args)
}

func handleVersionArg(w io.Writer, service string, args []string) bool {
	if len(args) < 2 {
		return false
	}
	switch args[1] {
	case "version", "-v", "--version":
		fmt.Fprintln(w, service, VersionOr(DevVersion))
		return true
	}
	return false
}

// VersionLess compares dotted versions ("v1.4.0" < "1.10"). A version it
// cannot read is never "less": so an unstamped build
// (DevVersion) is not flagged as outdated.
func VersionLess(v, min string) bool {
	parse := func(s string) ([]int, bool) {
		s = strings.TrimPrefix(strings.TrimSpace(s), "v")
		if i := strings.IndexAny(s, "-+"); i >= 0 {
			s = s[:i]
		}
		if s == "" {
			return nil, false
		}
		var out []int
		for _, p := range strings.Split(s, ".") {
			n, err := strconv.Atoi(p)
			if err != nil {
				return nil, false
			}
			out = append(out, n)
		}
		return out, true
	}
	a, ok1 := parse(v)
	b, ok2 := parse(min)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}
