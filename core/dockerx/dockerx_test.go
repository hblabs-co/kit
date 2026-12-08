package dockerx

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type call struct {
	method, path, query, auth string
	body                      map[string]any
}

func daemon(t *testing.T, answer func(c call, w http.ResponseWriter)) (*Client, *[]call) {
	t.Helper()
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := call{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("X-Registry-Auth")}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &c.body)
		}
		calls = append(calls, c)
		answer(c, w)
	}))
	t.Cleanup(srv.Close)
	return NewHTTP(srv.Client(), srv.URL+"/"), &calls
}

func TestInspectCreateStartStopRemove(t *testing.T) {
	c, calls := daemon(t, func(c call, w http.ResponseWriter) {
		switch {
		case c.method == "GET" && c.path == "/containers/worker/json":
			_, _ = w.Write([]byte(`{"Id":"abc","Name":"/worker","Image":"sha256:1",
			  "State":{"Running":true,"ExitCode":0,"StartedAt":"2026-01-31T09:00:00.5Z"},
			  "Config":{"Image":"reg.example.test/team/worker:1.2.3","Env":["A=1"],"Labels":{"role":"worker"}},
			  "Mounts":[{"Type":"volume","Name":"data","Source":"/var/lib/docker/volumes/data/_data","Destination":"/data","RW":true},
			            {"Type":"bind","Source":"/var/run/docker.sock","Destination":"/var/run/docker.sock","RW":true}]}`))
		case c.method == "GET":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"No such container: gone"}`))
		case c.path == "/containers/create":
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"Id":"new1","Warnings":[]}`))
		case c.path == "/containers/busy/start":
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"message":"port is already allocated"}`))
		case c.method == "DELETE" && c.path == "/containers/gone":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"No such container: gone"}`))
		case c.path == "/containers/new1/stop":
			w.WriteHeader(304) // it was not running
		default:
			w.WriteHeader(204)
		}
	})
	ctx := context.Background()
	got, err := c.Inspect(ctx, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "abc" || got.Name != "worker" || got.Image != "reg.example.test/team/worker:1.2.3" || got.ImageID != "sha256:1" ||
		!got.Running || got.Started.IsZero() || got.Env[0] != "A=1" || got.Labels["role"] != "worker" ||
		len(got.Mounts) != 2 || got.Mounts[0].Name != "data" || got.Mounts[0].Destination != "/data" || got.Mounts[1].Type != "bind" {
		t.Fatalf("%+v", got)
	}
	if _, err := c.Inspect(ctx, "gone"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a container that is gone: %v", err)
	}
	id, err := c.Create(ctx, "my worker", Spec{
		Image: "reg.example.test/team/worker:1.2.4", Env: []string{"A=1"}, Labels: map[string]string{"role": "worker"},
		Hostname: "vm-1", Binds: []string{"data:/data"}, GroupAdd: []string{"998"}, Restart: "unless-stopped", StopTimeout: 40 * time.Second,
	})
	if err != nil || id != "new1" {
		t.Fatalf("%q %v", id, err)
	}
	made := (*calls)[len(*calls)-1]
	host := made.body["HostConfig"].(map[string]any)
	if made.query != "name=my+worker" || made.body["Image"] != "reg.example.test/team/worker:1.2.4" || made.body["Hostname"] != "vm-1" ||
		made.body["StopTimeout"].(float64) != 40 || host["RestartPolicy"].(map[string]any)["Name"] != "unless-stopped" ||
		host["Binds"].([]any)[0] != "data:/data" || host["GroupAdd"].([]any)[0] != "998" {
		t.Fatalf("create sent %v ? %s", made.body, made.query)
	}
	if _, has := made.body["Cmd"]; has {
		t.Fatal("no command was given, the image's own must stay")
	}
	if err := c.Start(ctx, "new1"); err != nil {
		t.Fatal(err)
	}
	var de *Error
	if err := c.Start(ctx, "busy"); !errors.As(err, &de) || de.Status != 409 || de.Message != "port is already allocated" {
		t.Fatalf("a start the daemon refuses: %v", err)
	}
	if err := c.Stop(ctx, "new1", 40*time.Second); err != nil {
		t.Fatalf("stopping what does not run: %v", err)
	}
	if got := (*calls)[len(*calls)-1]; got.query != "t=40" {
		t.Fatalf("stop query %q", got.query)
	}
	if err := c.Remove(ctx, "gone", true); err != nil {
		t.Fatalf("removing what is gone: %v", err)
	}
	if got := (*calls)[len(*calls)-1]; got.method != "DELETE" || got.query != "force=1" {
		t.Fatalf("remove %+v", got)
	}
}

