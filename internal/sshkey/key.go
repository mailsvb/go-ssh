// Package sshkey reads SSH private keys for login: OpenSSH-readable text
// (the OpenSSH format and the PEM forms ssh-keygen also reads) pasted into
// the password field or stored in config.yaml, and key files, including
// PuTTY .ppk files.
package sshkey

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

// MaxFileSize bounds the key files LoadFile reads.
const MaxFileSize = 64 << 10

const pemBegin = "-----BEGIN "

// puttyMagic starts every PuTTY private key file.
const puttyMagic = "PuTTY-User-Key-File-"

var (
	// ErrPuTTYPaste is returned for PuTTY key text: pasted keys must be in
	// OpenSSH form, PuTTY files are opened with the file dialog.
	ErrPuTTYPaste = errors.New("pasted PuTTY keys are not supported: paste an OpenSSH key, or open the .ppk file with the key button")
	// ErrWrongPassphrase is returned by Decode when the passphrase does not
	// unlock the key.
	ErrWrongPassphrase = errors.New("wrong key passphrase")
	// ErrNotAKey is returned for text or files that hold no private key.
	ErrNotAKey = errors.New("no private key found")
)

type format int

const (
	formatOpenSSH format = iota // PEM text ssh.ParseRawPrivateKey reads
	formatPPK
)

// Key is a private key as read, before it is unlocked.
type Key struct {
	// Name is the file name, or a description such as "Pasted key".
	Name string
	// Type describes the key, e.g. "ED25519" or "RSA 4096"; empty when the
	// key is encrypted and its format hides the public part.
	Type string
	// Comment is the key comment, when the format shows it unencrypted.
	Comment string
	// Encrypted reports whether Decode needs a passphrase.
	Encrypted bool

	format format
	data   []byte   // formatOpenSSH: PEM text
	ppk    *ppkFile // formatPPK
}

// LooksLikeKey reports whether s is (part of) pasted private key text,
// which must never be used as a password.
func LooksLikeKey(s string) bool {
	return strings.Contains(s, pemBegin) || strings.Contains(s, puttyMagic)
}

// ParseText reads OpenSSH-readable key text. It accepts text whose line
// breaks were turned into spaces, as a single-line input field does on
// paste. PuTTY key text is refused with ErrPuTTYPaste.
func ParseText(s string) (*Key, error) {
	if strings.Contains(s, puttyMagic) {
		return nil, ErrPuTTYPaste
	}
	data, err := reassemblePEM(s)
	if err != nil {
		return nil, err
	}
	k := &Key{format: formatOpenSSH, data: data}
	raw, err := ssh.ParseRawPrivateKey(data)
	var missing *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		k.Encrypted = true
		if missing.PublicKey != nil {
			k.Type = describe(missing.PublicKey)
		}
	case err != nil && strings.Contains(err.Error(), "unknown elliptic curve"):
		// Some ssh-keygen builds write PEM EC keys with explicit curve
		// parameters, which Go does not read.
		return nil, errors.New("EC keys with explicit curve parameters are not supported; convert the key to OpenSSH format with ssh-keygen -p -f <file>")
	case err != nil:
		return nil, fmt.Errorf("unsupported private key: %w", trimSSH(err))
	default:
		signer, err := ssh.NewSignerFromKey(raw)
		if err != nil {
			return nil, fmt.Errorf("unsupported private key: %w", trimSSH(err))
		}
		k.Type = describe(signer.PublicKey())
	}
	return k, nil
}

// LoadFile reads a private key file: OpenSSH/PEM or PuTTY .ppk.
func LoadFile(path string) (*Key, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileSize {
		return nil, fmt.Errorf("%s is too large for a key file", filepath.Base(path))
	}
	k, err := parseFile(data)
	if err != nil {
		return nil, err
	}
	k.Name = filepath.Base(path)
	return k, nil
}

func parseFile(data []byte) (*Key, error) {
	text := strings.TrimPrefix(string(data), "\uFEFF")
	trimmed := strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(trimmed, puttyMagic):
		return parsePPK(text)
	case strings.Contains(text, pemBegin):
		return ParseText(text)
	case isPublicKey(trimmed):
		return nil, errors.New("this is a public key: choose the private key file (the one without .pub)")
	}
	return nil, ErrNotAKey
}

