package sshclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"go-ssh/internal/config"
)

// testServer is a minimal SSH server: password auth, PTY + echo shell.
type testServer struct {
	addr    string
	port    int
	signer  ssh.Signer
	mu      sync.Mutex
	winSize [2]uint32 // cols, rows of last window-change
	// userKey is the public key accepted for "alice", if any.
	userKey ssh.PublicKey
}

func newTestServer(t *testing.T, password string) *testServer {
	t.Helper()
	return newTestServerWith(t, password, true)
}

// newTestServerWith can turn key login off, so the server does not offer it.
func newTestServerWith(t *testing.T, password string, pubkey bool) *testServer {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	s := &testServer{signer: signer}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if c.User() == "alice" && s.userKey != nil && bytes.Equal(key.Marshal(), s.userKey.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == "alice" && string(pw) == password {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	if !pubkey {
		cfg.PublicKeyCallback = nil
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s.addr, s.port = ln.Addr().String(), ln.Addr().(*net.TCPAddr).Port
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

func (s *testServer) handle(nc net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		nc.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		ch, creqs, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			for r := range creqs {
				switch r.Type {
				case "pty-req", "env":
					r.Reply(true, nil)
				case "shell":
					r.Reply(true, nil)
					go func() {
						io.WriteString(ch, "welcome\r\n")
						buf := make([]byte, 256)
						for {
							n, err := ch.Read(buf)
							if err != nil {
								return
							}
							if bytes.Contains(buf[:n], []byte("exit")) {
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{0}))
								ch.Close()
								return
							}
							ch.Write(buf[:n])
						}
					}()
				case "exec":
					var req struct{ Cmd string }
					ssh.Unmarshal(r.Payload, &req)
					r.Reply(true, nil)
					go runExec(ch, req.Cmd)
				case "window-change":
					var w struct{ Cols, Rows, W, H uint32 }
					ssh.Unmarshal(r.Payload, &w)
					s.mu.Lock()
					s.winSize = [2]uint32{w.Cols, w.Rows}
					s.mu.Unlock()
				default:
					r.Reply(false, nil)
				}
			}
		}()
	}
}

// runExec implements the test server's commands: "cat" echoes stdin,
// "fail" exits 3 with a message on stderr, "hang" waits for the client.
func runExec(ch ssh.Channel, cmd string) {
	status := uint32(0)
	switch cmd {
	case "cat":
		io.Copy(ch, ch)
	case "fail":
		io.WriteString(ch.Stderr(), "boom\n")
		status = 3
	case "hang":
		io.Copy(io.Discard, ch)
		buf := make([]byte, 1)
		for {
			if _, err := ch.Read(buf); err != nil {
				return
			}
		}
	}
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{status}))
	ch.Close()
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *syncBuf) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func params(s *testServer, pw string) Params {
	return Params{Host: "127.0.0.1", Port: s.port, User: "alice", Password: pw}
}

