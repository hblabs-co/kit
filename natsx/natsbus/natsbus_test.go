package natsbus

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hblabs-co/kit/core/bus"
	"github.com/hblabs-co/kit/core/bus/bustest"
)

func connect(t *testing.T, name string) *Bus {
	t.Helper()
	url := os.Getenv(EnvTestURL)
	if url == "" {
		t.Skipf("%s is not set", EnvTestURL)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := Connect(ctx, Options{URL: url, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestConnectNeedsURL(t *testing.T) {
	if _, err := Connect(context.Background(), Options{}); err == nil {
		t.Fatal("Connect without a URL succeeded")
	}
}

func TestConformance(t *testing.T) {
	bustest.Run(t, func(t *testing.T) bus.Bus { return connect(t, "bustest") })
}

// What the driver is for: an event published by one replica reaches the
// subscribers of another.
func TestAcrossConnections(t *testing.T) {
	a, b := connect(t, "replica-a"), connect(t, "replica-b")
	defer a.Close()
	defer b.Close()
	root := fmt.Sprintf("bt%d", time.Now().UnixNano())

	got := make(chan string, 16)
	sub, err := a.Subscribe(root+".events.*.job-updated", func(subject string, data []byte) {
		got <- subject + " " + string(data)
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := b.Publish(ctx, root+".events.w.job-updated", []byte(fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		select {
		case m := <-got:
			if want := fmt.Sprintf("%s.events.w.job-updated %d", root, i); m != want {
				t.Fatalf("got %q, want %q", m, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("message did not cross connections")
		}
	}
	if err := a.Ping(ctx); err != nil {
		t.Fatal(err)
	}

	// After Close: Unsubscribe and a second Close are harmless, Publish and
	// Ping report the closed connection.
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sub.Unsubscribe(); err != nil {
		t.Fatalf("Unsubscribe after Close: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := a.Publish(ctx, root+".x", nil); err == nil {
		t.Fatal("Publish after Close succeeded")
	}
	if err := a.Ping(ctx); err == nil {
		t.Fatal("Ping after Close succeeded")
	}
}
