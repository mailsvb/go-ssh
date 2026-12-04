package sshkey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/ssh"
)

// Limits for the Argon2 parameters of a .ppk file, so a crafted file
// cannot make key derivation take unbounded memory or time. PuTTYgen uses
// 8 MiB and a few dozen passes by default.
const (
	maxArgon2MemoryKiB = 1 << 20 // 1 GiB
	maxArgon2Passes    = 1000
)

// ppkFile is a parsed PuTTY private key file, format version 2 or 3.
type ppkFile struct {
	version    int
	alg        string
	encryption string // "none" or "aes256-cbc"
	comment    string
	public     []byte
	private    []byte // encrypted when encryption != "none"
	mac        []byte

	// Version 3, encrypted only.
	kdf         string // Argon2id, Argon2i
	argonMemory uint32 // KiB
	argonPasses uint32
	argonPar    uint8
	argonSalt   []byte
}

func errPPK(msg string) error { return errors.New("PuTTY key file: " + msg) }

// parsePPK reads the text of a .ppk file. Unencrypted keys are decoded
// right away, so a damaged file is reported when it is opened.
func parsePPK(text string) (*Key, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	if len(lines) > 0 {
		lines[0] = strings.TrimPrefix(lines[0], "\uFEFF")
	}
	f := &ppkFile{}
	pos := 0
	header := func(name string) (string, error) {
		if pos >= len(lines) {
			return "", errPPK("missing " + name)
		}
		k, v, ok := strings.Cut(lines[pos], ":")
		if !ok || k != name {
			return "", errPPK(fmt.Sprintf("expected %q in line %d", name, pos+1))
		}
		pos++
		return strings.TrimSpace(v), nil
	}
	blob := func(name string) ([]byte, error) {
		v, err := header(name)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > len(lines)-pos {
			return nil, errPPK("bad " + name)
		}
		b, err := base64.StdEncoding.DecodeString(strings.Join(lines[pos:pos+n], ""))
		if err != nil {
			return nil, errPPK("damaged " + strings.TrimSuffix(name, "-Lines") + " key data")
		}
		pos += n
		return b, nil
	}

	// First line: "PuTTY-User-Key-File-<version>: <algorithm>".
	for pos < len(lines) && lines[pos] == "" {
		pos++
	}
	if pos >= len(lines) {
		return nil, ErrNotAKey
	}
	first, alg, ok := strings.Cut(lines[pos], ":")
	ver, verOK := strings.CutPrefix(first, puttyMagic)
	if !ok || !verOK {
		return nil, ErrNotAKey
	}
	pos++
	switch ver {
	case "2":
		f.version = 2
	case "3":
		f.version = 3
	default:
		return nil, errPPK("version " + ver + " is not supported; re-save the key with a current PuTTYgen")
	}
	f.alg = strings.TrimSpace(alg)
	if err := supportedAlg(f.alg); err != nil {
		return nil, err
	}

	var err error
	if f.encryption, err = header("Encryption"); err != nil {
		return nil, err
	}
	if f.encryption != "none" && f.encryption != "aes256-cbc" {
		return nil, errPPK("encryption " + f.encryption + " is not supported")
	}
	if f.comment, err = header("Comment"); err != nil {
		return nil, err
	}
	if f.public, err = blob("Public-Lines"); err != nil {
		return nil, err
	}
	if f.version == 3 && f.encryption != "none" {
		if err := f.readArgon2(header); err != nil {
			return nil, err
		}
	}
	if f.private, err = blob("Private-Lines"); err != nil {
		return nil, err
	}
	macHex, err := header("Private-MAC")
	if err != nil {
		return nil, err
	}
	if f.mac, err = hex.DecodeString(macHex); err != nil {
		return nil, errPPK("bad Private-MAC")
	}

	pub, err := ssh.ParsePublicKey(f.public)
	if err != nil {
		return nil, errPPK("damaged public key: " + trimSSH(err).Error())
	}
	if pub.Type() != f.alg {
		return nil, errPPK("key type does not match the header")
	}
	k := &Key{
		Type:      describe(pub),
		Comment:   f.comment,
		Encrypted: f.encryption != "none",
		format:    formatPPK,
		ppk:       f,
	}
	if !k.Encrypted {
		if _, err := f.decode(""); err != nil {
			return nil, err
		}
	}
	return k, nil
}

func (f *ppkFile) readArgon2(header func(string) (string, error)) error {
	var err error
	if f.kdf, err = header("Key-Derivation"); err != nil {
		return err
	}
	switch f.kdf {
	case "Argon2id", "Argon2i":
	case "Argon2d":
		return errPPK("keys protected with Argon2d are not supported; re-save the key in PuTTYgen with Argon2id")
	default:
		return errPPK("key derivation " + f.kdf + " is not supported")
	}
	num := func(name string, max uint64) (uint64, error) {
		v, err := header(name)
		if err != nil {
			return 0, err
		}
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil || n == 0 || n > max {
			return 0, errPPK("bad " + name)
		}
		return n, nil
	}
	mem, err := num("Argon2-Memory", maxArgon2MemoryKiB)
	if err != nil {
		return err
	}
	passes, err := num("Argon2-Passes", maxArgon2Passes)
	if err != nil {
		return err
	}
	par, err := num("Argon2-Parallelism", 255)
	if err != nil {
		return err
	}
	salt, err := header("Argon2-Salt")
	if err != nil {
		return err
	}
	if f.argonSalt, err = hex.DecodeString(salt); err != nil {
		return errPPK("bad Argon2-Salt")
	}
	f.argonMemory, f.argonPasses, f.argonPar = uint32(mem), uint32(passes), uint8(par)
	return nil
}

