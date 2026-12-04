//go:build !windows

package ui

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"go-ssh/internal/keylogin"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/sshkey"
)

// shellServer is an SSH server for user "alice" with password "secret" and
// the keys in home/.ssh/authorized_keys. Commands run with the local
// /bin/sh and HOME=home, like on a real server.
func shellServer(t *testing.T, home string) (port int, hostKey ssh.PublicKey) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == "alice" && string(pw) == "secret" {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			f, err := os.Open(filepath.Join(home, ".ssh", "authorized_keys"))
			if err != nil {
				return nil, err
			}
			defer f.Close()
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				k, _, _, _, err := ssh.ParseAuthorizedKey(sc.Bytes())
				if err == nil && c.User() == "alice" && bytes.Equal(k.Marshal(), key.Marshal()) {
					return nil, nil
				}
			}
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go serveShell(nc, cfg, home)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, signer.PublicKey()
}

func serveShell(nc net.Conn, cfg *ssh.ServerConfig, home string) {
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
				if r.Type != "exec" {
					r.Reply(false, nil)
					continue
				}
				var req struct{ Cmd string }
				ssh.Unmarshal(r.Payload, &req)
				r.Reply(true, nil)
				go func() {
					c := exec.Command("/bin/sh", "-c", req.Cmd)
					c.Env = append(os.Environ(), "HOME="+home)
					c.Stdin, c.Stdout, c.Stderr = ch, ch, ch.Stderr()
					status := uint32(0)
					if err := c.Run(); err != nil {
						status = 1
					}
					ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{status}))
					ch.Close()
				}()
			}
		}()
	}
}

func TestSetupKeyLoginEndToEnd(t *testing.T) {
	home := t.TempDir()
	port, hostKey := shellServer(t, home)
	ctx := context.Background()
	accept := func(sshclient.HostKeyRequest) bool { return true }
	p := sshclient.Params{Host: "127.0.0.1", Port: port, User: "alice", Password: "secret"}

	c, err := sshclient.Dial(ctx, p, accept)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.UsedPassword || !c.OffersPublicKey() {
		t.Fatalf("UsedPassword=%v methods=%v", c.UsedPassword, c.AuthMethods)
	}
	if err := keylogin.Probe(ctx, c); err != nil {
		t.Fatalf("probe: %v", err)
	}

	l := loginInfo{host: "127.0.0.1", port: port, user: "alice", password: "secret"}
	priv, line, err := installKey(ctx, c, l, c.HostKey, "go-ssh@test 2026-12-03")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if string(data) != line+"\n" {
		t.Fatalf("authorized_keys = %q", data)
	}
	if c.HostKey.Key != strings.TrimSpace(string(ssh.MarshalAuthorizedKey(hostKey))) {
		t.Fatalf("host key %q", c.HostKey.Key)
	}

	// The stored private key logs in on its own, and is preferred over the
	// password when both are known.
	k, err := sshkey.ParseText(string(priv))
	if err != nil {
		t.Fatal(err)
	}
	signer, _, err := k.Decode("")
	if err != nil {
		t.Fatal(err)
	}
	p.Signer = signer
	hk := c.HostKey
	p.Pinned = &hk
	c2, err := sshclient.Dial(ctx, p, func(sshclient.HostKeyRequest) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	c2.Close()
	if c2.UsedPassword {
		t.Error("key login fell back to the password")
	}
}
