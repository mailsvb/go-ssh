// Package configsync keeps the stored connections of several devices in
// step through a file on a go-fs server. The file is encrypted on the
// device with the app password, so the server only ever holds ciphertext,
// and it is written with compare-and-swap (If-Match), so two devices saving
// at once never overwrite each other's changes.
package configsync

import (
	"errors"

	"go-ssh/internal/seal"
)

// magic marks the synced file; see package seal for the envelope.
const magic = "GOSSHSYNC1"

// ErrDecrypt means the remote file cannot be opened: another password, or
// it was damaged or is not a go-ssh sync file.
var ErrDecrypt = errors.New("cannot decrypt the synced file: wrong password or damaged file")

// Seal encrypts plain with password. salt is the one of the remote file,
// so its key is reused; nil makes a new one.
func Seal(plain []byte, password string, salt []byte) ([]byte, error) {
	return seal.Seal(magic, plain, password, salt)
}

// Open decrypts data with password and returns the plaintext and the salt
// of the file.
func Open(data []byte, password string) (plain, salt []byte, err error) {
	plain, salt, err = seal.Open(magic, data, password)
	if errors.Is(err, seal.ErrDecrypt) {
		err = ErrDecrypt
	}
	return plain, salt, err
}
