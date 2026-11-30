// Package compress is an HTTP middleware that compresses text-like
// responses with brotli (preferred) or gzip, negotiated from the
// request's Accept-Encoding.
//
// Only content types that benefit are touched (see Compressible):
// HTML, CSS, JS, JSON, XML, SVG, web manifests, Markdown, plain text.
// Images, fonts and archives are already compressed and pass through,
// as do partial (206), empty (204/304), HEAD and streaming
// (text/event-stream) responses. A response that already carries a
// Content-Encoding (a pre-compressed file, a handler that compresses
// itself) is left alone, so stacking behind a CDN or ingress that
// compresses too is safe.
//
// Every compressible response gets "Vary: Accept-Encoding", including
// the uncompressed ones, so shared caches keep the variants apart.
//
//	h := compress.Middleware(compress.Options{})(mux)
//
// web/site wires it for the whole request chain through
// site.Options.Compress.
package compress

import (
	"bufio"
	"compress/gzip"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"

	"github.com/hblabs-co/kit/core/constants"
)

// Defaults for the zero Options.
const (
	// DefaultBrotliLevel trades a little ratio for speed: level 5 is
	// close to gzip -9 in size at a fraction of brotli 11's CPU, which
	// matters because responses are compressed on every request.
	DefaultBrotliLevel = 5

	// DefaultGzipLevel is compress/gzip's default (6).
	DefaultGzipLevel = gzip.DefaultCompression
)

// Encoding names as they appear in Accept-Encoding / Content-Encoding.
const (
	EncodingBrotli = "br"
	EncodingGzip   = "gzip"
)

// Options configures Middleware. The zero value is ready to use.
type Options struct {
	// BrotliLevel is the brotli quality, 1..11. Zero or out of range
	// means DefaultBrotliLevel.
	BrotliLevel int

	// GzipLevel is the gzip level, 1..9 (gzip.BestSpeed ..
	// gzip.BestCompression). Zero or out of range means
	// DefaultGzipLevel.
	GzipLevel int

	// Skip, when set and returning true, serves the request without
	// touching the response at all (no compression, no Vary).
	Skip func(*http.Request) bool
}

func (o Options) brotliLevel() int {
	if o.BrotliLevel < 1 || o.BrotliLevel > brotli.BestCompression {
		return DefaultBrotliLevel
	}
	return o.BrotliLevel
}

func (o Options) gzipLevel() int {
	if o.GzipLevel < gzip.BestSpeed || o.GzipLevel > gzip.BestCompression {
		return DefaultGzipLevel
	}
	return o.GzipLevel
}

// Middleware returns the compression middleware. Encoders are pooled
// per returned middleware, so build it once and reuse it.
func Middleware(opts Options) func(http.Handler) http.Handler {
	bl, gl := opts.brotliLevel(), opts.gzipLevel()
	p := &pools{
		br: sync.Pool{New: func() any { return brotli.NewWriterLevel(io.Discard, bl) }},
		gz: sync.Pool{New: func() any {
			w, _ := gzip.NewWriterLevel(io.Discard, gl) // level validated above
			return w
		}},
	}
	skip := opts.Skip
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if skip != nil && skip(r) {
				next.ServeHTTP(w, r)
				return
			}
			cw := &responseWriter{
				ResponseWriter: w,
				pools:          p,
				enc:            negotiate(r.Header.Get(constants.HeaderAcceptEncoding)),
				head:           r.Method == http.MethodHead,
			}
			defer cw.close()
			next.ServeHTTP(cw, r)
		})
	}
}

// negotiate picks EncodingBrotli, EncodingGzip or "" from an
// Accept-Encoding header, honouring q=0 exclusions. "*" is not
// expanded: a client that wants compression names it.
func negotiate(header string) string {
	accepts := map[string]bool{}
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		name = strings.ToLower(strings.TrimSpace(name))
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				q = f
			}
		}
		accepts[name] = q > 0
	}
	switch {
	case accepts[EncodingBrotli]:
		return EncodingBrotli
	case accepts[EncodingGzip]:
		return EncodingGzip
	}
	return ""
}

