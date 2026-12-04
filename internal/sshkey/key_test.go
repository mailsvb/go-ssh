package sshkey

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Passphrases of the fixtures in testdata (made with puttygen and ssh-keygen).
const (
	ppkPass     = "test"
	opensshPass = "testpass"
)

// singleLine mimics pasting into a single-line Gio editor: line breaks
// become spaces.
func singleLine(s string) string { return strings.ReplaceAll(s, "\n", " ") }

func readFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func pubFile(t *testing.T, name string) ssh.PublicKey {
	t.Helper()
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(readFile(t, name)))
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

// checkDecode unlocks k and checks the signer's public key and that the
// stored text reads back as the same key.
func checkDecode(t *testing.T, k *Key, pass string, want ssh.PublicKey) {
	t.Helper()
	signer, stored, err := k.Decode(pass)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if want != nil && !equalPub(signer.PublicKey(), want) {
		t.Fatalf("public key mismatch")
	}
	var again ssh.Signer
	if k.Encrypted {
		again, err = ssh.ParsePrivateKeyWithPassphrase(stored, []byte(pass))
	} else {
		again, err = ssh.ParsePrivateKey(stored)
	}
	if err != nil {
		t.Fatalf("stored key does not parse: %v\n%s", err, stored)
	}
	if !equalPub(again.PublicKey(), signer.PublicKey()) {
		t.Fatalf("stored key differs from the decoded key")
	}
	if !strings.HasPrefix(string(stored), "-----BEGIN ") {
		t.Fatalf("stored key is not PEM text: %q", stored)
	}
}

func generatedKeys(t *testing.T) map[string]any {
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ek, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	return map[string]any{"ED25519": ed, "RSA 2048": rk, "ECDSA P-384": ek}
}

func TestParseTextPasted(t *testing.T) {
	for typ, priv := range generatedKeys(t) {
		t.Run(typ, func(t *testing.T) {
			block, err := ssh.MarshalPrivateKey(priv, "c")
			if err != nil {
				t.Fatal(err)
			}
			text := string(pem.EncodeToMemory(block))
			signer, _ := ssh.NewSignerFromKey(priv)
			for name, in := range map[string]string{
				"intact":      text,
				"single line": singleLine(text),
				"crlf":        strings.ReplaceAll(text, "\n", "\r\n"),
				"padded":      "  " + singleLine(text) + "  ",
			} {
				k, err := ParseText(in)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if k.Encrypted || k.Type != typ {
					t.Fatalf("%s: got type %q encrypted=%v", name, k.Type, k.Encrypted)
				}
				checkDecode(t, k, "", signer.PublicKey())
			}
		})
	}
}

func TestParseTextPKCS8(t *testing.T) {
	rk, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, err := x509.MarshalPKCS8PrivateKey(rk)
	if err != nil {
		t.Fatal(err)
	}
	text := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	k, err := ParseText(singleLine(text))
	if err != nil || k.Type != "RSA 2048" {
		t.Fatalf("got %+v, %v", k, err)
	}
	checkDecode(t, k, "", nil)
}

func TestParseTextEncryptedOpenSSH(t *testing.T) {
	text := readFile(t, "openssh-ed25519-enc")
	k, err := ParseText(singleLine(text))
	if err != nil {
		t.Fatal(err)
	}
	if !k.Encrypted || k.Type != "ED25519" {
		t.Fatalf("got type %q encrypted=%v", k.Type, k.Encrypted)
	}
	if _, _, err := k.Decode("wrong"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: got %v", err)
	}
	checkDecode(t, k, opensshPass, pubFile(t, "openssh-ed25519-enc.pub"))
}

func TestParseTextLegacyEncryptedPEM(t *testing.T) {
	text := readFile(t, "pem-rsa-enc")
	k, err := ParseText(singleLine(text))
	if err != nil {
		t.Fatal(err)
	}
	if !k.Encrypted {
		t.Fatal("not reported as encrypted")
	}
	if _, _, err := k.Decode("wrong"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: got %v", err)
	}
	checkDecode(t, k, opensshPass, pubFile(t, "pem-rsa-enc.pub"))
}

func TestParseTextRejects(t *testing.T) {
	ppk := readFile(t, "ed25519-v3.ppk")
	if _, err := ParseText(ppk); !errors.Is(err, ErrPuTTYPaste) {
		t.Fatalf("PuTTY text: got %v", err)
	}
	if _, err := ParseText(singleLine(ppk)); !errors.Is(err, ErrPuTTYPaste) {
		t.Fatalf("PuTTY single line: got %v", err)
	}
	text := readFile(t, "pem-ecdsa")
	if _, err := ParseText(text[:len(text)/2]); err == nil {
		t.Fatal("truncated key accepted")
	}
	if _, err := ParseText("-----BEGIN OPENSSH PRIVATE KEY----- !!!! -----END OPENSSH PRIVATE KEY-----"); err == nil {
		t.Fatal("bad base64 accepted")
	}
	if _, err := ParseText("hunter2"); !errors.Is(err, ErrNotAKey) {
		t.Fatalf("password: got %v", err)
	}
}

func TestLooksLikeKey(t *testing.T) {
	for s, want := range map[string]bool{
		"hunter2":                             false,
		"-----BEGIN OPENSSH PRIVATE KEY-----": true,
		"PuTTY-User-Key-File-3: ssh-rsa":      true,
	} {
		if got := LooksLikeKey(s); got != want {
			t.Errorf("LooksLikeKey(%q) = %v", s, got)
		}
	}
}