func TestPull(t *testing.T) {
	stream := ""
	c, calls := daemon(t, func(c call, w http.ResponseWriter) {
		if c.path == "/images/reg.example.test:5000/team/worker:1.2.4/json" {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"No such image"}`))
			return
		}
		_, _ = w.Write([]byte(stream))
	})
	ctx := context.Background()
	ref := "reg.example.test:5000/team/worker:1.2.4"
	if ok, err := c.ImageExists(ctx, ref); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}

	stream = `{"status":"Pulling from team/worker","id":"1.2.4"}
{"status":"Already exists","id":"a"}
{"status":"Pulling fs layer","id":"b"}
{"status":"Pulling fs layer","id":"c"}
{"status":"Downloading","id":"b","progressDetail":{"current":10,"total":100}}
{"status":"Pull complete","id":"b"}
{"status":"Pull complete","id":"c"}
{"status":"Digest: sha256:abc"}
{"status":"Status: Downloaded newer image"}
`
	var seen []Progress
	err := c.Pull(ctx, ref, &Auth{Username: "u", Password: "p", ServerAddress: "reg.example.test:5000"}, func(p Progress) { seen = append(seen, p) })
	if err != nil {
		t.Fatal(err)
	}
	last := seen[len(seen)-1]
	if last.Layers != 3 || last.Done != 3 || seen[0].Done != 1 {
		t.Fatalf("progress %+v", seen)
	}
	sent := (*calls)[len(*calls)-1]
	if sent.query != "fromImage=reg.example.test%3A5000%2Fteam%2Fworker&tag=1.2.4" {
		t.Fatalf("query %q", sent.query)
	}
	raw, err := base64.URLEncoding.DecodeString(sent.auth)
	if err != nil || !strings.Contains(string(raw), `"username":"u"`) || !strings.Contains(string(raw), `"serveraddress":"reg.example.test:5000"`) {
		t.Fatalf("auth header %q %v", raw, err)
	}

	// The registry's refusal arrives in the stream of a 200.
	stream = `{"status":"Pulling from team/worker","id":"9.9.9"}
{"errorDetail":{"message":"manifest for reg.example.test:5000/team/worker:9.9.9 not found: manifest unknown"},"error":"manifest for reg.example.test:5000/team/worker:9.9.9 not found: manifest unknown"}
`
	if err := c.Pull(ctx, ref, nil, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an image that is not there: %v", err)
	}
	stream = `{"error":"unauthorized: authentication required"}` + "\n"
	var de *Error
	if err := c.Pull(ctx, ref, nil, nil); !errors.As(err, &de) || de.Status != 401 {
		t.Fatalf("a refused login: %v", err)
	}
}

func TestRefs(t *testing.T) {
	for ref, want := range map[string][3]string{
		"reg.example.test/team/worker:1.2.3":      {"reg.example.test/team/worker", "1.2.3", "reg.example.test"},
		"reg.example.test:5000/team/worker":       {"reg.example.test:5000/team/worker", "", "reg.example.test:5000"},
		"reg.example.test:5000/team/worker:1.2.3": {"reg.example.test:5000/team/worker", "1.2.3", "reg.example.test:5000"},
		"busybox:1.36":                  {"busybox", "1.36", "docker.io"},
		"library/busybox":               {"library/busybox", "", "docker.io"},
		"localhost/worker:dev":          {"localhost/worker", "dev", "localhost"},
		"reg.example.test/w@sha256:abc": {"reg.example.test/w@sha256:abc", "", "reg.example.test"},
	} {
		repo, tag := SplitRef(ref)
		if repo != want[0] || tag != want[1] || RegistryHost(ref) != want[2] {
			t.Errorf("%s: %q %q %q, want %v", ref, repo, tag, RegistryHost(ref), want)
		}
	}
}

func TestAuthFromConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	login := base64.StdEncoding.EncodeToString([]byte("user:pa:ss"))
	if err := os.WriteFile(path, []byte(`{"auths":{"https://reg.example.test/v1/":{"auth":"`+login+`"},"other.example.test":{}},"credsStore":"desktop"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := AuthFromConfig(path, "reg.example.test")
	if err != nil || a == nil || a.Username != "user" || a.Password != "pa:ss" || a.ServerAddress != "reg.example.test" {
		t.Fatalf("%+v %v", a, err)
	}
	// A registry whose login is in a credential helper, or not there at all.
	for _, reg := range []string{"other.example.test", "unknown.example.test"} {
		if a, err := AuthFromConfig(path, reg); a != nil || err != nil {
			t.Fatalf("%s: %+v %v", reg, a, err)
		}
	}
	if _, err := AuthFromConfig(filepath.Join(t.TempDir(), "none.json"), "reg.example.test"); err == nil {
		t.Fatal("a missing file is an error")
	}
}
