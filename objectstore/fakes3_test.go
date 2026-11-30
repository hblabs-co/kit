package objectstore

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeS3 is a minimal in-process S3 endpoint: path-style requests,
// one bucket, no signature checks. It speaks just enough of the
// protocol for the calls this package makes (ListObjectsV2, HEAD,
// GET, DELETE, PUT with x-amz-copy-source), which keeps the tests
// hermetic without a MinIO container or a third-party fake.
type fakeS3 struct {
	bucket string

	mu      sync.Mutex
	objects map[string]fakeObject
}

type fakeObject struct {
	body        []byte
	contentType string
	modified    time.Time
}

func (o fakeObject) etag() string {
	sum := md5.Sum(o.body)
	return hex.EncodeToString(sum[:])
}

// newFakeClient starts a fakeS3 and returns a Client pointed at it.
func newFakeClient(t *testing.T) (*Client, *fakeS3) {
	t.Helper()
	f := &fakeS3{bucket: "test-bucket", objects: map[string]fakeObject{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	c, err := New(Config{
		Endpoint:  u.Host,
		AccessKey: "ak",
		SecretKey: "sk",
		Region:    defaultRegion, // skips the bucket-location lookup
		Bucket:    f.bucket,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c, f
}

// seed stores an object directly, bypassing the client.
func (f *fakeS3) seed(key, body, contentType string, modified time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = fakeObject{body: []byte(body), contentType: contentType, modified: modified}
}

func (f *fakeS3) get(key string) (fakeObject, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	return o, ok
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	if bucket != f.bucket {
		s3Error(w, r, http.StatusNotFound, "NoSuchBucket")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case key == "" && r.Method == http.MethodGet:
		f.list(w, r)
	case r.Method == http.MethodHead || r.Method == http.MethodGet:
		o, ok := f.objects[key]
		if !ok {
			s3Error(w, r, http.StatusNotFound, "NoSuchKey")
			return
		}
		h := w.Header()
		h.Set("Content-Length", fmt.Sprint(len(o.body)))
		h.Set("Content-Type", o.contentType)
		h.Set("ETag", `"`+o.etag()+`"`)
		h.Set("Last-Modified", o.modified.UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(o.body)
		}
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "":
		src, _ := url.PathUnescape(r.Header.Get("X-Amz-Copy-Source"))
		_, srcKey, _ := strings.Cut(strings.TrimPrefix(src, "/"), "/")
		o, ok := f.objects[srcKey]
		if !ok {
			s3Error(w, r, http.StatusNotFound, "NoSuchKey")
			return
		}
		o.modified = time.Now()
		f.objects[key] = o
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprintf(w, `<CopyObjectResult><ETag>"%s"</ETag><LastModified>%s</LastModified></CopyObjectResult>`,
			o.etag(), o.modified.UTC().Format(time.RFC3339))
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-Amz-Decoded-Content-Length") != "" {
			body = decodeAWSChunked(body)
		}
		o := fakeObject{body: body, contentType: r.Header.Get("Content-Type"), modified: time.Now()}
		f.objects[key] = o
		w.Header().Set("ETag", `"`+o.etag()+`"`)
		w.WriteHeader(http.StatusOK)
	default:
		s3Error(w, r, http.StatusNotImplemented, "NotImplemented")
	}
}

// list answers ListObjectsV2 (recursive: no delimiter handling).
func (f *fakeS3) list(w http.ResponseWriter, r *http.Request) {
	type content struct {
		Key          string
		LastModified string
		ETag         string
		Size         int64
	}
	type result struct {
		XMLName     xml.Name `xml:"ListBucketResult"`
		Name        string
		Prefix      string
		KeyCount    int
		IsTruncated bool
		Contents    []content
	}
	prefix := r.URL.Query().Get("prefix")
	res := result{Name: f.bucket, Prefix: prefix}
	keys := make([]string, 0, len(f.objects))
	for k := range f.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		o := f.objects[k]
		res.Contents = append(res.Contents, content{
			Key:          k,
			LastModified: o.modified.UTC().Format(time.RFC3339),
			ETag:         `"` + o.etag() + `"`,
			Size:         int64(len(o.body)),
		})
	}
	res.KeyCount = len(res.Contents)
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(res)
}

// decodeAWSChunked strips the aws-chunked framing minio-go uses for
// plain-HTTP uploads: "<hex size>[;ext]\r\n<data>\r\n" repeated,
// ending with a zero-size chunk and optional trailers.
func decodeAWSChunked(b []byte) []byte {
	var out []byte
	for {
		line, rest, ok := strings.Cut(string(b), "\r\n")
		if !ok {
			return out
		}
		sizeHex, _, _ := strings.Cut(line, ";")
		var n int
		if _, err := fmt.Sscanf(sizeHex, "%x", &n); err != nil || n == 0 || n > len(rest) {
			return out
		}
		out = append(out, rest[:n]...)
		b = []byte(strings.TrimPrefix(rest[n:], "\r\n"))
	}
}

// s3Error writes an S3-style XML error (headers only for HEAD).
func s3Error(w http.ResponseWriter, r *http.Request, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
	}
}
