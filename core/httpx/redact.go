package httpx

import "net/url"

// RedactedURL is what RedactURL returns for input that is not a URL.
const RedactedURL = "<url>"

// RedactURL returns raw reduced to scheme, host and path, for logs and error
// messages. Query string, fragment and userinfo are dropped because that is
// where tokens, signatures and paging cursors travel. Input that does not
// parse is replaced by RedactedURL as a whole, never echoed.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return RedactedURL
	}
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment, u.User = "", false, "", "", nil
	return u.String()
}
