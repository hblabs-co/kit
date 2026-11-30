package compress

import (
	"bufio"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
)

var page = "<!doctype html><title>x</title>" + strings.Repeat("<p>hello compression</p>", 200)

// site answers HTML pages, a WebP image, and a few special cases.
func site() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", "99999") // must be dropped when compressing
		_, _ = io.WriteString(w, page)
	})
	mux.HandleFunc("/sniff", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, page) // no Content-Type: sniffed as text/html
	})
	mux.HandleFunc("/img.webp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write([]byte("RIFF....WEBPVP8 binary"))
	})
	mux.HandleFunc("/file.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		http.ServeContent(w, r, "file.css", time.Unix(0, 0), strings.NewReader(page))
	})
	mux.HandleFunc("/encoded", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write([]byte("pre-compressed bytes"))
	})
	mux.HandleFunc("/vary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Vary", "Accept-Language, accept-encoding")
		_, _ = io.WriteString(w, page)
	})
	mux.HandleFunc("/status/{code}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.PathValue("code") {
		case "204":
			w.WriteHeader(http.StatusNoContent)
		case "304":
			w.WriteHeader(http.StatusNotModified)
		case "404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, page)
		}
	})
	mux.HandleFunc("/early", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", "</a.css>; rel=preload")
		w.WriteHeader(http.StatusEarlyHints)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, page)
	})
	return mux
}

func do(h http.Handler, method, path string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, enc string, body io.Reader) string {
	t.Helper()
	var r io.Reader
	switch enc {
	case "br":
		r = brotli.NewReader(body)
	case "gzip":
		zr, err := gzip.NewReader(body)
		if err != nil {
			t.Fatalf("gzip: %v", err)
		}
		r = zr
	default:
		r = body
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("decode %s: %v", enc, err)
	}
	return string(b)
}

func varies(rec *httptest.ResponseRecorder) bool {
	return strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "Accept-Encoding")
}

func TestCompression(t *testing.T) {
	h := Middleware(Options{})(site())

	rec := do(h, "GET", "/page", "Accept-Encoding", "gzip, br")
	if got := rec.Header().Get("Content-Encoding"); got != "br" {
		t.Fatalf("want br, got %q", got)
	}
	if rec.Header().Get("Content-Length") != "" || !varies(rec) {
		t.Errorf("headers = %v", rec.Header())
	}
	if rec.Body.Len() >= len(page) {
		t.Errorf("brotli body not smaller: %d >= %d", rec.Body.Len(), len(page))
	}
	if b := decode(t, "br", rec.Body); b != page {
		t.Errorf("brotli body = %.40q…", b)
	}

	rec = do(h, "GET", "/page", "Accept-Encoding", "gzip, br;q=0")
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("want gzip, got %q", got)
	}
	if b := decode(t, "gzip", rec.Body); b != page {
		t.Errorf("gzip body = %.40q…", b)
	}

	if rec := do(h, "GET", "/img.webp", "Accept-Encoding", "gzip, br"); rec.Header().Get("Content-Encoding") != "" || varies(rec) {
		t.Errorf("images must pass through untouched: %v", rec.Header())
	}

	rec = do(h, "GET", "/page")
	if rec.Header().Get("Content-Encoding") != "" || !varies(rec) || rec.Body.String() != page {
		t.Errorf("no Accept-Encoding: want identity + Vary, got %v", rec.Header())
	}
}

func TestSniffedContentType(t *testing.T) {
	rec := do(Middleware(Options{})(site()), "GET", "/sniff", "Accept-Encoding", "gzip")
	if rec.Header().Get("Content-Encoding") != "gzip" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("headers = %v", rec.Header())
	}
	if b := decode(t, "gzip", rec.Body); b != page {
		t.Errorf("body = %.40q…", b)
	}
}

