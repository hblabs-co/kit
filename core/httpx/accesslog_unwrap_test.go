package httpx

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

type hijackable struct {
	*httptest.ResponseRecorder
	hijacked bool
}

func (h *hijackable) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	return nil, nil, nil
}

func TestStatusRecorderUnwrapAndHijack(t *testing.T) {
	raw := &hijackable{ResponseRecorder: httptest.NewRecorder()}
	rec := &statusRecorder{ResponseWriter: raw, status: http.StatusOK}
	if rec.Unwrap() != http.ResponseWriter(raw) {
		t.Fatal("Unwrap does not return the wrapped writer")
	}
	if _, _, err := rec.Hijack(); err != nil || !raw.hijacked {
		t.Fatalf("Hijack: err %v, forwarded %v", err, raw.hijacked)
	}
	plain := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	if _, _, err := plain.Hijack(); err == nil {
		t.Fatal("Hijack on a writer that cannot be hijacked must fail")
	}
}
