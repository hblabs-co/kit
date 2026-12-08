package constants

// Media types for the Content-Type and Accept headers. The UTF8
// variants carry the charset parameter for responses a browser may
// render; APIs that only talk JSON use the plain form.
const (
	ContentTypeJSON        = "application/json"
	ContentTypeJSONUTF8    = "application/json; charset=utf-8"
	ContentTypeForm        = "application/x-www-form-urlencoded"
	ContentTypeEventStream = "text/event-stream"
	ContentTypeText        = "text/plain"
	ContentTypeTextUTF8    = "text/plain; charset=utf-8"
	ContentTypeHTMLUTF8    = "text/html; charset=utf-8"
	ContentTypeOctetStream = "application/octet-stream"
)
