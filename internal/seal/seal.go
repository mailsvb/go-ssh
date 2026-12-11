// Package seal encrypts files with a password: scrypt derives the key and
// XChaCha20-Poly1305 encrypts and authenticates the content. It is used for
// the config file and the sync state on disk and for the synced file on the
// server.
package seal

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

// An envelope is
//
//	magic | logN | r | p | salt | nonce | XChaCha20-Poly1305(plaintext)
//
// with everything before the ciphertext as additional data, so none of it
// can be changed unnoticed. The magic names the kind of file, so one kind
// cannot be passed off as another.
const (
	// SaltLen is the length of the salt in an envelope.
	SaltLen  = 16
	keyLen   = chacha20poly1305.KeySize
	defLogN  = 15 // 32 MiB with r=8: fine on phones, run once per app start
	defR     = 8
	defP     = 1
	maxLogN  = 20 // a file cannot make the app derive keys for minutes
	minLogN  = 14
	maxScryp = 16 // r and p above this are refused for the same reason
)

// HeadLen returns the length of the header of an envelope with magic.
func HeadLen(magic string) int {
	return len(magic) + 3 + SaltLen + chacha20poly1305.NonceSizeX
}

// ErrDecrypt means data cannot be opened: another password, or it was
// damaged or is not an envelope of this kind.
var ErrDecrypt = errors.New("wrong password or damaged file")

// keys caches derived keys, so scrypt runs once per password and salt.
var keys struct {
	mu sync.Mutex
	m  map[[32]byte][]byte
}

func deriveKey(password string, salt []byte, logN, r, p int) ([]byte, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%d/%d/%d/", logN, r, p)
	h.Write(salt)
	h.Write([]byte(password))
	var id [32]byte
	copy(id[:], h.Sum(nil))

	keys.mu.Lock()
	defer keys.mu.Unlock()
	if k, ok := keys.m[id]; ok {
		return k, nil
	}
	k, err := scrypt.Key([]byte(password), salt, 1<<logN, r, p, keyLen)
	if err != nil {
		return nil, err
	}
	if keys.m == nil {
		keys.m = make(map[[32]byte][]byte)
	}
	keys.m[id] = k
	return k, nil
}

// Seal encrypts plain with password under magic. A salt of SaltLen bytes
// is reused, so its cached key is too; any other value makes a new one.
func Seal(magic string, plain []byte, password string, salt []byte) ([]byte, error) {
	if password == "" {
		return nil, errors.New("no password set")
	}
	if len(salt) != SaltLen {
		salt = make([]byte, SaltLen)
		if _, err := rand.Read(salt); err != nil {
			return nil, err
		}
	}
	key, err := deriveKey(password, salt, defLogN, defR, defP)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 0, HeadLen(magic))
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

// Is reports whether data starts like an envelope with magic.
func Is(magic string, data []byte) bool {
	return bytes.HasPrefix(data, []byte(magic))
}

// Open decrypts an envelope with magic and returns the plaintext and the
// salt of the envelope.
func Open(magic string, data []byte, password string) (plain, salt []byte, err error) {
	headLen := HeadLen(magic)
	if len(data) < headLen+chacha20poly1305.Overhead || !Is(magic, data) {
		return nil, nil, ErrDecrypt
	}
	head := data[:headLen]
	logN, r, p := int(head[len(magic)]), int(head[len(magic)+1]), int(head[len(magic)+2])
	if logN < minLogN || logN > maxLogN || r < 1 || r > maxScryp || p < 1 || p > maxScryp {
		return nil, nil, ErrDecrypt
	}
	salt = head[len(magic)+3 : len(magic)+3+SaltLen]
	nonce := head[len(magic)+3+SaltLen:]
	key, err := deriveKey(password, salt, logN, r, p)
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
