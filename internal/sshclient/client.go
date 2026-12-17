// Package sshclient establishes password- or key-authenticated SSH connections,
// delegating host key decisions to the caller, and runs an interactive shell.
package sshclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"go-ssh/internal/config"
	"go-ssh/internal/hostkey"
)

// ErrHostKeyRejected is returned when the user rejects the host key.
var ErrHostKeyRejected = errors.New("host key rejected")

// AuthError is returned when the server refused the login.
type AuthError struct{ msg string }

func (e *AuthError) Error() string { return "authentication failed: " + e.msg }

// Params describes the connection to make.
type Params struct {
	Host     string
	Port     int
	User     string
	Password string
	// Signer logs in with a private key when set. With a Password as well,
	// the key is tried first and the password is the fallback.
	Signer ssh.Signer
	// Pinned is the stored host key, or nil if none is known.
	Pinned *config.HostKey
	// Crypto restricts the algorithms offered to the server; nil means
	// the defaults of x/crypto.
	Crypto *config.CryptoSettings
}

// HostKeyRequest is handed to the verifier when the key needs a decision.
type HostKeyRequest struct {
	Address string
	Info    hostkey.Info
	// Pinned is the previously stored key when it no longer matches.
	Pinned   *config.HostKey
	Mismatch bool
}

// Verifier blocks until the user accepted (true) or rejected the key.
type Verifier func(HostKeyRequest) bool

// Client is an authenticated connection.
type Client struct {
	ssh     *ssh.Client
	net     *watchedConn
	HostKey config.HostKey
	// Accepted reports whether the key was confirmed interactively during
	// this connect (new or replaced), as opposed to matching the pin.
	Accepted bool
	// AuthMethods are the login methods the server offered, e.g.
	// ["publickey", "password"].
	AuthMethods []string
	// UsedPassword reports that the password (or keyboard-interactive with
	// the password) was used to log in, also after a refused key.
	UsedPassword bool
	// Algorithms are the algorithms agreed with the server.
	Algorithms ssh.NegotiatedAlgorithms
}

// OffersPublicKey reports whether the server allows key login.
func (c *Client) OffersPublicKey() bool { return slices.Contains(c.AuthMethods, "publickey") }

// DialTimeout bounds the TCP connect.
var DialTimeout = 10 * time.Second

// Dial connects and authenticates. verify is only called when the host key
// is not pinned or does not match the pinned key.
func Dial(ctx context.Context, p Params, verify Verifier) (*Client, error) {
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	c := &Client{}

	var pinnedKey ssh.PublicKey
	pinnedType := ""
	if p.Pinned != nil && p.Pinned.Key != "" {
		k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(p.Pinned.Key))
		if err != nil {
			return nil, fmt.Errorf("stored host key is invalid: %w", err)
		}
		pinnedKey, pinnedType = k, k.Type()
	}

	var auth []ssh.AuthMethod
	if p.Signer != nil {
		auth = append(auth, ssh.PublicKeys(p.Signer))
	}
	if p.Signer == nil || p.Password != "" {
		// The callbacks only run when the server asks for this method, so
		// they also tell whether the password was used.
		auth = append(auth,
			ssh.PasswordCallback(func() (string, error) {
				c.UsedPassword = true
				return p.Password, nil
			}),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
				c.UsedPassword = true
				answers := make([]string, len(questions))
				for i := range questions {
					if !echos[i] {
						answers[i] = p.Password
					}
				}
				return answers, nil
			}),
		)
	}

	cfg := &ssh.ClientConfig{
		User: p.User,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			info := hostkey.Describe(key)
			c.HostKey = config.HostKey{Type: info.Type, Fingerprint: info.SHA256, Key: info.Authorized}
			if pinnedKey != nil && bytes.Equal(pinnedKey.Marshal(), key.Marshal()) {
				return nil
			}
			req := HostKeyRequest{Address: config.Address(p.Host, p.Port), Info: info}
			if pinnedKey != nil {
				req.Pinned = p.Pinned
				req.Mismatch = true
			}
			if !verify(req) {
				return ErrHostKeyRejected
			}
			c.Accepted = true
			return nil
		},
		// Called after each attempt, the first time right after "none", which
		// the server answers with the methods it allows. Returning nil keeps
		// the normal choice from Auth.
		AuthCallback: func(ac *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
			if c.AuthMethods == nil {
				c.AuthMethods = slices.Clone(ac.AllowedMethods)
			}
			return nil, nil
		},
		// No overall timeout: the user may take a moment to verify the key.
	}
	if err := apply(cfg, p.Crypto, pinnedType); err != nil {
		return nil, err
	}

	d := net.Dialer{Timeout: DialTimeout}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	conn := &watchedConn{Conn: nc}
	c.net = conn
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		if errors.Is(err, ErrHostKeyRejected) {
			return nil, ErrHostKeyRejected
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, friendly(err, p.Signer != nil, p.Password != "")
	}
	if m, ok := sc.(ssh.AlgorithmsConnMetadata); ok {
		c.Algorithms = m.Algorithms()
	}
	c.ssh = ssh.NewClient(sc, chans, reqs)
	return c, nil
}

