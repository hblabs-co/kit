package objectstore

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

func TestList(t *testing.T) {
	c, f := newFakeClient(t)
	f.seed("content/de/home.yaml", "a: 1", "application/yaml", t0)
	f.seed("content/en/home.yaml", "a: 22", "application/yaml", t0)
	f.seed("media/logo.png", "png", "image/png", t0)

	got, err := c.List(context.Background(), "content/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("List = %d objects, want 2: %+v", len(got), got)
	}
	if got[0].Key != "content/de/home.yaml" || got[1].Key != "content/en/home.yaml" {
		t.Errorf("keys = %q, %q", got[0].Key, got[1].Key)
	}
	if got[1].Size != 5 {
		t.Errorf("Size = %d, want 5", got[1].Size)
	}
	if want := (fakeObject{body: []byte("a: 1")}).etag(); got[0].ETag != want {
		t.Errorf("ETag = %q, want unquoted %q", got[0].ETag, want)
	}
	if !got[0].LastModified.Equal(t0) {
		t.Errorf("LastModified = %v, want %v", got[0].LastModified, t0)
	}

	all, err := c.List(context.Background(), "")
	if err != nil || len(all) != 3 {
		t.Fatalf("List(\"\") = %d, %v; want 3 objects", len(all), err)
	}
	none, err := c.List(context.Background(), "nope/")
	if err != nil || len(none) != 0 {
		t.Fatalf("List(nope/) = %v, %v; want empty", none, err)
	}
}

func TestStat(t *testing.T) {
	c, f := newFakeClient(t)
	f.seed("a.txt", "hello", "text/plain", t0)

	info, err := c.Stat(context.Background(), "a.txt")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Key != "a.txt" || info.Size != 5 || info.ContentType != "text/plain" ||
		!info.LastModified.Equal(t0) || strings.Contains(info.ETag, `"`) || info.ETag == "" {
		t.Errorf("Stat = %+v", info)
	}

	_, err = c.Stat(context.Background(), "missing.txt")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat(missing) err = %v, want ErrNotFound", err)
	}
	if _, err := c.Stat(context.Background(), ""); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Stat(\"\") err = %v, want empty-key error", err)
	}
}

func TestGet_NotFound(t *testing.T) {
	c, f := newFakeClient(t)
	f.seed("a.txt", "hello", "text/plain", t0)

	rc, err := c.Get(context.Background(), "a.txt")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(b) != "hello" {
		t.Errorf("body = %q", b)
	}
	if _, err := c.Get(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(missing) err = %v, want ErrNotFound", err)
	}
}

func TestDelete(t *testing.T) {
	c, f := newFakeClient(t)
	f.seed("a.txt", "hello", "text/plain", t0)

	if err := c.Delete(context.Background(), "a.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := f.get("a.txt"); ok {
		t.Error("object still present after Delete")
	}
	// Idempotent, like S3.
	if err := c.Delete(context.Background(), "a.txt"); err != nil {
		t.Errorf("second Delete: %v", err)
	}
	if err := c.Delete(context.Background(), ""); err == nil {
		t.Error("Delete(\"\") = nil, want error")
	}
}

func TestCopy(t *testing.T) {
	c, f := newFakeClient(t)
	f.seed("draft/home.yaml", "title: x", "application/yaml", t0)

	if err := c.Copy(context.Background(), "draft/home.yaml", "live/home.yaml"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	o, ok := f.get("live/home.yaml")
	if !ok || string(o.body) != "title: x" || o.contentType != "application/yaml" {
		t.Errorf("copied object = %+v, %v", o, ok)
	}
	if _, ok := f.get("draft/home.yaml"); !ok {
		t.Error("Copy removed the source")
	}

	err := c.Copy(context.Background(), "draft/missing.yaml", "live/x.yaml")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Copy(missing) err = %v, want ErrNotFound", err)
	}
	if err := c.Copy(context.Background(), "", "x"); err == nil {
		t.Error("Copy with empty src = nil, want error")
	}
}

func TestPut_RoundTrip(t *testing.T) {
	c, _ := newFakeClient(t)
	body := "plain body"
	if err := c.Put(context.Background(), "p.txt", strings.NewReader(body), int64(len(body)), "text/plain"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	info, err := c.Stat(context.Background(), "p.txt")
	if err != nil {
		t.Fatalf("Stat after Put: %v", err)
	}
	if info.ContentType != "text/plain" || info.Size != int64(len(body)) {
		t.Errorf("Stat after Put = %+v", info)
	}
}
