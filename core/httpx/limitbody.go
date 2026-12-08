package httpx

import "net/http"

// LimitBody caps every request body at def bytes with
// http.MaxBytesReader, so no handler can be made to read an unbounded
// upload. override, when not nil, may return a different cap for a
// request (an import endpoint that takes large files); a result <= 0
// means "use def". Handlers may still read less.
func LimitBody(def int64, override func(*http.Request) int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil && r.Body != http.NoBody {
				limit := def
				if override != nil {
					if n := override(r); n > 0 {
						limit = n
					}
				}
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}
