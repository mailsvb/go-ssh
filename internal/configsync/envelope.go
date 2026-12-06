// Package configsync keeps the stored connections of several devices in
// step through a file on a go-fs server. The file is encrypted on the
// device with a passphrase, so the server only ever holds ciphertext, and
// it is written with compare-and-swap (If-Match), so two devices saving at
// once never overwrite each other's changes.
package configsync

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/scrypt"
)

// The envelope is
//
//	magic | logN | r | p | salt | nonce | XChaCha20-Poly1305(plaintext)
//
// with everything before the ciphertext as additional data, so none of it
// can be changed unnoticed.
const (
	magic    = "GOSSHSYNC1"
	saltLen  = 16
	headLen  = len(magic) + 3 + saltLen + chacha20poly1305.NonceSizeX
	keyLen   = chacha20poly1305.KeySize
	defLogN  = 15 // 32 MiB with r=8: fine on phones, run once per app start
	defR     = 8
	defP     = 1
	maxLogN  = 20 // a server cannot make the app derive keys for minutes
	minLogN  = 14
	maxScryp = 16 // r and p above this are refused for the same reason
)

// ErrDecrypt means the remote file cannot be opened: another passphrase, or
// it was damaged or is not a go-ssh sync file.
var ErrDecrypt = errors.New("cannot decrypt the synced file: wrong passphrase or damaged file")

// keys caches derived keys, so scrypt runs once per passphrase and salt.
var keys struct {
	mu sync.Mutex
	m  map[[32]byte][]byte
}

func deriveKey(passphrase string, salt []byte, logN, r, p int) ([]byte, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%d/%d/%d/", logN, r, p)
	h.Write(salt)
	h.Write([]byte(passphrase))
	var id [32]byte
	copy(id[:], h.Sum(nil))

	keys.mu.Lock()
	defer keys.mu.Unlock()
	if k, ok := keys.m[id]; ok {
		return k, nil
	}
	k, err := scrypt.Key([]byte(passphrase), salt, 1<<logN, r, p, keyLen)
	if err != nil {
		return nil, err
	}
	if keys.m == nil {
		keys.m = make(map[[32]byte][]byte)
	}
	keys.m[id] = k
	return k, nil
}

// Seal encrypts plain with passphrase. salt is the one of the remote file,
// so its key is reused; nil makes a new one.
func Seal(plain []byte, passphrase string, salt []byte) ([]byte, error) {
	if passphrase == "" {
		return nil, errors.New("no sync passphrase set")
	}
	if len(salt) != saltLen {
		salt = make([]byte, saltLen)
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
	}
	key, err := deriveKey(passphrase, salt, defLogN, defR, defP)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 0, headLen)
	head = append(head, magic...)
	head = append(head, defLogN, defR, defP)
	head = append(head, salt...)
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	head = append(head, nonce...)
	return aead.Seal(head, nonce, plain, head), nil
}

// Open decrypts data with passphrase and returns the plaintext and the salt
// of the file.
func Open(data []byte, passphrase string) (plain, salt []byte, err error) {
	if len(data) < headLen+chacha20poly1305.Overhead || !bytes.HasPrefix(data, []byte(magic)) {
		return nil, nil, ErrDecrypt
	}
	head := data[:headLen]
	logN, r, p := int(head[len(magic)]), int(head[len(magic)+1]), int(head[len(magic)+2])
	if logN < minLogN || logN > maxLogN || r < 1 || r > maxScryp || p < 1 || p > maxScryp {
		return nil, nil, ErrDecrypt
	}
	salt = head[len(magic)+3 : len(magic)+3+saltLen]
	nonce := head[len(magic)+3+saltLen:]
	key, err := deriveKey(passphrase, salt, logN, r, p)
	if err != nil {
		return nil, nil, err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, nil, err
	}
	plain, err = aead.Open(nil, nonce, data[headLen:], head)
	if err != nil {
		return nil, nil, ErrDecrypt
	}
	return plain, bytes.Clone(salt), nil
}
