package secret

import "testing"

func TestRoundTrip(t *testing.T) {
	s, err := New("MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	if err != nil {
		t.Fatal(err)
	}
	box, err := s.Seal([]byte("token"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Open(box)
	if err != nil || string(got) != "token" {
		t.Fatalf("%q %v", got, err)
	}
	other, _ := New("ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=")
	if _, err := other.Open(box); err == nil {
		t.Fatal("opened with the wrong key")
	}
	if !HashEqual(Hash("a"), "a") || HashEqual(Hash("a"), "b") {
		t.Fatal("hash compare")
	}
}
