package sshclient

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"go-ssh/internal/config"
	"go-ssh/internal/sshclient/sshtest"
)

// offeredByDefault returns the name-lists of the KEXINIT that a client
// with no algorithm settings sends.
func offeredByDefault(t *testing.T) (kex, hostKeys, ciphers, macs []string) {
	t.Helper()
	cli, srv := net.Pipe()
	defer srv.Close()
	go func() {
		cfg := &ssh.ClientConfig{User: "x", HostKeyCallback: ssh.InsecureIgnoreHostKey()}
		ssh.NewClientConn(cli, "pipe", cfg)
		cli.Close()
	}()
	r := bufio.NewReader(srv)
	if _, err := r.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	go srv.Write([]byte("SSH-2.0-test\r\n"))
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		t.Fatal(err)
	}
	pkt := make([]byte, n)
	if _, err := io.ReadFull(r, pkt); err != nil {
		t.Fatal(err)
	}
	payload := pkt[1 : len(pkt)-int(pkt[0])]
	if payload[0] != 20 {
		t.Fatalf("not a KEXINIT: %d", payload[0])
	}
	b := payload[17:]
	next := func() []string {
		l := binary.BigEndian.Uint32(b)
		s := string(b[4 : 4+l])
		b = b[4+l:]
		return strings.Split(s, ",")
	}
	kex, hostKeys, ciphers, _, macs = next(), next(), next(), next(), next()
	return
}

func TestDefaultsMatchLibrary(t *testing.T) {
	kex, hostKeys, ciphers, macs := offeredByDefault(t)
	kex = slices.DeleteFunc(kex, func(n string) bool { _, alias := aliases[n]; return pseudo(n) || alias })
	hostKeys = slices.DeleteFunc(hostKeys, isCert)
	d := Defaults()
	for _, tc := range []struct {
		c    Category
		wire []string
	}{{KeyExchange, kex}, {HostKey, hostKeys}, {Cipher, ciphers}, {MAC, macs}} {
		if got, want := ordered(tc.c, Get(d, tc.c)), ordered(tc.c, tc.wire); !slices.Equal(got, want) {
			t.Errorf("%s: Defaults = %q, library offers %q", tc.c.Title(), got, want)
		}
		if len(ordered(tc.c, tc.wire)) != len(tc.wire) {
			t.Errorf("%s: library offers names missing from the catalog: %q", tc.c.Title(), tc.wire)
		}
	}
}

func TestCatalog(t *testing.T) {
	for _, a := range Catalog(HostKey) {
		if isCert(a.Name) {
			t.Errorf("certificate algorithm %s listed", a.Name)
		}
	}
	if !slices.Contains(certs[ssh.KeyAlgoED25519], ssh.CertAlgoED25519v01) {
		t.Errorf("ed25519 certs = %q", certs[ssh.KeyAlgoED25519])
	}
	legacy := func(c Category, n string) bool {
		a, ok := find(c, n)
		return ok && a.Legacy
	}
	if !legacy(Cipher, ssh.InsecureCipherAES128CBC) || !legacy(HostKey, ssh.KeyAlgoRSA) || legacy(Cipher, ssh.CipherAES256GCM) {
		t.Error("legacy flags are wrong")
	}
	if Catalog(KeyExchange)[0].Name != ssh.KeyExchangeMLKEM768X25519 || Catalog(KeyExchange)[0].Tag != "post-quantum" {
		t.Errorf("first kex = %+v", Catalog(KeyExchange)[0])
	}
}

