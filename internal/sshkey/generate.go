package sshkey

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Generate creates a new, unencrypted Ed25519 key pair. It returns the
// signer to log in with, the private key in OpenSSH text form (for
// config.yaml) and the public key as an authorized_keys line, without a
// trailing line break.
func Generate(comment string) (ssh.Signer, []byte, string, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, "", err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, nil, "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, nil, "", err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	// Keep the line on one line whatever the comment holds.
	if c := strings.Join(strings.Fields(comment), " "); c != "" {
		line += " " + c
	}
	return signer, pem.EncodeToMemory(block), line, nil
}
