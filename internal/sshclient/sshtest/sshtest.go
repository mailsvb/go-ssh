// Package sshtest is a small in-process SSH server for tests: password and
// key login for "alice", a PTY echo shell, exec commands and, optionally,
// an SFTP subsystem on the local file system.
package sshtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"

	"github.com/creack/pty"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// User is the only account the server knows.
const User = "alice"

// Options configure a Server.
type Options struct {
	Password string
	// NoPublicKey stops the server from offering key login.
	NoPublicKey bool
	// SFTP serves the "sftp" subsystem on the local file system.
	SFTP bool
	// LocalShell runs exec commands other than the built-in ones (cat, fail,
	// hang) with the local /bin/sh -c, with Env added to the environment.
	LocalShell bool
	Env        []string
	// Shell is a program and its arguments to run on a terminal as the
	// interactive shell, instead of the one that echoes its input.
	Shell []string
	// MaxSessions refuses session channels beyond this many open at once
	// per connection (0: no limit), like OpenSSH's MaxSessions.
	MaxSessions int
	// KeyExchanges, Ciphers and MACs restrict what the server accepts;
	// empty means the x/crypto defaults.
	KeyExchanges, Ciphers, MACs []string
	// HostKeys replace the generated ed25519 host key; the first one is
	// Server.Signer.
	HostKeys []ssh.Signer
}

// Server is a running test server; it stops when the test ends.
type Server struct {
	Addr   string
	Port   int
	Signer ssh.Signer
	opts   Options

	mu      sync.Mutex
	winSize [2]uint32 // cols, rows of the last window-change
	userKey ssh.PublicKey
	peak    int // most session channels open at once on one connection
	refused int // session channels refused because of MaxSessions
	conns   []*ssh.ServerConn
	logins  int  // password logins tried
	mute    bool // see Mute
}

// New starts a server with password and key login.
func New(t testing.TB, password string) *Server {
	return NewWith(t, Options{Password: password})
}

// NewWith starts a server with the given options.
func NewWith(t testing.TB, o Options) *Server {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	hostKeys := []ssh.Signer{signer}
	if len(o.HostKeys) > 0 {
		hostKeys = o.HostKeys
	}
	s := &Server{Signer: hostKeys[0], opts: o}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if c.User() == User && s.userKey != nil && bytes.Equal(key.Marshal(), s.userKey.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.logins++
			if c.User() == User && string(pw) == s.opts.Password {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	if o.NoPublicKey {
		cfg.PublicKeyCallback = nil
	}
	cfg.KeyExchanges, cfg.Ciphers, cfg.MACs = o.KeyExchanges, o.Ciphers, o.MACs
	for _, k := range hostKeys {
		cfg.AddHostKey(k)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close(); s.DropAll() })
	s.Addr, s.Port = ln.Addr().String(), ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handle(nc, cfg)
		}
	}()
	return s
}

// SetUserKey sets the public key accepted for User.
func (s *Server) SetUserKey(k ssh.PublicKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userKey = k
}

// SetPassword changes the password accepted for User.
func (s *Server) SetPassword(pw string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.Password = pw
}

// Logins returns how many password logins were tried.
func (s *Server) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

// Open returns how many connections are open.
func (s *Server) Open() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// Mute stops the server from answering keepalives, like one that is gone
// without closing its connections.
func (s *Server) Mute() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mute = true
}

func (s *Server) answer(reqs <-chan *ssh.Request) {
	for r := range reqs {
		s.mu.Lock()
		mute := s.mute
		s.mu.Unlock()
		if r.WantReply && !mute {
			r.Reply(false, nil)
		}
	}
}

// WinSize returns the cols and rows of the last window-change.
func (s *Server) WinSize() [2]uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.winSize
}

// Peak returns the most session channels that were open at once on one
// connection.
func (s *Server) Peak() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peak
}

// Refused returns how many session channels MaxSessions refused.
func (s *Server) Refused() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

// DropAll closes every client connection, like a lost network.
func (s *Server) DropAll() {
	s.mu.Lock()
	conns := s.conns
	s.conns = nil
	s.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
}

func (s *Server) handle(nc net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		nc.Close()
		return
	}
	s.mu.Lock()
	s.conns = append(s.conns, sc)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.conns = slices.DeleteFunc(s.conns, func(c *ssh.ServerConn) bool { return c == sc })
	}()
	go s.answer(reqs)
	var open int // session channels open on this connection; guarded by s.mu
	for nch := range chans {
		if nch.ChannelType() != "session" {
			nch.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		s.mu.Lock()
		if s.opts.MaxSessions > 0 && open >= s.opts.MaxSessions {
			s.refused++
			s.mu.Unlock()
			nch.Reject(ssh.Prohibited, "open failed")
			continue
		}
		open++
		s.peak = max(s.peak, open)
		s.mu.Unlock()
		ch, creqs, err := nch.Accept()
		if err != nil {
			s.mu.Lock()
			open--
			s.mu.Unlock()
			continue
		}
		// A session counts as open until its command has ended: the client
		// sees the end only after that, so a new session it opens next is
		// never counted next to the old one.
		done := sync.OnceFunc(func() {
			s.mu.Lock()
			open--
			s.mu.Unlock()
		})
		go func() {
			s.serve(sc, ch, creqs, done)
			done()
		}()
	}
}

