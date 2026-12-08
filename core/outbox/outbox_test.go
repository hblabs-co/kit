package outbox

import (
	"strings"
	"testing"
)

func TestBoundedButNeverDropsCritical(t *testing.T) {
	o := New(3)
	o.Push(&Item{Data: []byte("r1"), Class: Critical})
	for i := 0; i < 10; i++ {
		o.Push(&Item{Data: []byte{'e', byte('0' + i)}, Class: Buffered})
	}
	o.Push(&Item{Data: []byte("r2"), Class: Critical})
	o.Push(&Item{Data: []byte("r3"), Class: Critical})
	o.Push(&Item{Data: []byte("r4"), Class: Critical})
	var got []string
	for it := o.Head(); it != nil; it = o.Head() {
		got = append(got, string(it.Data))
		o.Done(it)
	}
	if s := strings.Join(got, ","); s != "r1,r2,r3,r4" {
		t.Fatalf("outbox kept %s", s)
	}
	if _, dropped := o.Stats(); dropped != 10 {
		t.Fatalf("dropped %d, want 10", dropped)
	}
	select {
	case <-o.Idle():
	default:
		t.Fatal("empty outbox is not idle")
	}

	// Oldest events go first, newest stay.
	o = New(2)
	for i := 0; i < 4; i++ {
		o.Push(&Item{Data: []byte{byte('0' + i)}, Class: Buffered})
	}
	if s := string(o.Head().Data); s != "2" {
		t.Fatalf("head %s, want 2", s)
	}
}

func TestKeyReplacesAndVolatilePurges(t *testing.T) {
	o := New(10)
	o.Push(&Item{Data: []byte("a1"), Class: Critical, Key: "a"})
	o.Push(&Item{Data: []byte("hb"), Class: Volatile})
	o.Push(&Item{Data: []byte("a2"), Class: Critical, Key: "a"})
	select {
	case <-o.Wake():
	default:
		t.Fatal("no wake after Push")
	}
	if q, _ := o.Stats(); q != 2 {
		t.Fatalf("queued %d, want 2", q)
	}
	if s := string(o.Head().Data); s != "a2" {
		t.Fatalf("head %s, want the replacement a2", s)
	}
	o.PurgeVolatile()
	if q, _ := o.Stats(); q != 1 {
		t.Fatalf("queued %d after purge, want 1", q)
	}
	select {
	case <-o.Idle():
		t.Fatal("idle with a frame queued")
	default:
	}
	o.Done(o.Head())
	<-o.Idle()
}