// Compressible reports whether a response with this Content-Type
// benefits from compression: every text/* type except
// text/event-stream, plus JavaScript, JSON, JSON-LD, XML, RSS, Atom,
// SVG and web app manifests. Parameters (charset) are ignored; an
// unparsable or empty value is not compressible.
func Compressible(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	switch {
	case mt == "text/event-stream":
		return false
	case strings.HasPrefix(mt, "text/"):
		return true
	}
	switch mt {
	case "application/javascript", "application/json", "application/xml", "application/ld+json",
		"application/manifest+json", "image/svg+xml", "application/rss+xml", "application/atom+xml":
		return true
	}
	return false
}

type pools struct {
	br, gz sync.Pool
}

// encoder is the brotli or gzip writer in use for one response.
type encoder interface {
	io.WriteCloser
	Flush() error
	Reset(io.Writer)
}

// responseWriter decides on the first WriteHeader (or Write) whether
// the response gets compressed, then routes the body through the
// encoder.
type responseWriter struct {
	http.ResponseWriter
	pools   *pools
	enc     string // negotiated encoding, "" = identity
	head    bool
	decided bool
	w       encoder    // nil = identity
	pool    *sync.Pool // where w goes back
}

func (c *responseWriter) WriteHeader(status int) {
	if c.decided {
		return
	}
	if status < 200 {
		// 1xx (103 Early Hints) are informational: forward them and
		// decide on the final status.
		c.ResponseWriter.WriteHeader(status)
		return
	}
	c.decided = true
	h := c.Header()
	compressible := Compressible(h.Get(constants.HeaderContentType))
	if compressible {
		addVary(h)
	}
	if c.enc != "" && compressible && !c.head &&
		h.Get(constants.HeaderContentEncoding) == "" &&
		status != http.StatusPartialContent && status != http.StatusNoContent && status != http.StatusNotModified {
		h.Set(constants.HeaderContentEncoding, c.enc)
		// Length and byte ranges would describe the uncompressed body.
		h.Del(constants.HeaderContentLength)
		h.Del(constants.HeaderAcceptRanges)
		c.pool = &c.pools.gz
		if c.enc == EncodingBrotli {
			c.pool = &c.pools.br
		}
		c.w = c.pool.Get().(encoder)
		c.w.Reset(c.ResponseWriter)
	}
	c.ResponseWriter.WriteHeader(status)
}

// addVary appends Accept-Encoding to Vary unless it is listed already
// (or Vary is "*").
func addVary(h http.Header) {
	for _, v := range h.Values(constants.HeaderVary) {
		for _, f := range strings.Split(v, ",") {
			f = strings.TrimSpace(f)
			if f == "*" || strings.EqualFold(f, constants.HeaderAcceptEncoding) {
				return
			}
		}
	}
	h.Add(constants.HeaderVary, constants.HeaderAcceptEncoding)
}

func (c *responseWriter) Write(b []byte) (int, error) {
	if !c.decided {
		if c.Header().Get(constants.HeaderContentType) == "" {
			// What net/http would sniff anyway; needed here because
			// the decision depends on it.
			c.Header().Set(constants.HeaderContentType, http.DetectContentType(b))
		}
		c.WriteHeader(http.StatusOK)
	}
	if c.w != nil {
		return c.w.Write(b)
	}
	return c.ResponseWriter.Write(b)
}

// Flush pushes buffered compressed bytes to the client, so streaming
// responses keep working. Flushing before any write commits a 200.
func (c *responseWriter) Flush() {
	if !c.decided {
		c.WriteHeader(http.StatusOK)
	}
	if c.w != nil {
		_ = c.w.Flush()
	}
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack is forwarded for protocol upgrades (websockets).
func (c *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := c.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (c *responseWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// close finishes the compressed stream and returns the encoder to its
// pool, detached from this response.
func (c *responseWriter) close() {
	if c.w == nil {
		return
	}
	_ = c.w.Close()
	c.w.Reset(io.Discard)
	c.pool.Put(c.w)
	c.w = nil
}