func TestRangeRequests(t *testing.T) {
	h := Middleware(Options{})(site())

	// A ranged request is answered 206 by ServeContent and must stay
	// uncompressed: the range refers to the identity bytes.
	rec := do(h, "GET", "/file.css", "Accept-Encoding", "br", "Range", "bytes=0-9")
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != page[:10] || rec.Header().Get("Content-Range") == "" {
		t.Errorf("206: %v %q", rec.Header(), rec.Body.String())
	}

	// The full response is compressed and stops advertising ranges.
	rec = do(h, "GET", "/file.css", "Accept-Encoding", "br")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("200: %d %v", rec.Code, rec.Header())
	}
	if rec.Header().Get("Accept-Ranges") != "" || rec.Header().Get("Content-Length") != "" {
		t.Errorf("compressed response kept Accept-Ranges / Content-Length: %v", rec.Header())
	}
	if b := decode(t, "br", rec.Body); b != page {
		t.Errorf("body = %.40q…", b)
	}

	// Without compression ranges stay advertised.
	if rec := do(h, "GET", "/file.css"); rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("identity response lost Accept-Ranges: %v", rec.Header())
	}
}

func TestHead(t *testing.T) {
	rec := do(Middleware(Options{})(site()), "HEAD", "/file.css", "Accept-Encoding", "br")
	if rec.Header().Get("Content-Encoding") != "" || !varies(rec) {
		t.Errorf("HEAD: %v", rec.Header())
	}
	if rec.Header().Get("Content-Length") == "" {
		t.Errorf("HEAD must keep the identity Content-Length: %v", rec.Header())
	}
	if rec.Body.Len() != 0 {
		t.Errorf("HEAD body = %q", rec.Body.String())
	}
}

func TestAlreadyEncoded(t *testing.T) {
	rec := do(Middleware(Options{})(site()), "GET", "/encoded", "Accept-Encoding", "br")
	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Body.String() != "pre-compressed bytes" {
		t.Errorf("already-encoded response was touched: %v %q", rec.Header(), rec.Body.String())
	}
}

func TestStatuses(t *testing.T) {
	h := Middleware(Options{})(site())
	for _, code := range []string{"204", "304"} {
		rec := do(h, "GET", "/status/"+code, "Accept-Encoding", "br")
		if rec.Header().Get("Content-Encoding") != "" || rec.Body.Len() != 0 {
			t.Errorf("%s: %v %q", code, rec.Header(), rec.Body.String())
		}
	}
	rec := do(h, "GET", "/status/404", "Accept-Encoding", "br")
	if rec.Code != 404 || rec.Header().Get("Content-Encoding") != "br" || decode(t, "br", rec.Body) != page {
		t.Errorf("404 page should be compressed: %d %v", rec.Code, rec.Header())
	}
}

func TestEarlyHints(t *testing.T) {
	// A real server: the recorder does not model 1xx responses.
	srv := httptest.NewServer(Middleware(Options{})(site()))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/early", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("after 103: %d %v", resp.StatusCode, resp.Header)
	}
	if b := decode(t, "gzip", resp.Body); b != page {
		t.Errorf("body = %.40q…", b)
	}
}

func TestVaryNotDuplicated(t *testing.T) {
	rec := do(Middleware(Options{})(site()), "GET", "/vary", "Accept-Encoding", "gzip")
	if v := rec.Header().Values("Vary"); len(v) != 1 {
		t.Errorf("Vary = %q", v)
	}
}

func TestSkip(t *testing.T) {
	h := Middleware(Options{Skip: func(r *http.Request) bool { return r.URL.Path == "/page" }})(site())
	rec := do(h, "GET", "/page", "Accept-Encoding", "br")
	if rec.Header().Get("Content-Encoding") != "" || varies(rec) || rec.Body.String() != page {
		t.Errorf("skipped request was touched: %v", rec.Header())
	}
	if rec := do(h, "GET", "/sniff", "Accept-Encoding", "br"); rec.Header().Get("Content-Encoding") != "br" {
		t.Errorf("non-skipped request not compressed: %v", rec.Header())
	}
}