func TestModernNegotiates(t *testing.T) {
	srv := newTestServer(t, "secret")
	p := params(srv, "secret")
	p.Crypto = Modern()
	c, err := Dial(context.Background(), p, func(HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Algorithms.KeyExchange != ssh.KeyExchangeMLKEM768X25519 {
		t.Errorf("kex = %s", c.Algorithms.KeyExchange)
	}
	if c.Algorithms.Write.Cipher != ssh.CipherChaCha20Poly1305 || c.Algorithms.HostKey != ssh.KeyAlgoED25519 {
		t.Errorf("algorithms = %+v", c.Algorithms)
	}
}

func TestDisabledCipherIsReported(t *testing.T) {
	srv := sshtest.NewWith(t, sshtest.Options{Password: "secret", Ciphers: []string{ssh.CipherAES128CTR}})
	p := params(srv, "secret")
	p.Crypto = Modern()
	_, err := Dial(context.Background(), p, func(HostKeyRequest) bool { return true })
	var ae *AlgorithmError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v", err)
	}
	if ae.Category != Cipher || len(ae.Disabled) != 1 || ae.Disabled[0].Name != ssh.CipherAES128CTR {
		t.Fatalf("%+v", ae)
	}
	if msg := err.Error(); !strings.Contains(msg, "No common cipher") || !strings.Contains(msg, "aes128-ctr, which your encryption settings do not allow") {
		t.Errorf("message = %q", msg)
	}
}

func TestLegacyOptIn(t *testing.T) {
	srv := sshtest.NewWith(t, sshtest.Options{Password: "secret", Ciphers: []string{ssh.InsecureCipherAES128CBC}})
	p := params(srv, "secret")
	_, err := Dial(context.Background(), p, func(HostKeyRequest) bool { return true })
	if err == nil || !strings.Contains(err.Error(), "aes128-cbc (legacy, insecure)") {
		t.Fatalf("with defaults: err = %v", err)
	}

	s := Defaults()
	s.Ciphers = append(s.Ciphers, ssh.InsecureCipherAES128CBC)
	p.Crypto = s
	c, err := Dial(context.Background(), p, func(HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Algorithms.Write.Cipher != ssh.InsecureCipherAES128CBC {
		t.Errorf("cipher = %s", c.Algorithms.Write.Cipher)
	}
}

func hostSigners(t *testing.T) (ed, ec ssh.Signer) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	ed, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ek, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ec, err = ssh.NewSignerFromKey(ek)
	if err != nil {
		t.Fatal(err)
	}
	return ed, ec
}

func TestPinnedHostKeyTypeIsPreferred(t *testing.T) {
	ed, ec := hostSigners(t)
	srv := sshtest.NewWith(t, sshtest.Options{Password: "secret", HostKeys: []ssh.Signer{ed, ec}})
	p := params(srv, "secret")
	p.Crypto = Modern() // prefers ssh-ed25519
	p.Pinned = &config.HostKey{Key: string(ssh.MarshalAuthorizedKey(ec.PublicKey()))}
	c, err := Dial(context.Background(), p, func(HostKeyRequest) bool {
		t.Error("verifier must not be called for the pinned key")
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Algorithms.HostKey != ssh.KeyAlgoECDSA256 {
		t.Errorf("host key = %s", c.Algorithms.HostKey)
	}
}

func TestPinnedHostKeyTypeDisabled(t *testing.T) {
	srv := newTestServer(t, "secret") // ed25519 host key
	p := params(srv, "secret")
	p.Pinned = &config.HostKey{Key: string(ssh.MarshalAuthorizedKey(srv.Signer.PublicKey()))}
	s := Modern()
	s.HostKeys = []string{ssh.KeyAlgoECDSA256}
	p.Crypto = s
	_, err := Dial(context.Background(), p, func(HostKeyRequest) bool { return true })
	var ae *AlgorithmError
	if !errors.As(err, &ae) || ae.Pinned != ssh.KeyAlgoED25519 {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "saved host key of this server is ssh-ed25519") {
		t.Errorf("message = %q", err)
	}
}

func TestEmptyCategoryRefused(t *testing.T) {
	srv := newTestServer(t, "secret")
	p := params(srv, "secret")
	s := Modern()
	s.MACs = []string{"no-such-mac"}
	p.Crypto = s
	if _, err := Dial(context.Background(), p, func(HostKeyRequest) bool { return true }); err == nil || !strings.Contains(err.Error(), "allow no MAC") {
		t.Fatalf("err = %v", err)
	}
}

func TestUnsupportedServerAlgorithm(t *testing.T) {
	ne := &ssh.AlgorithmNegotiationError{
		What:                "key exchange",
		SupportedAlgorithms: []string{ssh.KeyExchangeCurve25519, "curve25519-sha256@libssh.org", "ext-info-c"},
		RequestedAlgorithms: []string{"sntrup761x25519-sha512", "kex-strict-s-v00@openssh.com"},
	}
	err := friendly(ne, false, true)
	want := "No common key exchange algorithm with the server: it offers sntrup761x25519-sha512, which go-ssh does not support."
	if err.Error() != want {
		t.Errorf("got  %q\nwant %q", err, want)
	}

	// The libssh alias counts as the algorithm it names.
	ne.RequestedAlgorithms = []string{"curve25519-sha256@libssh.org"}
	ne.SupportedAlgorithms = []string{ssh.KeyExchangeMLKEM768X25519}
	var ae *AlgorithmError
	if !errors.As(friendly(ne, false, true), &ae) || len(ae.Disabled) != 1 || ae.Disabled[0].Name != ssh.KeyExchangeCurve25519 {
		t.Errorf("%+v", ae)
	}
}
