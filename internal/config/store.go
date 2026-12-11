package config

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"go-ssh/internal/seal"
)

// fileMagic marks the encrypted config file; see package seal.
const fileMagic = "GOSSHCFG1"

// MinPasswordLen is the shortest app password accepted for a new one.
const MinPasswordLen = 8

// ErrWrongPassword means the config file cannot be decrypted with the
// password given, or it was damaged.
var ErrWrongPassword = errors.New("wrong password, or the config file is damaged")

// FileState says what kind of config file a directory holds.
type FileState int

const (
	// Missing: no config file; a new one is made with a new password.
	Missing FileState = iota
	// Plain: only a config.yaml of an older version, to be migrated.
	Plain
	// Encrypted: a config.enc, to be unlocked with the password.
	Encrypted
)

// Location is the directory of the config file and what it holds.
type Location struct {
	Dir   string
	State FileState
}

// Path is the encrypted config file.
func (l Location) Path() string { return filepath.Join(l.Dir, FileName) }

// LegacyPath is the plaintext config file of older versions.
func (l Location) LegacyPath() string { return filepath.Join(l.Dir, LegacyFileName) }

// Locate returns the config directory to use: the one of the executable if
// a config file is there (portable mode), otherwise <UserConfigDir>/go-ssh.
func Locate() (Location, error) {
	exe, err := os.Executable()
	if err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
	}
	userDir, uerr := os.UserConfigDir()
	return locate(exe, userDir, err, uerr)
}

func locate(exe, userDir string, exeErr, userErr error) (Location, error) {
	if exeErr == nil {
		dir := filepath.Dir(exe)
		if st := stateOf(dir); st != Missing {
			return Location{Dir: dir, State: st}, nil
		}
	}
	if userErr != nil {
		return Location{}, fmt.Errorf("locate user config dir: %w", userErr)
	}
	dir := filepath.Join(userDir, AppDir)
	return Location{Dir: dir, State: stateOf(dir)}, nil
}

// stateOf looks at the config files in dir. A config.enc wins over a
// config.yaml: the latter is a leftover of an interrupted migration.
func stateOf(dir string) FileState {
	regular := func(name string) bool {
		st, err := os.Stat(filepath.Join(dir, name))
		return err == nil && st.Mode().IsRegular()
	}
	switch {
	case regular(FileName):
		return Encrypted
	case regular(LegacyFileName):
		return Plain
	}
	return Missing
}

// Store is the encrypted config file with the password and salt it is
// written with. The key is derived once, by NewStore or Open, so Save is
// cheap enough for the UI goroutine.
type Store struct {
	Path     string
	password string
	salt     []byte
}

// NewStore prepares a store for path with a new password and a new salt.
// It derives the key, which takes a moment, but writes nothing.
func NewStore(path, password string) (*Store, error) {
	if password == "" {
		return nil, errors.New("no password set")
	}
	salt := make([]byte, seal.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	s := &Store{Path: path, password: password, salt: salt}
	// Warm the key cache now, off the UI goroutine.
	if _, err := s.Seal(fileMagic, nil); err != nil {
		return nil, err
	}
	return s, nil
}

// Open decrypts the config file at path with password.
func Open(path, password string) (*Store, *Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	plain, salt, err := seal.Open(fileMagic, data, password)
	if errors.Is(err, seal.ErrDecrypt) {
		return nil, nil, ErrWrongPassword
	}
	if err != nil {
		return nil, nil, err
	}
	c, err := parse(plain, path)
	if err != nil {
		return nil, nil, err
	}
	return &Store{Path: path, password: password, salt: salt}, c, nil
}

// Password is the app password, which also encrypts the synced file.
func (s *Store) Password() string { return s.password }

// Seal encrypts plain with the store's password and salt under magic, for
// files that belong with the config, such as the sync state.
func (s *Store) Seal(magic string, plain []byte) ([]byte, error) {
	return seal.Seal(magic, plain, s.password, s.salt)
}

// Open decrypts a file sealed by Seal (or with the same password).
func (s *Store) Open(magic string, data []byte) ([]byte, error) {
	plain, _, err := seal.Open(magic, data, s.password)
	return plain, err
}

// Load reads the config file back.
func (s *Store) Load() (*Config, error) {
	_, c, err := Open(s.Path, s.password)
	return c, err
}

// Save writes the config encrypted and atomically with 0600 permissions.
func (s *Store) Save(c *Config) error {
	data, err := Marshal(c)
	if err != nil {
		return err
	}
	sealed, err := s.Seal(fileMagic, data)
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.Path, sealed)
}

// SaveVerified saves c and reads it back, so a file that is about to be the
// only copy (a migration, a new password) is known to open.
func (s *Store) SaveVerified(c *Config) error {
	if err := s.Save(c); err != nil {
		return err
	}
	back, err := s.Load()
	if err != nil {
		return fmt.Errorf("reading the new config file back: %w", err)
	}
	want, err := Marshal(c)
	if err != nil {
		return err
	}
	got, err := Marshal(back)
	if err != nil {
		return err
	}
	if !bytes.Equal(want, got) {
		return errors.New("the new config file reads back differently")
	}
	return nil
}

// LoadPlain reads a plaintext config.yaml of an older version.
func LoadPlain(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parse(data, path)
}

func parse(data []byte, path string) (*Config, error) {
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	DefaultPorts(c.Connections)
	return &c, nil
}

// AdoptPassword moves the separate sync passphrase of an older version out
// of the way of the app password. If it differs from password, it is kept
// as a legacy passphrase, so the next sync can open the remote file and
// encrypt it with the app password.
func (c *Config) AdoptPassword(password string) {
	if c.Sync == nil || c.Sync.Passphrase == "" {
		return
	}
	if c.Sync.Passphrase != password {
		c.Sync.AddLegacy(c.Sync.Passphrase)
	}
	c.Sync.Passphrase = ""
}

// RemoveIfExists removes path; a missing file is no error.
func RemoveIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// SetAside renames path to path.old, replacing an earlier one, for a
// config the user can no longer open. A missing file is no error.
func SetAside(path string) error {
	err := os.Rename(path, path+".old")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
