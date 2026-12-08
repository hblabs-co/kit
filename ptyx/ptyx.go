// Package ptyx runs interactive processes on pseudo terminals: a set of
// sessions, each a shell (or a command run by the shell) on its own PTY,
// addressed by an id the caller chooses.
//
// The package knows no wire protocol. Output and exit codes are handed to
// callbacks as raw bytes and integers; input arrives through Write. Framing,
// encoding and transport belong to the caller.
//
// Unix only: sessions are ended by signalling their process group.
package ptyx

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// Defaults and limits.
const (
	DefaultMaxSessions = 8
	DefaultChunkBytes  = 16 << 10
	DefaultKillGrace   = 2 * time.Second
	DefaultCols        = 80
	DefaultRows        = 24
	MaxDimension       = 1000 // largest accepted number of columns or rows
)

// Errors returned by a Manager. A failure to start the process is returned
// as the underlying error, unwrapped.
var (
	ErrNoID            = errors.New("ptyx: session id is empty")
	ErrExists          = errors.New("ptyx: session already open")
	ErrTooManySessions = errors.New("ptyx: too many sessions open")
	ErrNotFound        = errors.New("ptyx: no such session")
)

// Options configures a Manager.
type Options struct {
	// Shell runs the sessions. Empty: $SHELL, then bash, then sh. A name
	// that cannot be found falls through to the next candidate.
	Shell string
	// Dir is the working directory of new sessions unless the session names
	// its own. A directory that does not exist is ignored: the session
	// starts in the current directory of this process.
	Dir string
	// Env is the environment of new sessions unless the session brings its
	// own. Nil: the environment of this process.
	Env []string
	// MaxSessions limits the sessions open at once. Default 8.
	MaxSessions int
	// ChunkBytes is the largest slice handed to Output. Default 16 KiB.
	ChunkBytes int
	// KillGrace is the time between the hangup sent by Close and the kill
	// that follows it. Default 2 seconds.
	KillGrace time.Duration

	// Output receives what a session prints, in order, from one goroutine
	// per session. The slice is reused after the call returns: copy or
	// encode it before returning. May be nil.
	Output func(id string, data []byte)
	// Exit is called once per opened session, after its last Output and
	// after the session left the Manager (Count no longer includes it).
	// The code is the exit code of the process, or -1 when it was ended by
	// a signal or its status is unknown. May be nil.
	Exit func(id string, code int)
}

// Session describes a session to open.
type Session struct {
	ID string
	// Command is run by the shell (-c). Empty: an interactive shell, a
	// login shell where the shell is known to support it (bash, zsh).
	Command string
	// Cols and Rows are clamped like in Resize.
	Cols, Rows int
	// Env replaces Options.Env when not nil.
	Env []string
	// Dir replaces Options.Dir when not empty.
	Dir string
}

// Manager owns the open sessions. Safe for concurrent use.
type Manager struct {
	opt Options

	mu       sync.Mutex
	sessions map[string]*session
}

type session struct {
	id    string
	file  *os.File
	cmd   *exec.Cmd
	grace time.Duration
	once  sync.Once
}

// New returns a Manager with no sessions.
func New(opt Options) *Manager {
	if opt.MaxSessions <= 0 {
		opt.MaxSessions = DefaultMaxSessions
	}
	if opt.ChunkBytes <= 0 {
		opt.ChunkBytes = DefaultChunkBytes
	}
	if opt.KillGrace <= 0 {
		opt.KillGrace = DefaultKillGrace
	}
	return &Manager{opt: opt, sessions: map[string]*session{}}
}

// MaxSessions is the effective limit of sessions open at once.
func (m *Manager) MaxSessions() int { return m.opt.MaxSessions }

// shell picks the shell binary and says whether it understands -l.
func (m *Manager) shell() (path string, login bool) {
	for _, cand := range []string{m.opt.Shell, os.Getenv("SHELL"), "bash", "sh"} {
		if cand == "" {
			continue
		}
		if p, err := exec.LookPath(cand); err == nil {
			base := filepath.Base(p)
			return p, base == "bash" || base == "zsh"
		}
	}
	return "/bin/sh", false
}

// Count is the number of open sessions.
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Has reports whether a session with that id is open.
func (m *Manager) Has(id string) bool { return m.get(id) != nil }

