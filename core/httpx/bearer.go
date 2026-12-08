package httpx

import (
	"net/http"
	"strings"

	"github.com/hblabs-co/kit/core/constants"
)

// BearerToken returns the token of an "Authorization: Bearer <token>"
// request header. ok is false when the header is missing, uses another
// scheme or carries an empty token. The scheme is matched without
// regard to case, as RFC 9110 asks.
func BearerToken(r *http.Request) (token string, ok bool) {
	scheme, token, _ := strings.Cut(r.Header.Get(constants.HeaderAuthorization), " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return "", false
	}
	return token, true
}

// SetBearer sets "Authorization: Bearer <token>" on an outgoing request.
func SetBearer(req *http.Request, token string) {
	req.Header.Set(constants.HeaderAuthorization, "Bearer "+token)
}