func TestLoadFileOpenSSH(t *testing.T) {
	k, err := LoadFile(filepath.Join("testdata", "pem-ecdsa"))
	if err != nil {
		t.Fatal(err)
	}
	if k.Name != "pem-ecdsa" || k.Type != "ECDSA P-256" || k.Encrypted {
		t.Fatalf("got %+v", k)
	}
	checkDecode(t, k, "", pubFile(t, "pem-ecdsa.pub"))
}

func TestLoadFileRejectsPublicKey(t *testing.T) {
	_, err := LoadFile(filepath.Join("testdata", "ed25519.pub"))
	if err == nil || !strings.Contains(err.Error(), "public key") {
		t.Fatalf("got %v", err)
	}
	empty := filepath.Join(t.TempDir(), "empty")
	os.WriteFile(empty, nil, 0o600)
	if _, err := LoadFile(empty); !errors.Is(err, ErrNotAKey) {
		t.Fatalf("empty file: got %v", err)
	}
}

func TestLoadFilePPK(t *testing.T) {
	types := map[string]string{
		"ed25519":  "ED25519",
		"rsa":      "RSA 2048",
		"ecdsa256": "ECDSA P-256",
		"ecdsa384": "ECDSA P-384",
		"ecdsa521": "ECDSA P-521",
	}
	for base, typ := range types {
		pub := pubFile(t, base+".pub")
		for _, variant := range []string{"v2", "v2-enc", "v3", "v3-enc"} {
			name := base + "-" + variant + ".ppk"
			t.Run(name, func(t *testing.T) {
				k, err := LoadFile(filepath.Join("testdata", name))
				if err != nil {
					t.Fatal(err)
				}
				enc := strings.HasSuffix(variant, "-enc")
				if k.Type != typ || k.Comment != base+"-comment" || k.Encrypted != enc || k.Name != name {
					t.Fatalf("got %+v", k)
				}
				pass := ""
				if enc {
					pass = ppkPass
					if _, _, err := k.Decode("wrong"); !errors.Is(err, ErrWrongPassphrase) {
						t.Fatalf("wrong passphrase: got %v", err)
					}
				}
				checkDecode(t, k, pass, pub)
			})
		}
	}
}

func TestLoadFilePPKArgon2Variants(t *testing.T) {
	k, err := LoadFile(filepath.Join("testdata", "ed25519-v3-argon2i.ppk"))
	if err != nil {
		t.Fatal(err)
	}
	checkDecode(t, k, ppkPass, pubFile(t, "ed25519.pub"))

	_, err = LoadFile(filepath.Join("testdata", "ed25519-v3-argon2d.ppk"))
	if err == nil || !strings.Contains(err.Error(), "Argon2d") {
		t.Fatalf("Argon2d: got %v", err)
	}
}

func TestPPKTampered(t *testing.T) {
	text := readFile(t, "ed25519-v3.ppk")
	// Change the comment: the MAC covers it.
	bad := strings.Replace(text, "Comment: ed25519-comment", "Comment: evil", 1)
	if _, err := parsePPK(bad); err == nil || !strings.Contains(err.Error(), "MAC") {
		t.Fatalf("tampered unencrypted file: got %v", err)
	}
	text = readFile(t, "ed25519-v2-enc.ppk")
	bad = strings.Replace(text, "Comment: ed25519-comment", "Comment: evil", 1)
	k, err := parsePPK(bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.Decode(ppkPass); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("tampered encrypted file: got %v", err)
	}
}

func TestPPKUnsupported(t *testing.T) {
	for name, text := range map[string]string{
		"v1":  "PuTTY-User-Key-File-1: ssh-rsa\n",
		"dsa": "PuTTY-User-Key-File-3: ssh-dss\n",
		"sk":  "PuTTY-User-Key-File-3: sk-ssh-ed25519@openssh.com\n",
	} {
		if _, err := parsePPK(text); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// Absurd Argon2 parameters are refused before any key derivation.
	text := readFile(t, "ed25519-v3-enc.ppk")
	bad := strings.Replace(text, "Argon2-Memory: 256", "Argon2-Memory: 4000000000", 1)
	if _, err := parsePPK(bad); err == nil {
		t.Error("huge Argon2 memory accepted")
	}
}

func TestGenerate(t *testing.T) {
	signer, priv, line, err := Generate("go-ssh alice@host\n2026-12-03")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(line, "\r\n") || !strings.HasSuffix(line, " go-ssh alice@host 2026-12-03") {
		t.Fatalf("line = %q", line)
	}
	pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || comment != "go-ssh alice@host 2026-12-03" || !equalPub(pub, signer.PublicKey()) {
		t.Fatalf("ParseAuthorizedKey: %v %q", err, comment)
	}
	k, err := ParseText(string(priv))
	if err != nil || k.Encrypted || k.Type != "ED25519" {
		t.Fatalf("ParseText: %+v %v", k, err)
	}
	s2, stored, err := k.Decode("")
	if err != nil || !equalPub(s2.PublicKey(), pub) || string(stored) != string(priv) {
		t.Fatalf("Decode: %v", err)
	}
}
