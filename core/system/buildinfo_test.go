package system

import (
	"bytes"
	"testing"

	"github.com/hblabs-co/kit/core/constants"
)

func TestVersionSources(t *testing.T) {
	old := buildVersion
	t.Cleanup(func() { buildVersion = old })

	buildVersion = ""
	t.Setenv(constants.EnvBuildVersion, "")
	if got := Version(); got != "" {
		t.Fatalf("unstamped Version() = %q, want empty", got)
	}
	if got := VersionOr(DevVersion); got != DevVersion {
		t.Fatalf("unstamped VersionOr = %q, want %q", got, DevVersion)
	}

	t.Setenv(constants.EnvBuildVersion, " v1.2.3 ")
	if got := Version(); got != "v1.2.3" {
		t.Fatalf("env Version() = %q, want v1.2.3", got)
	}

	buildVersion = "v2.0.0"
	if got := VersionOr(DevVersion); got != "v2.0.0" {
		t.Fatalf("ldflags must win over env, got %q", got)
	}
}

func TestHandleVersionArg(t *testing.T) {
	old := buildVersion
	t.Cleanup(func() { buildVersion = old })
	buildVersion = "v1.0.0"

	for _, arg := range []string{"version", "-v", "--version"} {
		var out bytes.Buffer
		if !handleVersionArg(&out, "svc", []string{"svc", arg}) {
			t.Fatalf("%q not handled", arg)
		}
		if got := out.String(); got != "svc v1.0.0\n" {
			t.Fatalf("%q printed %q", arg, got)
		}
	}
	for _, args := range [][]string{nil, {"svc"}, {"svc", "migrate"}, {"svc", "migrate", "version"}} {
		var out bytes.Buffer
		if handleVersionArg(&out, "svc", args) || out.Len() != 0 {
			t.Fatalf("%v must not be handled (printed %q)", args, out.String())
		}
	}

	buildVersion = ""
	t.Setenv(constants.EnvBuildVersion, "")
	var out bytes.Buffer
	handleVersionArg(&out, "svc", []string{"svc", "version"})
	if got := out.String(); got != "svc dev\n" {
		t.Fatalf("unstamped binary printed %q", got)
	}
}

func TestVersionLess(t *testing.T) {
	for _, c := range []struct {
		v, min string
		want   bool
	}{
		{"1.4.0", "1.10", true},
		{"v1.10.0", "1.4", false},
		{"1.2", "1.2.0", false},
		{"1.2.0", "1.2.1", true},
		{"2.0.0-rc1", "2.0.0", false},
		{"0.9.9+build5", "1", true},
		{"", "1.0.0", false},
		{DevVersion, "1.0.0", false},
		{"1.0.0", "", false},
		{"1.x", "2", false},
	} {
		if got := VersionLess(c.v, c.min); got != c.want {
			t.Errorf("VersionLess(%q, %q) = %v, want %v", c.v, c.min, got, c.want)
		}
	}
}
