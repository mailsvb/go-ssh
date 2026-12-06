package sshclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"go-ssh/internal/config"
	"go-ssh/internal/sshclient/sshtest"
)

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

func newTestServer(t *testing.T, password string) *sshtest.Server {
	return sshtest.New(t, password)
}

func params(s *sshtest.Server, pw string) Params {
	return Params{Host: "127.0.0.1", Port: s.Port, User: sshtest.User, Password: pw}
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
	if want := ssh.FingerprintSHA256(srv.Signer.PublicKey()); c.HostKey.Fingerprint != want || asked[0].Info.SHA256 != want {
		t.Fatalf("fingerprint %q want %q", c.HostKey.Fingerprint, want)
	}
	if asked[0].Address != "127.0.0.1:"+strconv.Itoa(srv.Port) {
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
	waitFor(t, func() bool { return srv.WinSize() == [2]uint32{100, 30} })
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
	p.Pinned = &config.HostKey{Key: string(ssh.MarshalAuthorizedKey(srv.Signer.PublicKey()))}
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
	srv.SetUserKey(user.PublicKey())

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
	srv.SetUserKey(user.PublicKey())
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
	srv = sshtest.NewWith(t, sshtest.Options{Password: "secret", NoPublicKey: true})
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

func TestPipeAndWait(t *testing.T) {
	srv := newTestServer(t, "secret")
	c, err := Dial(context.Background(), params(srv, "secret"), func(HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	p, err := c.StartPipe("cat")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(p.Stdin, "ping")
	buf := make([]byte, 4)
	if _, err := io.ReadFull(p.Stdout, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("read %q, %v", buf, err)
	}
	p.Stdin.Close()
	select {
	case <-p.Done():
		if p.Err() != nil {
			t.Errorf("err = %v", p.Err())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pipe did not end")
	}

	p, err = c.StartPipe("fail")
	if err != nil {
		t.Fatal(err)
	}
	<-p.Done()
	if err := p.Err(); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}

	waited := make(chan error, 1)
	go func() { waited <- c.Wait() }()
	srv.DropAll()
	select {
	case <-waited:
	case <-time.After(3 * time.Second):
		t.Fatal("Wait did not return after the connection dropped")
	}
}
