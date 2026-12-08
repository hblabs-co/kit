package system

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestLoopStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	m := Loop("test", func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	if err := m.Register(ctx); err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer scancel()
	if err := m.Shutdown(sctx); err != nil {
		t.Fatal(err)
	}
}

func TestLoopShutdownTimesOut(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	m := Loop("stuck", func(context.Context) error { <-block; return nil })
	if err := m.Register(context.Background()); err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := m.Shutdown(sctx)
	if err == nil || !strings.Contains(err.Error(), "stuck loop did not stop") {
		t.Fatalf("err = %v", err)
	}
	// Never registered: nothing to wait for.
	if err := Loop("idle", nil).Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCloser(t *testing.T) {
	closed := false
	m := Closer("store", func(context.Context) error { closed = true; return nil })
	if err := m.Register(context.Background()); err != nil || closed {
		t.Fatalf("Register: err %v, closed %v", err, closed)
	}
	if err := m.Shutdown(context.Background()); err != nil || !closed {
		t.Fatalf("Shutdown: err %v, closed %v", err, closed)
	}
	boom := errors.New("boom")
	err := Closer("bus", func(context.Context) error { return boom }).Shutdown(context.Background())
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "close bus") {
		t.Fatalf("err = %v", err)
	}
}