func TestLevels(t *testing.T) {
	for _, o := range []Options{
		{BrotliLevel: 11, GzipLevel: 9},
		{BrotliLevel: 1, GzipLevel: 1},
		{BrotliLevel: 99, GzipLevel: -5}, // out of range → defaults
	} {
		h := Middleware(o)(site())
		for _, enc := range []string{"br", "gzip"} {
			rec := do(h, "GET", "/page", "Accept-Encoding", enc)
			if rec.Header().Get("Content-Encoding") != enc || decode(t, enc, rec.Body) != page {
				t.Errorf("%+v %s: %v", o, enc, rec.Header())
			}
		}
	}
	if (Options{}).brotliLevel() != DefaultBrotliLevel || (Options{}).gzipLevel() != DefaultGzipLevel {
		t.Error("zero Options must use the defaults")
	}
}

func TestNegotiate(t *testing.T) {
	for in, want := range map[string]string{
		"":                  "",
		"gzip, br":          "br",
		"br;q=0, gzip":      "gzip",
		"gzip;q=0, br;q=0":  "",
		"*":                 "",
		"GZIP":              "gzip",
		"deflate":           "",
		" br ; q=0.5 ":      "br",
		"gzip;q=1.0, br;q=": "br", // unparsable q counts as 1
	} {
		if got := negotiate(in); got != want {
			t.Errorf("negotiate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCompressible(t *testing.T) {
	for ct, want := range map[string]bool{
		"text/html; charset=utf-8":  true,
		"text/css":                  true,
		"text/markdown":             true,
		"application/javascript":    true,
		"application/json":          true,
		"application/ld+json":       true,
		"application/manifest+json": true,
		"image/svg+xml":             true,
		"application/xml":           true,
		"text/event-stream":         false,
		"image/webp":                false,
		"font/woff2":                false,
		"application/octet-stream":  false,
		"":                          false,
		";;;":                       false,
	} {
		if got := Compressible(ct); got != want {
			t.Errorf("Compressible(%q) = %v, want %v", ct, got, want)
		}
	}
}

// TestFlush streams two chunks over a real connection: the first must
// reach the client, decodable, before the handler writes the second.
func TestFlush(t *testing.T) {
	for _, enc := range []string{"br", "gzip"} {
		t.Run(enc, func(t *testing.T) {
			release := make(chan struct{})
			h := Middleware(Options{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				// Flush before the first write commits the compressed
				// headers instead of bypassing the decision.
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, "first\n")
				w.(http.Flusher).Flush()
				<-release
				_, _ = io.WriteString(w, "second\n")
			}))
			srv := httptest.NewServer(h)
			defer srv.Close()
			req, _ := http.NewRequest("GET", srv.URL, nil)
			req.Header.Set("Accept-Encoding", enc) // disables the transport's own gzip handling
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.Header.Get("Content-Encoding") != enc {
				t.Fatalf("Content-Encoding = %q", resp.Header.Get("Content-Encoding"))
			}
			var r io.Reader = resp.Body
			if enc == "br" {
				r = brotli.NewReader(resp.Body)
			} else {
				zr, err := gzip.NewReader(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				r = zr
			}
			br := bufio.NewReader(r)
			line, err := br.ReadString('\n')
			if err != nil || line != "first\n" {
				t.Fatalf("first chunk = %q, %v", line, err)
			}
			close(release)
			rest, _ := io.ReadAll(br)
			if string(rest) != "second\n" {
				t.Errorf("rest = %q", rest)
			}
		})
	}
}

func TestUnwrapAndHijack(t *testing.T) {
	var unwrapped http.ResponseWriter
	var hijackErr error
	rec := httptest.NewRecorder()
	Middleware(Options{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unwrapped = w.(interface{ Unwrap() http.ResponseWriter }).Unwrap()
		_, _, hijackErr = w.(http.Hijacker).Hijack()
	})).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if unwrapped != rec {
		t.Error("Unwrap must return the underlying writer")
	}
	if hijackErr != http.ErrNotSupported {
		t.Errorf("Hijack on a recorder = %v, want ErrNotSupported", hijackErr)
	}
}

// TestConcurrent exercises the encoder pools under the race detector.
func TestConcurrent(t *testing.T) {
	h := Middleware(Options{})(site())
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			enc := []string{"br", "gzip"}[i%2]
			rec := do(h, "GET", "/page", "Accept-Encoding", enc)
			if b := decode(t, enc, rec.Body); b != page {
				t.Errorf("request %d: body mismatch", i)
			}
		}(i)
	}
	wg.Wait()
}