// Open starts a session. It returns ErrNoID, ErrExists (the session with
// that id keeps running), ErrTooManySessions, or the error that kept the
// process from starting. When it returns nil, Exit will be called for the id.
func (m *Manager) Open(o Session) error {
	if o.ID == "" {
		return ErrNoID
	}
	m.mu.Lock()
	if _, dup := m.sessions[o.ID]; dup {
		m.mu.Unlock()
		return ErrExists
	}
	if len(m.sessions) >= m.opt.MaxSessions {
		m.mu.Unlock()
		return ErrTooManySessions
	}
	shell, login := m.shell()
	var cmd *exec.Cmd
	switch {
	case o.Command != "":
		cmd = exec.Command(shell, "-c", o.Command)
	case login:
		cmd = exec.Command(shell, "-l")
	default:
		cmd = exec.Command(shell)
	}
	cmd.Env = m.opt.Env
	if o.Env != nil {
		cmd.Env = o.Env
	}
	dir := m.opt.Dir
	if o.Dir != "" {
		dir = o.Dir
	}
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		cmd.Dir = dir
	}
	f, err := pty.StartWithSize(cmd, winsize(o.Cols, o.Rows))
	if err != nil {
		m.mu.Unlock()
		return err
	}
	s := &session{id: o.ID, file: f, cmd: cmd, grace: m.opt.KillGrace}
	m.sessions[o.ID] = s
	m.mu.Unlock()
	go m.pump(s)
	return nil
}

// Clamp is the terminal dimension used for v: def when v is not positive,
// at most MaxDimension.
func Clamp(v, def int) uint16 {
	if v <= 0 {
		v = def
	}
	if v > MaxDimension {
		v = MaxDimension
	}
	return uint16(v)
}

func winsize(cols, rows int) *pty.Winsize {
	return &pty.Winsize{Cols: Clamp(cols, DefaultCols), Rows: Clamp(rows, DefaultRows)}
}

// pump relays output until the process ends, then reports the exit code.
func (m *Manager) pump(s *session) {
	buf := make([]byte, m.opt.ChunkBytes)
	for {
		n, err := s.file.Read(buf)
		if n > 0 && m.opt.Output != nil {
			m.opt.Output(s.id, buf[:n])
		}
		if err != nil {
			break // EOF, or EIO once the child side is closed
		}
	}
	code := 0
	if err := s.cmd.Wait(); err != nil {
		code = -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
	}
	_ = s.file.Close()
	m.mu.Lock()
	if m.sessions[s.id] == s {
		delete(m.sessions, s.id)
	}
	m.mu.Unlock()
	if m.opt.Exit != nil {
		m.opt.Exit(s.id, code)
	}
}

func (m *Manager) get(id string) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

// Write sends input to a session, as if typed.
func (m *Manager) Write(id string, data []byte) error {
	s := m.get(id)
	if s == nil {
		return ErrNotFound
	}
	_, err := s.file.Write(data)
	return err
}

// Resize changes the window size of a session. Values that are not positive
// become 80 columns and 24 rows; values above MaxDimension are cut to it.
func (m *Manager) Resize(id string, cols, rows int) error {
	s := m.get(id)
	if s == nil {
		return ErrNotFound
	}
	return pty.Setsize(s.file, winsize(cols, rows))
}

// Close ends a session: its process group gets a hangup, and a kill after
// KillGrace. It does not wait; Exit is called when the process is gone.
// Closing twice is harmless.
func (m *Manager) Close(id string) error {
	s := m.get(id)
	if s == nil {
		return ErrNotFound
	}
	s.kill()
	return nil
}

// CloseAll ends every open session like Close does. Processes that detached
// from the terminal into a session of their own (a terminal multiplexer
// server, a daemon) survive.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	all := make([]*session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.mu.Unlock()
	for _, s := range all {
		s.kill()
	}
}

// kill hangs up the session's process group, then makes sure it is gone.
func (s *session) kill() {
	s.once.Do(func() {
		pid := s.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGHUP)
		_ = s.cmd.Process.Signal(syscall.SIGHUP)
		go func() {
			time.Sleep(s.grace)
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = s.cmd.Process.Kill()
			_ = s.file.Close()
		}()
	})
}