func friendly(err error, withKey, withPassword bool) error {
	var ne *ssh.AlgorithmNegotiationError
	if errors.As(err, &ne) {
		if ae := algorithmError(ne); ae != nil {
			return ae
		}
	}
	var se *ssh.ServerAuthError
	if errors.As(err, &se) || strings.Contains(err.Error(), "unable to authenticate") {
		if withKey && withPassword {
			return &AuthError{"the server accepted neither the key nor the password"}
		}
		if withKey {
			return &AuthError{"the server did not accept the key for this user"}
		}
		return &AuthError{"wrong username or password"}
	}
	return err
}

// Close terminates the connection.
func (c *Client) Close() error { return c.ssh.Close() }

// Wait blocks until the connection is closed, by Close or by the network,
// and returns why.
func (c *Client) Wait() error { return c.ssh.Wait() }

// Ping asks the server for a sign of life and blocks until it answers or the
// connection ends. Servers refuse the request, which is an answer too.
func (c *Client) Ping() error {
	_, _, err := c.ssh.SendRequest("keepalive@openssh.com", true, nil)
	return err
}

// LastRead returns when the server sent anything last.
func (c *Client) LastRead() time.Time { return time.Unix(0, c.net.last.Load()) }

// watchedConn notes when data arrives.
type watchedConn struct {
	net.Conn
	last atomic.Int64 // Unix nanoseconds
}

func (w *watchedConn) Read(p []byte) (int, error) {
	n, err := w.Conn.Read(p)
	if n > 0 {
		w.last.Store(time.Now().UnixNano())
	}
	return n, err
}

// execStderrMax bounds the stderr kept for Exec's error message.
const execStderrMax = 4096

// Exec runs cmd in a new session on the existing connection, without a PTY,
// so nothing shows up in the interactive shell. stdin (may be nil) is sent
// to the command, its output is copied to stdout. Cancelling ctx closes the
// session. A failing command's error carries the start of its stderr.
func (c *Client) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	sess, err := c.ssh.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	var stderr limitedBuffer
	sess.Stdin = stdin
	sess.Stdout = stdout
	sess.Stderr = &stderr
	stop := context.AfterFunc(ctx, func() { sess.Close() })
	defer stop()
	err = sess.Run(cmd)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if msg := strings.TrimSpace(stderr.b.String()); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// limitedBuffer keeps the first execStderrMax bytes written to it.
