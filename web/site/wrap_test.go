package site

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"

	"github.com/hblabs-co/kit/core/constants"
	"github.com/hblabs-co/kit/web/compress"
)

func greetFuncs() map[string]any {
	return map[string]any{"greet": func() string { return "mundo" }}
}

// appRoutes is the Wrap a service would pass: its own routes in front,
// the framework behind "/".
func appRoutes(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/own", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(constants.HeaderContentType, "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, strings.Repeat("own route ", 100))
	})
	mux.HandleFunc("/boom", func(http.ResponseWriter, *http.Request) { panic("boom") })
	mux.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) {
		// Re-dispatch to a key no template serves: the framework's
		// styled 404 answers.
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/en/__missing__"
		next.ServeHTTP(w, r2)
	})
	mux.Handle("/", next)
	return mux
}

func TestNew_Wrap(t *testing.T) {
	t.Setenv(constants.EnvHBEnv, "production")
	h, _, _, err := New(Options{
		SiteFS:         siteFixture(),
		FuncMap:        greetFuncs(),
		StyledNotFound: true,
		Wrap:           appRoutes,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("own route runs inside the chain", func(t *testing.T) {
		rec := get(t, h, "/own")
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "own route") {
			t.Fatalf("GET /own = %d %q", rec.Code, rec.Body.String())
		}
		if rec.Header().Get(constants.HeaderRequestID) == "" {
			t.Error("own route has no request id")
		}
		// Security headers exactly once (the old outside-wrapping
		// pattern applied them twice).
		if v := rec.Header().Values(constants.HeaderContentSecurityPolicy); len(v) != 1 {
			t.Errorf("CSP values = %d, want 1", len(v))
		}
	})

	t.Run("framework pages still render behind it", func(t *testing.T) {
		rec := get(t, h, "/es/")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<p id="home">hola mundo</p>`) {
			t.Errorf("GET /es/ = %d %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("re-dispatch reaches the styled 404", func(t *testing.T) {
		rec := get(t, h, "/gone")
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `<p id="nf">not here</p>`) {
			t.Errorf("GET /gone = %d %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("panic in an own route is recovered", func(t *testing.T) {
		rec := get(t, h, "/boom")
		if rec.Code != http.StatusInternalServerError || rec.Header().Get(constants.HeaderContentSecurityPolicy) == "" {
			t.Errorf("GET /boom = %d %v", rec.Code, rec.Header())
		}
	})

	t.Run("no compression unless asked", func(t *testing.T) {
		rec := get(t, h, "/es/", "Accept-Encoding", "br, gzip")
		if rec.Header().Get(constants.HeaderContentEncoding) != "" {
			t.Errorf("Compress is nil but response is %q", rec.Header().Get(constants.HeaderContentEncoding))
		}
	})
}

func TestNew_WrapNil(t *testing.T) {
	t.Setenv(constants.EnvHBEnv, "production")
	_, _, _, err := New(Options{
		SiteFS:  siteFixture(),
		FuncMap: greetFuncs(),
		Wrap:    func(http.Handler) http.Handler { return nil },
	})
	if err == nil {
		t.Fatal("Wrap returning nil: want an error")
	}
}

func TestNew_Compress(t *testing.T) {
	t.Setenv(constants.EnvHBEnv, "production")
	h, _, _, err := New(Options{
		SiteFS:   siteFixture(),
		FuncMap:  greetFuncs(),
		Wrap:     appRoutes,
		Compress: &compress.Options{},
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := get(t, h, "/es/", "Accept-Encoding", "br")
	if rec.Header().Get(constants.HeaderContentEncoding) != "br" {
		t.Fatalf("page not compressed: %v", rec.Header())
	}
	b, _ := io.ReadAll(brotli.NewReader(rec.Body))
	if !strings.Contains(string(b), `<p id="home">hola mundo</p>`) {
		t.Errorf("decoded page = %q", b)
	}

	// The service's own routes are covered too.
	rec = get(t, h, "/own", "Accept-Encoding", "gzip")
	if rec.Header().Get(constants.HeaderContentEncoding) != "gzip" || rec.Header().Get(constants.HeaderRequestID) == "" {
		t.Fatalf("own route: %v", rec.Header())
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(zr); !strings.HasPrefix(string(b), "own route") {
		t.Errorf("decoded own route = %q", b)
	}

	// Static files as well.
	if rec := get(t, h, "/static/x.css", "Accept-Encoding", "gzip"); rec.Code != http.StatusOK || rec.Header().Get(constants.HeaderContentEncoding) != "gzip" {
		t.Errorf("static css: %d %v", rec.Code, rec.Header())
	}
}

// TestNew_FrameAncestors checks the framing opt-in reaches the
// security headers, and that the default still forbids framing.
func TestNew_FrameAncestors(t *testing.T) {
	t.Setenv(constants.EnvHBEnv, "production")
	for _, c := range []struct {
		name     string
		ancestor []string
		xfo, fa  string
	}{
		{"default denies", nil, "DENY", "frame-ancestors 'none'"},
		{"self", []string{"'self'"}, "SAMEORIGIN", "frame-ancestors 'self'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _, _, err := New(Options{SiteFS: siteFixture(), FuncMap: greetFuncs(), FrameAncestors: c.ancestor})
			if err != nil {
				t.Fatal(err)
			}
			rec := get(t, h, "/es/")
			if got := rec.Header().Get(constants.HeaderXFrameOptions); got != c.xfo {
				t.Errorf("X-Frame-Options = %q, want %q", got, c.xfo)
			}
			if csp := rec.Header().Get(constants.HeaderContentSecurityPolicy); !strings.Contains(csp, c.fa) {
				t.Errorf("CSP = %q, want %q", csp, c.fa)
			}
		})
	}
}
