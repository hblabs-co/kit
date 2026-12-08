package jsonapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/hblabs-co/kit/core/constants"
	"github.com/hblabs-co/kit/core/system"
)

var (
	readAll   = io.ReadAll
	unmarshal = json.Unmarshal
)

// CodeMethodNotAllowed is the error code of a 405.
const CodeMethodNotAllowed = "method_not_allowed"

// Routes serves mux, but answers unknown paths and wrong methods with the
// error envelope (404 not_found, 405 method_not_allowed with the Allow
// header) instead of net/http's plain text.
func Routes(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		probe := &statusProbe{header: http.Header{}}
		h.ServeHTTP(probe, r)
		if probe.status == http.StatusMethodNotAllowed {
			if allow := probe.header.Get(constants.HeaderAllow); allow != "" {
				w.Header().Set(constants.HeaderAllow, allow)
			}
			Error(w, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "method not allowed")
			return
		}
		NotFound(w, "no such route")
	})
}

// statusProbe swallows the mux's own plain-text answer to learn its status.
type statusProbe struct {
	header http.Header
	status int
}

func (p *statusProbe) Header() http.Header { return p.header }
func (p *statusProbe) WriteHeader(code int) {
	if p.status == 0 {
		p.status = code
	}
}
func (p *statusProbe) Write(b []byte) (int, error) {
	if p.status == 0 {
		p.status = http.StatusOK
	}
	return len(b), nil
}

// Pinger is a backend whose reachability decides readiness; docstore.Store
// and bus.Bus are Pingers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Check is one named backend of Ready.
type Check struct {
	Name string // used in the answer: "<name> is not reachable"
	Ping Pinger // nil is skipped
}

// ReadyOptions tune Ready; the zero value works.
type ReadyOptions struct {
	// Draining reports that the process is shutting down; default
	// system.Draining.
	Draining func() bool
	// Timeout bounds all pings together; default 2 s.
	Timeout time.Duration
}

// Health is the liveness handler: 200 {"status":"ok"} while the process
// can answer at all.
func Health() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
}

// Ready is the readiness handler: 503 "draining" during shutdown, 503
// "<name> is not reachable" for the first check that fails, otherwise 200
// {"status":"ready"}. The cause of a failed ping is not sent to the client.
func Ready(opts ReadyOptions, checks ...Check) http.Handler {
	if opts.Draining == nil {
		opts.Draining = system.Draining
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 2 * time.Second
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if opts.Draining() {
			Unavailable(w, "draining")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), opts.Timeout)
		defer cancel()
		for _, c := range checks {
			if c.Ping == nil {
				continue
			}
			if err := c.Ping.Ping(ctx); err != nil {
				Unavailable(w, c.Name+" is not reachable")
				return
			}
		}
		JSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
}

// Limit reads ?limit= leniently: def when it is missing, not a number or
// not positive, never more than max. ParsePage is the strict variant that
// answers 400.
func Limit(r *http.Request, def, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}