type limitedBuffer struct{ b bytes.Buffer }

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := execStderrMax - l.b.Len(); room > 0 {
		l.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// sftpOptions are used for every SFTP client.
var sftpOptions = []sftp.ClientOption{sftp.UseConcurrentWrites(true)}

// SFTP opens an SFTP session on the existing connection. It fails when the
// server has no sftp subsystem.
func (c *Client) SFTP() (*sftp.Client, error) {
	return sftp.NewClient(c.ssh, sftpOptions...)
}

// SFTPPipe starts an SFTP client talking to an SFTP server whose output is
// r and whose input is w, such as an sftp-server started by StartPipe.
func SFTPPipe(r io.Reader, w io.WriteCloser) (*sftp.Client, error) {
	return sftp.NewClientPipe(r, w, sftpOptions...)
}

// Pipe is a long-running command without a PTY: its stdin and stdout are
// a byte stream, for a protocol such as SFTP.
type Pipe struct {
	session *ssh.Session
	Stdin   io.WriteCloser
	Stdout  io.Reader
	stderr  limitedBuffer
	done    chan struct{}
	err     error
	once    sync.Once
}

// StartPipe runs cmd in a new session and returns its streams.
func (c *Client) StartPipe(cmd string) (*Pipe, error) {
	sess, err := c.ssh.NewSession()
	if err != nil {
		return nil, err
	}
	p := &Pipe{session: sess, done: make(chan struct{})}
	sess.Stderr = &p.stderr
	if p.Stdin, err = sess.StdinPipe(); err == nil {
		p.Stdout, err = sess.StdoutPipe()
	}
	if err == nil {
		err = sess.Start(cmd)
	}
	if err != nil {
		sess.Close()
		return nil, err
	}
	go func() {
		err := sess.Wait()
		if msg := strings.TrimSpace(p.stderr.b.String()); err != nil && msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
		p.err = err
		close(p.done)
	}()
	return p, nil
}

// Done is closed when the command has ended.
func (p *Pipe) Done() <-chan struct{} { return p.done }

// Err returns how the command ended once Done is closed; a failure carries
// the start of its stderr.
func (p *Pipe) Err() error { return p.err }

// Close ends the session.
func (p *Pipe) Close() error {
	var err error
	p.once.Do(func() { err = p.session.Close() })
	return err
}

// Shell is an interactive remote shell with a PTY.
type Shell struct {
	session *ssh.Session
	stdin   io.WriteCloser
	done    chan struct{}
	err     error
	once    sync.Once

	wmu        sync.Mutex // one Write at a time, so input is not mixed
	smu        sync.Mutex
	cols, rows int
}

// StartShell opens a PTY session of the given size, copying all remote
// output to out.
func (c *Client) StartShell(cols, rows int, out io.Writer) (*Shell, error) {
	sess, err := c.ssh.NewSession()
	if err != nil {
		return nil, err
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 38400,
		ssh.TTY_OP_OSPEED: 38400,
	}
	_ = sess.Setenv("LANG", "en_US.UTF-8") // commonly accepted; ignore refusal
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		sess.Close()
		return nil, fmt.Errorf("request pty: %w", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	sess.Stdout = out
	sess.Stderr = out
	if err := sess.Shell(); err != nil {
		sess.Close()
		return nil, fmt.Errorf("start shell: %w", err)
	}
	s := &Shell{session: sess, stdin: stdin, done: make(chan struct{}), cols: cols, rows: rows}
	go func() {
		s.err = sess.Wait()
		close(s.done)
	}()
	return s, nil
}

// Write sends input to the remote shell. It is safe for concurrent use.
func (s *Shell) Write(p []byte) (int, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.stdin.Write(p)
}

// Resize informs the server about a new terminal size.
func (s *Shell) Resize(cols, rows int) error {
	s.smu.Lock()
	s.cols, s.rows = cols, rows
	s.smu.Unlock()
	return s.session.WindowChange(rows, cols)
}

// Size returns the terminal size the server was told last.
func (s *Shell) Size() (cols, rows int) {
	s.smu.Lock()
	defer s.smu.Unlock()
	return s.cols, s.rows
}

// Done is closed when the remote shell exits.
func (s *Shell) Done() <-chan struct{} { return s.done }

// Err returns the exit error once Done is closed.
func (s *Shell) Err() error { return s.err }

// Close ends the session.
func (s *Shell) Close() error {
	var err error
	s.once.Do(func() { err = s.session.Close() })
	return err
}