func TestFirstConnectAcceptAndShell(t *testing.T) {
	srv := newTestServer(t, "secret")
	var asked []HostKeyRequest
	c, err := Dial(context.Background(), params(srv, "secret"), func(r HostKeyRequest) bool {
		asked = append(asked, r)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(asked) != 1 || asked[0].Mismatch || !c.Accepted {
		t.Fatalf("asked=%+v accepted=%v", asked, c.Accepted)
	}
	if want := ssh.FingerprintSHA256(srv.signer.PublicKey()); c.HostKey.Fingerprint != want || asked[0].Info.SHA256 != want {
		t.Fatalf("fingerprint %q want %q", c.HostKey.Fingerprint, want)
	}
	if asked[0].Address != "127.0.0.1:"+strconv.Itoa(srv.port) {
		t.Errorf("address %q", asked[0].Address)
	}

	var out syncBuf
	sh, err := c.StartShell(80, 24, &out)
	if err != nil {
		t.Fatal(err)
	}
	sh.Write([]byte("hello"))
	waitFor(t, func() bool { return strings.Contains(out.String(), "welcome\r\nhello") })
	sh.Resize(100, 30)
	waitFor(t, func() bool { srv.mu.Lock(); defer srv.mu.Unlock(); return srv.winSize == [2]uint32{100, 30} })
	sh.Write([]byte("exit"))
	select {
	case <-sh.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("shell did not end")
	}
}

func TestReject(t *testing.T) {
	srv := newTestServer(t, "secret")
	_, err := Dial(context.Background(), params(srv, "secret"), func(HostKeyRequest) bool { return false })
	if !errors.Is(err, ErrHostKeyRejected) {
		t.Fatalf("err = %v", err)
	}
}

func TestPinnedMatchSkipsPrompt(t *testing.T) {
	srv := newTestServer(t, "secret")
	p := params(srv, "secret")
	p.Pinned = &config.HostKey{Key: string(ssh.MarshalAuthorizedKey(srv.signer.PublicKey()))}
	c, err := Dial(context.Background(), p, func(HostKeyRequest) bool {
		t.Error("verifier must not be called")
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Accepted {
		t.Error("Accepted should be false for pinned match")
	}
}

func TestPinnedMismatch(t *testing.T) {
	srv := newTestServer(t, "secret")
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	op, _ := ssh.NewPublicKey(other)
	p := params(srv, "secret")
	p.Pinned = &config.HostKey{Key: string(ssh.MarshalAuthorizedKey(op)), Fingerprint: ssh.FingerprintSHA256(op)}
	var got HostKeyRequest
	_, err := Dial(context.Background(), p, func(r HostKeyRequest) bool { got = r; return false })
	if !errors.Is(err, ErrHostKeyRejected) || !got.Mismatch || got.Pinned == nil {
		t.Fatalf("err=%v req=%+v", err, got)
	}
}

func TestWrongPassword(t *testing.T) {
	srv := newTestServer(t, "secret")
	_, err := Dial(context.Background(), params(srv, "nope"), func(HostKeyRequest) bool { return true })
	if err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("err = %v", err)
	}
}

func newUserSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestKeyLogin(t *testing.T) {
	srv := newTestServer(t, "secret")
	user := newUserSigner(t)
	srv.mu.Lock()
	srv.userKey = user.PublicKey()
	srv.mu.Unlock()

	p := params(srv, "")
	p.Signer = user
	c, err := Dial(context.Background(), p, func(HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	c.Close()

	if c.UsedPassword || !c.OffersPublicKey() {
		t.Errorf("UsedPassword=%v methods=%v", c.UsedPassword, c.AuthMethods)
	}

	// Another key without a password is refused, nothing else is tried.
	p = params(srv, "")
	p.Signer = newUserSigner(t)
	_, err = Dial(context.Background(), p, func(HostKeyRequest) bool { return true })
	if err == nil || !strings.Contains(err.Error(), "did not accept the key") {
		t.Fatalf("err = %v", err)
	}
}

func TestKeyFirstWithPasswordFallback(t *testing.T) {
	srv := newTestServer(t, "secret")
	user := newUserSigner(t)
	srv.mu.Lock()
	srv.userKey = user.PublicKey()
	srv.mu.Unlock()
	accept := func(HostKeyRequest) bool { return true }

	// The accepted key wins; the password is not needed.
	p := params(srv, "secret")
	p.Signer = user
	c, err := Dial(context.Background(), p, accept)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if c.UsedPassword {
		t.Error("key login must not use the password")
	}

	// A refused key falls back to the password.
	p.Signer = newUserSigner(t)
	c, err = Dial(context.Background(), p, accept)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if !c.UsedPassword {
		t.Error("UsedPassword should be set after the fallback")
	}

	// Both wrong.
	p.Password = "nope"
	_, err = Dial(context.Background(), p, accept)
	if err == nil || !strings.Contains(err.Error(), "neither the key nor the password") {
		t.Fatalf("err = %v", err)
	}
}

func TestAuthMethods(t *testing.T) {
	srv := newTestServer(t, "secret")
	c, err := Dial(context.Background(), params(srv, "secret"), func(HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if !c.UsedPassword || !c.OffersPublicKey() {
		t.Errorf("UsedPassword=%v methods=%v", c.UsedPassword, c.AuthMethods)
	}

	// A server without key login does not offer it.
	srv = newTestServerWith(t, "secret", false)
	c, err = Dial(context.Background(), params(srv, "secret"), func(HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if c.OffersPublicKey() || !slices.Contains(c.AuthMethods, "password") {
		t.Errorf("methods = %v", c.AuthMethods)
	}
}

func TestExec(t *testing.T) {
	srv := newTestServer(t, "secret")
	c, err := Dial(context.Background(), params(srv, "secret"), func(HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var out bytes.Buffer
	if err := c.Exec(context.Background(), "cat", strings.NewReader("ping"), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "ping" {
		t.Errorf("out = %q", out.String())
	}

	err = c.Exec(context.Background(), "fail", nil, io.Discard)
	var exitErr *ssh.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitStatus() != 3 || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Exec(ctx, "hang", nil, io.Discard) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Exec did not return after cancel")
	}
}