func isPublicKey(s string) bool {
	if strings.HasPrefix(s, "---- BEGIN SSH2 PUBLIC KEY") {
		return true
	}
	_, _, _, _, err := ssh.ParseAuthorizedKey([]byte(s))
	return err == nil
}

// Decode unlocks the key. passphrase is ignored for unencrypted keys. It
// returns the signer to log in with and the key in OpenSSH text form to
// store, encrypted with the same passphrase when the key was encrypted.
// Decoding may take a while (key derivation): call it off the UI goroutine.
func (k *Key) Decode(passphrase string) (ssh.Signer, []byte, error) {
	var raw any
	var err error
	switch k.format {
	case formatPPK:
		raw, err = k.ppk.decode(passphrase)
	default:
		if k.Encrypted {
			raw, err = ssh.ParseRawPrivateKeyWithPassphrase(k.data, []byte(passphrase))
			if err != nil {
				// Legacy PEM encryption cannot always tell a wrong
				// passphrase from damage; the key parsed fine before.
				err = ErrWrongPassphrase
			}
		} else {
			raw, err = ssh.ParseRawPrivateKey(k.data)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	signer, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("unsupported private key: %w", trimSSH(err))
	}
	if k.format == formatOpenSSH {
		return signer, k.data, nil
	}
	var block *pem.Block
	if k.Encrypted {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(raw.(crypto.PrivateKey), k.Comment, []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(raw.(crypto.PrivateKey), k.Comment)
	}
	if err != nil {
		return nil, nil, err
	}
	return signer, pem.EncodeToMemory(block), nil
}

// reassemblePEM rebuilds a PEM block from text whose line breaks may have
// been replaced by spaces: the base64 body is joined again, and "Name:
// value" pairs before it become PEM headers (legacy encrypted keys).
func reassemblePEM(s string) ([]byte, error) {
	s = strings.ReplaceAll(s, "\r", "")
	i := strings.Index(s, pemBegin)
	if i < 0 {
		return nil, ErrNotAKey
	}
	rest := s[i+len(pemBegin):]
	j := strings.Index(rest, "-----")
	if j < 0 {
		return nil, errors.New("incomplete private key: the BEGIN line is cut off")
	}
	label := strings.TrimSpace(rest[:j])
	rest = rest[j+5:]
	end := "-----END " + label + "-----"
	j = strings.Index(rest, end)
	if j < 0 {
		return nil, fmt.Errorf("incomplete private key: %q is missing", end)
	}
	block := &pem.Block{Type: label}
	var body strings.Builder
	tokens := strings.Fields(rest[:j])
	for n := 0; n < len(tokens); n++ {
		t := tokens[n]
		if body.Len() == 0 && strings.HasSuffix(t, ":") && n+1 < len(tokens) {
			if block.Headers == nil {
				block.Headers = map[string]string{}
			}
			block.Headers[strings.TrimSuffix(t, ":")] = tokens[n+1]
			n++
			continue
		}
		body.WriteString(t)
	}
	b, err := base64.StdEncoding.DecodeString(body.String())
	if err != nil {
		return nil, errors.New("damaged private key: the text is not valid base64")
	}
	block.Bytes = b
	return pem.EncodeToMemory(block), nil
}

// describe renders a public key as e.g. "ED25519", "RSA 4096", "ECDSA P-256".
func describe(pub ssh.PublicKey) string {
	if cp, ok := pub.(ssh.CryptoPublicKey); ok {
		switch k := cp.CryptoPublicKey().(type) {
		case *rsa.PublicKey:
			return fmt.Sprintf("RSA %d", k.N.BitLen())
		case *ecdsa.PublicKey:
			return "ECDSA " + k.Curve.Params().Name
		case ed25519.PublicKey:
			return "ED25519"
		}
	}
	return strings.ToUpper(strings.TrimPrefix(pub.Type(), "ssh-"))
}

// trimSSH drops the "ssh: " prefix x/crypto puts on its errors.
func trimSSH(err error) error {
	if msg, ok := strings.CutPrefix(err.Error(), "ssh: "); ok {
		return errors.New(msg)
	}
	return err
}

// equalPub reports whether two public keys are the same.
func equalPub(a, b ssh.PublicKey) bool { return bytes.Equal(a.Marshal(), b.Marshal()) }