func supportedAlg(alg string) error {
	switch {
	case alg == ssh.KeyAlgoED25519, alg == ssh.KeyAlgoRSA,
		alg == ssh.KeyAlgoECDSA256, alg == ssh.KeyAlgoECDSA384, alg == ssh.KeyAlgoECDSA521:
		return nil
	case alg == ssh.KeyAlgoDSA:
		return errPPK("DSA keys are not supported")
	case strings.HasPrefix(alg, "sk-"):
		return errPPK("security key (FIDO) keys are not supported")
	}
	return errPPK("key type " + alg + " is not supported")
}

// decode decrypts and checks the private part and returns the key as
// ed25519.PrivateKey, *rsa.PrivateKey or *ecdsa.PrivateKey.
func (f *ppkFile) decode(passphrase string) (any, error) {
	encrypted := f.encryption != "none"
	if !encrypted {
		passphrase = ""
	}
	var (
		newHash func() hash.Hash
		macKey  []byte
		key, iv []byte
		plain   = f.private
	)
	switch f.version {
	case 2:
		newHash = sha1.New
		mk := sha1.Sum([]byte("putty-private-key-file-mac-key" + passphrase))
		macKey = mk[:]
		if encrypted {
			var k []byte
			for i := uint32(0); i < 2; i++ {
				h := sha1.New()
				binary.Write(h, binary.BigEndian, i)
				h.Write([]byte(passphrase))
				k = h.Sum(k)
			}
			key, iv = k[:32], make([]byte, aes.BlockSize)
		}
	case 3:
		newHash = sha256.New
		if encrypted {
			var out []byte
			if f.kdf == "Argon2i" {
				out = argon2.Key([]byte(passphrase), f.argonSalt, f.argonPasses, f.argonMemory, f.argonPar, 80)
			} else {
				out = argon2.IDKey([]byte(passphrase), f.argonSalt, f.argonPasses, f.argonMemory, f.argonPar, 80)
			}
			key, iv, macKey = out[:32], out[32:48], out[48:80]
		}
	}
	if encrypted {
		if len(f.private)%aes.BlockSize != 0 {
			return nil, errPPK("damaged private key data")
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		plain = make([]byte, len(f.private))
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, f.private)
	}

	mac := hmac.New(newHash, macKey)
	for _, s := range [][]byte{[]byte(f.alg), []byte(f.encryption), []byte(f.comment), f.public, plain} {
		mac.Write(ssh.Marshal(struct{ S []byte }{s}))
	}
	if !hmac.Equal(mac.Sum(nil), f.mac) {
		if encrypted {
			return nil, ErrWrongPassphrase
		}
		return nil, errPPK("the file is damaged (MAC mismatch)")
	}

	priv, err := f.privateKey(plain)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, errPPK(trimSSH(err).Error())
	}
	pub, err := ssh.ParsePublicKey(f.public)
	if err != nil || !equalPub(pub, signer.PublicKey()) {
		return nil, errPPK("private and public key do not match")
	}
	return priv, nil
}

func (f *ppkFile) privateKey(plain []byte) (any, error) {
	damaged := errPPK("damaged private key data")
	switch f.alg {
	case ssh.KeyAlgoED25519:
		var w struct {
			Priv []byte
			Rest []byte `ssh:"rest"`
		}
		if err := ssh.Unmarshal(plain, &w); err != nil || len(w.Priv) != ed25519.SeedSize {
			return nil, damaged
		}
		return ed25519.NewKeyFromSeed(w.Priv), nil

	case ssh.KeyAlgoRSA:
		var pub struct {
			Alg  string
			E, N *big.Int
			Rest []byte `ssh:"rest"`
		}
		var w struct {
			D, P, Q, Iqmp *big.Int
			Rest          []byte `ssh:"rest"`
		}
		if ssh.Unmarshal(f.public, &pub) != nil || ssh.Unmarshal(plain, &w) != nil || !pub.E.IsInt64() || pub.E.Int64() > 1<<31-1 {
			return nil, damaged
		}
		k := &rsa.PrivateKey{
			PublicKey: rsa.PublicKey{N: pub.N, E: int(pub.E.Int64())},
			D:         w.D,
			Primes:    []*big.Int{w.P, w.Q},
		}
		k.Precompute()
		if err := k.Validate(); err != nil {
			return nil, damaged
		}
		return k, nil

	default: // ECDSA
		var curve elliptic.Curve
		switch f.alg {
		case ssh.KeyAlgoECDSA256:
			curve = elliptic.P256()
		case ssh.KeyAlgoECDSA384:
			curve = elliptic.P384()
		case ssh.KeyAlgoECDSA521:
			curve = elliptic.P521()
		}
		var w struct {
			D    *big.Int
			Rest []byte `ssh:"rest"`
		}
		size := (curve.Params().BitSize + 7) / 8
		if ssh.Unmarshal(plain, &w) != nil || w.D.Sign() <= 0 || w.D.BitLen() > size*8 {
			return nil, damaged
		}
		k, err := ecdsa.ParseRawPrivateKey(curve, w.D.FillBytes(make([]byte, size)))
		if err != nil {
			return nil, damaged
		}
		return k, nil
	}
}
