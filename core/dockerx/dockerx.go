// Package dockerx is the small part of the Docker Engine API a supervisor
// needs to keep one container on the right image: inspect, pull, create,
// start, stop, remove. It speaks HTTP over the daemon's unix socket and has
// no dependency on the Docker client module.
//
// Whoever can reach that socket controls the machine. Keep it in a process
// that runs nothing it did not build.
package dockerx

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hblabs-co/kit/core/constants"
)

// DefaultSocket is where the daemon listens.
const DefaultSocket = "/var/run/docker.sock"

// ErrNotFound: the daemon knows no such container or image.
var ErrNotFound = errors.New("dockerx: not found")

// Error is an answer of the daemon that is not a success.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("docker: %s (HTTP %d)", e.Message, e.Status) }

// Client talks to one daemon.
type Client struct {
	http *http.Client
	base string
}

// New returns a client for the daemon behind a unix socket; an empty path
// means DefaultSocket.
func New(socket string) *Client {
	if socket == "" {
		socket = DefaultSocket
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &Client{http: &http.Client{Transport: tr}, base: "http://docker"}
}

// NewHTTP returns a client for a daemon reachable at base with the given
// HTTP client: a TCP endpoint, or a test server.
func NewHTTP(client *http.Client, base string) *Client {
	return &Client{http: client, base: strings.TrimRight(base, "/")}
}

func (c *Client) do(ctx context.Context, method, path string, header http.Header, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if body != nil {
		req.Header.Set(constants.HeaderContentType, constants.ContentTypeJSON)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker: %w", err)
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		defer resp.Body.Close()
		var msg struct {
			Message string `json:"message"`
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.Unmarshal(b, &msg) != nil || msg.Message == "" {
			msg.Message = strings.TrimSpace(string(b))
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, msg.Message)
		}
		return nil, &Error{Status: resp.StatusCode, Message: msg.Message}
	}
	return resp, nil
}

func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.do(ctx, method, path, nil, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

// Ping reports whether the daemon answers.
func (c *Client) Ping(ctx context.Context) error {
	return c.call(ctx, http.MethodGet, "/_ping", nil, nil)
}

// Info is what the daemon says about its machine.
type Info struct {
	Name          string // the machine's host name
	ServerVersion string
}

func (c *Client) Info(ctx context.Context) (Info, error) {
	var out Info
	err := c.call(ctx, http.MethodGet, "/info", nil, &out)
	return out, err
}

// Mount is one volume or bind of a container.
type Mount struct {
	Type        string // "volume" | "bind" | ...
	Name        string // of a volume
	Source      string // host path
	Destination string // path in the container
	RW          bool
}

// Container is the state of one container.
type Container struct {
	ID       string
	Name     string // without the leading "/"
	Image    string // the reference it was created from
	ImageID  string
	Running  bool
	ExitCode int
	Started  time.Time
	Env      []string
	Labels   map[string]string
	Mounts   []Mount
}

// Inspect returns a container by id or name; ErrNotFound when there is none.
func (c *Client) Inspect(ctx context.Context, idOrName string) (Container, error) {
	var raw struct {
		ID    string `json:"Id"`
		Name  string
		Image string
		State struct {
			Running   bool
			ExitCode  int
			StartedAt time.Time
		}
		Config struct {
			Image  string
			Env    []string
			Labels map[string]string
		}
		Mounts []Mount
	}
	if err := c.call(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil, &raw); err != nil {
		return Container{}, err
	}
	return Container{
		ID: raw.ID, Name: strings.TrimPrefix(raw.Name, "/"), Image: raw.Config.Image, ImageID: raw.Image,
		Running: raw.State.Running, ExitCode: raw.State.ExitCode, Started: raw.State.StartedAt,
		Env: raw.Config.Env, Labels: raw.Config.Labels, Mounts: raw.Mounts,
	}, nil
}

// ImageExists reports whether the daemon already has the image.
func (c *Client) ImageExists(ctx context.Context, ref string) (bool, error) {
	err := c.call(ctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil, nil)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Spec describes a container to create.
type Spec struct {
	Image    string
	Cmd      []string // nil = the image's own
	Env      []string
	Labels   map[string]string
	Hostname string
	// Binds are "volume-or-host-path:container-path[:ro]".
	Binds    []string
	GroupAdd []string
	// Restart is a restart policy name: "no", "always", "unless-stopped",
	// "on-failure". Empty = "no".
	Restart     string
	StopTimeout time.Duration // how long a stop waits before it kills; 0 = the daemon's default
	NetworkMode string        // empty = the default bridge
}

// Create makes a container and returns its id. It does not start it.
func (c *Client) Create(ctx context.Context, name string, s Spec) (string, error) {
	body := map[string]any{
		"Image": s.Image, "Env": s.Env, "Labels": s.Labels, "Hostname": s.Hostname,
		"HostConfig": map[string]any{
			"Binds": s.Binds, "GroupAdd": s.GroupAdd, "NetworkMode": s.NetworkMode,
			"RestartPolicy": map[string]any{"Name": s.Restart},
		},
	}
	if len(s.Cmd) > 0 {
		body["Cmd"] = s.Cmd
	}
	if s.StopTimeout > 0 {
		body["StopTimeout"] = int(s.StopTimeout.Seconds())
	}
	var out struct {
		ID string `json:"Id"`
	}
	path := "/containers/create"
	if name != "" {
		path += "?name=" + url.QueryEscape(name)
	}
	if err := c.call(ctx, http.MethodPost, path, body, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// Start starts a created or stopped container. Starting one that runs is
// not an error.
func (c *Client) Start(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, nil)
}

// Stop asks a container to stop and kills it after timeout. Stopping one
// that does not run is not an error.
func (c *Client) Stop(ctx context.Context, id string, timeout time.Duration) error {
	path := "/containers/" + url.PathEscape(id) + "/stop"
	if timeout > 0 {
		path += "?t=" + strconv.Itoa(int(timeout.Seconds()))
	}
	return c.call(ctx, http.MethodPost, path, nil, nil)
}

// Remove deletes a container; force also kills one that runs. Removing one
// that is gone is not an error.
func (c *Client) Remove(ctx context.Context, id string, force bool) error {
	path := "/containers/" + url.PathEscape(id)
	if force {
		path += "?force=1"
	}
	err := c.call(ctx, http.MethodDelete, path, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Auth is a registry login.
type Auth struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	ServerAddress string `json:"serveraddress"`
}

// Progress is how far a pull is.
type Progress struct {
	Layers int // layers the image has, as far as the daemon has said
	Done   int // layers that are there
	Status string
}

// Pull downloads an image. auth may be nil for a public one. progress is
// called as layers arrive and may be nil. A pull the registry refuses
// returns an *Error although the daemon answered 200: the refusal comes in
// the stream.
func (c *Client) Pull(ctx context.Context, ref string, auth *Auth, progress func(Progress)) error {
	repo, tag := SplitRef(ref)
	q := url.Values{"fromImage": {repo}}
	if tag != "" {
		q.Set("tag", tag)
	}
	header := http.Header{}
	if auth != nil {
		b, _ := json.Marshal(auth)
		header.Set("X-Registry-Auth", base64.URLEncoding.EncodeToString(b))
	}
	resp, err := c.do(ctx, http.MethodPost, "/images/create?"+q.Encode(), header, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	layers := map[string]bool{} // id -> done
	dec := json.NewDecoder(resp.Body)
	for {
		var line struct {
			Status string `json:"status"`
			ID     string `json:"id"`
			Error  string `json:"error"`
		}
		if err := dec.Decode(&line); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("docker: pull: %w", err)
		}
		if line.Error != "" {
			status := http.StatusBadGateway
			low := strings.ToLower(line.Error)
			switch {
			case strings.Contains(low, "not found") || strings.Contains(low, "manifest unknown"):
				return fmt.Errorf("%w: %s", ErrNotFound, line.Error)
			case strings.Contains(low, "unauthorized") || strings.Contains(low, "denied") || strings.Contains(low, "authentication"):
				status = http.StatusUnauthorized
			}
			return &Error{Status: status, Message: line.Error}
		}
		if line.ID == "" || progress == nil {
			continue
		}
		switch line.Status {
		case "Pulling fs layer", "Waiting", "Downloading", "Verifying Checksum", "Download complete", "Extracting":
			if _, ok := layers[line.ID]; !ok {
				layers[line.ID] = false
			}
		case "Pull complete", "Already exists":
			layers[line.ID] = true
		default:
			continue // "Pulling from ..." carries the tag as id
		}
		p := Progress{Layers: len(layers), Status: line.Status}
		for _, done := range layers {
			if done {
				p.Done++
			}
		}
		progress(p)
	}
}

// SplitRef cuts an image reference into repository and tag. A reference
// with a digest keeps it in the repository part.
func SplitRef(ref string) (repo, tag string) {
	if strings.Contains(ref, "@") {
		return ref, ""
	}
	i := strings.LastIndex(ref, ":")
	if i < 0 || strings.Contains(ref[i:], "/") { // the colon of a registry port
		return ref, ""
	}
	return ref[:i], ref[i+1:]
}

// RegistryHost is the registry of an image reference: the part before the
// first "/" when it looks like a host, else Docker Hub.
func RegistryHost(ref string) string {
	first, _, ok := strings.Cut(ref, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "docker.io"
}

// AuthFromConfig reads the login for a registry from a Docker client
// configuration file (~/.docker/config.json). It returns nil without an
// error when the file has no login for that registry, which is also the
// case when the logins are kept in a credential helper.
func AuthFromConfig(path, registry string) (*Auth, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Auths map[string]struct {
			Auth     string `json:"auth"`
			Username string `json:"username"`
			Password string `json:"password"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("dockerx: %s: %w", path, err)
	}
	for key, a := range cfg.Auths {
		host := strings.TrimPrefix(strings.TrimPrefix(key, "https://"), "http://")
		host, _, _ = strings.Cut(host, "/")
		if host != registry {
			continue
		}
		user, pass := a.Username, a.Password
		if a.Auth != "" {
			raw, err := base64.StdEncoding.DecodeString(a.Auth)
			if err != nil {
				return nil, fmt.Errorf("dockerx: %s: the login of %s is not readable", path, registry)
			}
			user, pass, _ = strings.Cut(string(raw), ":")
		}
		if user == "" && pass == "" {
			return nil, nil
		}
		return &Auth{Username: user, Password: pass, ServerAddress: registry}, nil
	}
	return nil, nil
}
