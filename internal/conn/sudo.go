package conn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"

	"go-ssh/internal/remotefs"
)

// Errors returned by Sudo.
var (
	// ErrSudoPassword: sudo needs a password, or refused the one it got.
	ErrSudoPassword = errors.New("sudo password needed")
	// ErrSudoDenied: the login user may not run commands as root.
	ErrSudoDenied = errors.New("sudo is not allowed for this user")
)

// SudoError is a refusal by sudo itself (not by the command it ran).
type SudoError struct {
	Kind error  // ErrSudoPassword, ErrSudoDenied, or nil for other refusals
	Msg  string // sudo's own message
}

func (e *SudoError) Error() string {
	switch e.Kind {
	case ErrSudoPassword:
		return "sudo did not accept the password"
	case ErrSudoDenied:
		return "this user may not use sudo"
	}
	return e.Msg
}

func (e *SudoError) Unwrap() error { return e.Kind }

// sudoWrapper runs as root. It skips stdin up to the line $1, then runs
// the command $2. sudo -S reads the password from stdin one byte at a time,
// and only when it needs one: the token line marks where the command's own
// input starts either way, so a password can never end up in a file. The
// shell's read builtin does not read past the newline on a pipe.
const sudoWrapper = `while IFS= read -r l; do [ "$l" = "$1" ] && exec /bin/sh -c "$2"; done; echo "gossh: input marker missing" >&2; exit 97`

// Sudo runs commands as root through sudo, on hidden sessions of the login
// user. It implements remotefs.Execer. It is safe for concurrent use.
type Sudo struct {
	ex remotefs.Execer

	mu     sync.Mutex
	ready  bool
	nopass bool   // sudo needs no password
	pw     string // the login user's password for sudo
}

// NewSudo returns a Sudo that is not unlocked yet.
func NewSudo(ex remotefs.Execer) *Sudo { return &Sudo{ex: ex} }

// Ready reports whether Unlock succeeded and sudo has not refused since.
func (s *Sudo) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready
}

// Lock forgets the password.
func (s *Sudo) Lock() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready, s.nopass, s.pw = false, false, ""
}

// Unlock checks that sudo works: without a password when pw is empty,
// otherwise with pw, which is then kept (in memory only) for Exec.
func (s *Sudo) Unlock(ctx context.Context, pw string) error {
	var err error
	if pw == "" {
		err = s.ex.Exec(ctx, "exec sudo -n -- true", nil, io.Discard)
	} else {
		// -k ignores cached credentials, so the password is really checked.
		err = s.ex.Exec(ctx, "exec sudo -k -S -p '' -- true", strings.NewReader(pw+"\n"), io.Discard)
	}
	if err != nil {
		return sudoError(ctx, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready, s.nopass, s.pw = true, pw == "", pw
	return nil
}

// Exec runs cmd as root, like the login user's shell would run it. A
// refusal by sudo is returned as a *SudoError and locks s again when the
// password no longer works.
func (s *Sudo) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	w, err := s.wrap(cmd)
	if err != nil {
		return err
	}
	in := io.Reader(strings.NewReader(w.prefix))
	if stdin != nil {
		in = io.MultiReader(in, stdin)
	}
	err = s.ex.Exec(ctx, w.line, in, stdout)
	if err == nil {
		return nil
	}
	return s.failed(ctx, w, err)
}

// wrapped is a command prepared to run through sudo: run line as the login
// user and send prefix on its stdin before the command's own input.
type wrapped struct {
	line, prefix string
	nopass       bool
	pw           string // the credentials it was made with
}

// wrap prepares cmd for running as root.
func (s *Sudo) wrap(cmd string) (wrapped, error) {
	s.mu.Lock()
	ready, nopass, pw := s.ready, s.nopass, s.pw
	s.mu.Unlock()
	if !ready {
		return wrapped{}, &SudoError{Kind: ErrSudoPassword, Msg: "sudo is locked"}
	}
	tok, err := sudoToken()
	if err != nil {
		return wrapped{}, err
	}
	prefix := tok + "\n"
	opts := "-n"
	if !nopass {
		prefix = pw + "\n" + prefix
		opts = "-S -p ''"
	}
	line := "exec sudo " + opts + " -- /bin/sh -c " + remotefs.ShellQuote(sudoWrapper) + " sh " +
		remotefs.ShellQuote(tok) + " " + remotefs.ShellQuote(cmd)
	return wrapped{line: line, prefix: prefix, nopass: nopass, pw: pw}, nil
}

// failed classifies the error of a wrapped command and locks s when sudo
// no longer takes the credentials w was made with.
func (s *Sudo) failed(ctx context.Context, w wrapped, err error) error {
	err = sudoError(ctx, err)
	var se *SudoError
	if errors.As(err, &se) && se.Kind == ErrSudoPassword {
		s.mu.Lock()
		if s.pw == w.pw && s.nopass == w.nopass {
			s.ready = false
		}
		s.mu.Unlock()
	}
	return err
}

func sudoToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "gossh-" + hex.EncodeToString(b), nil
}

// sudoError tells sudo's own refusals from failures of the command it ran;
// only the former become a *SudoError.
func sudoError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	if !strings.Contains(low, "sudo") {
		return err
	}
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("sudo: a password is required", "incorrect password attempt", "sorry, try again",
		"sudo: no password was provided", "sudo: authentication failure"):
		return &SudoError{Kind: ErrSudoPassword, Msg: msg}
	case has("not in the sudoers file", "may not run sudo on", "is not allowed to execute"):
		return &SudoError{Kind: ErrSudoDenied, Msg: msg}
	case has("must have a tty", "terminal is required"):
		return &SudoError{Msg: "sudo on this server needs a terminal"}
	case has("sudo: not found", "sudo: command not found", "sudo: no such file", "not found: sudo", "unknown command: sudo"):
		return &SudoError{Msg: "sudo is not installed on this server"}
	}
	return err
}
