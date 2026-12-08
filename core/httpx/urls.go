package httpx

import (
	"net/http"
	"net/url"
	"strings"
)

// URLUnder reports whether raw is a URL of the site at base: same
// scheme, same host, and a path equal to or below base's path. It
// compares parsed parts, because a prefix test on the strings would
// accept "https://app.example.evil.test" for "https://app.example".
// URLs with user info or a fragment are refused. Use it to check a
// redirect target a client supplied.
func URLUnder(base, raw string) bool {
	if base == "" || raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	b, err2 := url.Parse(base)
	if err != nil || err2 != nil || u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme != b.Scheme || !strings.EqualFold(u.Host, b.Host) {
		return false
	}
	path := strings.TrimSuffix(b.Path, "/")
	return path == "" || u.Path == path || strings.HasPrefix(u.Path, path+"/")
}

// WithQuery returns target with the given query parameters set
// (key, value, key, value, ...), keeping the ones it already has.
func WithQuery(target string, kv ...string) (string, error) {
	u, err := url.Parse(target)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// RedirectWith answers 302 to target with extra query parameters, the
// usual way to hand a code or an error back to a client's redirect
// URI. It reports false, without writing anything, when target is not
// a URL.
func RedirectWith(w http.ResponseWriter, r *http.Request, target string, kv ...string) bool {
	to, err := WithQuery(target, kv...)
	if err != nil {
		return false
	}
	http.Redirect(w, r, to, http.StatusFound)
	return true
}