// serve answers the requests of one session channel until it closes.
func (s *Server) serve(sc *ssh.ServerConn, ch ssh.Channel, creqs <-chan *ssh.Request, ended func()) {
	size := &pty.Winsize{Cols: 80, Rows: 24}
	var tty *os.File // terminal of Options.Shell
	for r := range creqs {
		switch r.Type {
		case "env":
			r.Reply(true, nil)
		case "pty-req":
			var p struct {
				Term             string
				Cols, Rows, W, H uint32
				Modes            string
			}
			if ssh.Unmarshal(r.Payload, &p) == nil {
				size.Cols, size.Rows = uint16(p.Cols), uint16(p.Rows)
			}
			r.Reply(true, nil)
		case "shell":
			if len(s.opts.Shell) == 0 {
				r.Reply(true, nil)
				go echoShell(ch, sc)
				continue
			}
			c := exec.Command(s.opts.Shell[0], s.opts.Shell[1:]...)
			c.Env = append(append(c.Environ(), "TERM=xterm-256color"), s.opts.Env...)
			f, err := pty.StartWithSize(c, size)
			if err != nil {
				io.WriteString(ch.Stderr(), err.Error())
				r.Reply(false, nil)
				continue
			}
			tty = f
			r.Reply(true, nil)
			go ptyShell(ch, c, f)
		case "exec":
			var req struct{ Cmd string }
			ssh.Unmarshal(r.Payload, &req)
			r.Reply(true, nil)
			go s.runExec(ch, req.Cmd, ended)
		case "subsystem":
			var req struct{ Name string }
			ssh.Unmarshal(r.Payload, &req)
			if req.Name != "sftp" || !s.opts.SFTP {
				r.Reply(false, nil)
				continue
			}
			r.Reply(true, nil)
			go func() {
				srv, err := sftp.NewServer(ch)
				if err == nil {
					srv.Serve()
					srv.Close()
				}
				ch.Close()
			}()
		case "window-change":
			var w struct{ Cols, Rows, W, H uint32 }
			ssh.Unmarshal(r.Payload, &w)
			s.mu.Lock()
			s.winSize = [2]uint32{w.Cols, w.Rows}
			s.mu.Unlock()
			if tty != nil {
				pty.Setsize(tty, &pty.Winsize{Cols: uint16(w.Cols), Rows: uint16(w.Rows)})
			}
		default:
			r.Reply(false, nil)
		}
	}
}

// ptyShell connects ch to the terminal f of the shell c until either ends.
func ptyShell(ch ssh.Channel, c *exec.Cmd, f *os.File) {
	go func() {
		io.Copy(f, ch) // ends when the client closes the channel
		c.Process.Kill()
	}()
	io.Copy(ch, f)
	c.Wait()
	f.Close()
	exitStatus(ch, uint32(max(c.ProcessState.ExitCode(), 0)))
	ch.Close()
}

// echoShell greets, echoes input and exits on "exit". It also ends in other
// ways: "vanish" closes the session without an exit status, "killed" reports
// a signal, and "quit" closes the whole connection, as some routers do.
func echoShell(ch ssh.Channel, sc *ssh.ServerConn) {
	io.WriteString(ch, "welcome\r\n")
	buf := make([]byte, 256)
	for {
		n, err := ch.Read(buf)
		if err != nil {
			return
		}
		if bytes.Contains(buf[:n], []byte("exit")) {
			exitStatus(ch, 0)
			ch.Close()
			return
		}
		if bytes.Contains(buf[:n], []byte("vanish")) {
			ch.Close()
			return
		}
		if bytes.Contains(buf[:n], []byte("killed")) {
			ch.SendRequest("exit-signal", false, ssh.Marshal(struct {
				Signal string
				Core   bool
				Msg    string
				Lang   string
			}{Signal: "KILL"}))
			ch.Close()
			return
		}
		if bytes.Contains(buf[:n], []byte("quit")) {
			sc.Close()
			return
		}
		ch.Write(buf[:n])
	}
}

func exitStatus(ch ssh.Channel, status uint32) {
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{status}))
}

// runExec implements the built-in commands: "cat" echoes stdin, "fail"
// exits 3 with a message on stderr, "hang" waits for the client. Anything
// else runs with the local /bin/sh when LocalShell is set.
func (s *Server) runExec(ch ssh.Channel, cmd string, ended func()) {
	status := uint32(0)
	switch {
	case cmd == "cat":
		io.Copy(ch, ch)
	case cmd == "fail":
		io.WriteString(ch.Stderr(), "boom\n")
		status = 3
	case cmd == "hang":
		buf := make([]byte, 1)
		for {
			if _, err := ch.Read(buf); err != nil {
				return
			}
		}
	case s.opts.LocalShell:
		c := exec.Command("/bin/sh", "-c", cmd)
		c.Env = append(c.Environ(), s.opts.Env...)
		c.Stdin, c.Stdout, c.Stderr = ch, ch, ch.Stderr()
		// Once the client closes the channel, stdin ends and output fails,
		// which ends the command.
		err := c.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			status = uint32(ee.ExitCode())
		} else if err != nil {
			status = 127
		}
	default:
		io.WriteString(ch.Stderr(), "unknown command\n")
		status = 127
	}
	ended()
	exitStatus(ch, status)
	ch.Close()
}
