package httpx

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RetryAfter parses the value of a Retry-After header: a number of seconds
// or an HTTP date. now is the reference for the date form. It returns false
// when the value is empty, malformed, zero, negative or a date that is not
// in the future, so a true result always carries a positive duration.
//
//	if d, ok := httpx.RetryAfter(res.Header.Get(constants.HeaderRetryAfter), time.Now()); ok {
//	    time.Sleep(d)
//	}
func RetryAfter(header string, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(header)
	if v == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		// Bounded so the multiplication below cannot overflow.
		if n <= 0 || n > int64(maxRetryAfter/time.Second) {
			return 0, false
		}
		return time.Duration(n) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now), true
	}
	return 0, false
}

// maxRetryAfter is the largest delay RetryAfter accepts in the seconds form;
// anything longer is treated as garbage.
const maxRetryAfter = 366 * 24 * time.Hour
