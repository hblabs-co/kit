package httpx

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// StatusError is what DoJSON returns for an answer outside 2xx. It
// carries the status and the (bounded) body for the caller to inspect;
// Error() names only the status, so a token echoed by the other side
// never reaches a log line.
type StatusError struct {
	Status int
	Header http.Header
	Body   []byte
}

func (e *StatusError) Error() string { return fmt.Sprintf("unexpected status %d", e.Status) }

// DoJSON sends req and decodes a 2xx JSON answer into out (nil = the
// body is read and dropped). At most maxBody bytes of the answer are
// read (<= 0 means 1 MiB). A status outside 2xx is a *StatusError.
// Errors never include request headers or the request body.
func DoJSON(client *http.Client, req *http.Request, out any, maxBody int64) error {
	if client == nil {
		client = http.DefaultClient
	}
	if maxBody <= 0 {
		maxBody = 1 << 20
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &StatusError{Status: resp.StatusCode, Header: resp.Header, Body: body}
	}
	if out == nil || len(body) == 0 {
		return nil
	}
	return json.Unmarshal(body, out)
}
