package configsync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v4"

	"go-ssh/internal/config"
)

// StateFile is kept next to the config file. It holds the connections as
// last synced, with their secrets, so it is encrypted like the config.
const StateFile = "sync-state.enc"

// LegacyStateFile is the plaintext state of older versions, read only to
// migrate it.
const LegacyStateFile = "sync-state.yaml"

// stateMagic marks the encrypted state file; see package seal.
const stateMagic = "GOSSHSTATE1"

// State is what this device knows about the remote file.
type State struct {
	// URL is the remote file the rest belongs to; for another URL the
	// state is ignored.
	URL string `yaml:"url"`
	// ETag is the version of the remote file last read or written.
	ETag string `yaml:"etag,omitempty"`
	// Synced is when the last sync succeeded.
	Synced time.Time `yaml:"synced,omitempty"`
	// Base is the connections as last synced, the common ancestor of the
	// next merge.
	Base []config.Connection `yaml:"base"`
	// BaseSerial is the serial connections as last synced.
	BaseSerial []config.SerialConnection `yaml:"base_serial,omitempty"`
	// BaseView is the view setting as last synced.
	BaseView string `yaml:"base_view,omitempty"`
}

// StatePath returns the state file belonging to a config file.
func StatePath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), StateFile)
}

// LegacyStatePath returns the plaintext state file of older versions.
func LegacyStatePath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), LegacyStateFile)
}

// LoadState reads the state, encrypted with the config's password; a
// missing file is an empty state.
func LoadState(path string, store *config.Store) (*State, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &State{}, nil
	}
	if err != nil {
		return nil, err
	}
	plain, err := store.Open(stateMagic, data)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return parseState(plain, path)
}

func parseState(data []byte, path string) (*State, error) {
	var s State
	if err := yaml.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	config.DefaultPorts(s.Base)
	return &s, nil
}

// SaveState writes the state encrypted and atomically, readable by the
// owner only.
func SaveState(path string, store *config.Store, s *State) error {
	data, err := config.Marshal(s)
	if err != nil {
		return err
	}
	sealed, err := store.Seal(stateMagic, data)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(path, sealed)
}

// MigrateState encrypts the plaintext state of an older version next to
// the config file of store, unless an encrypted one is there already, and
// removes the plaintext. A state that cannot be read is dropped: the next
// sync then merges without it and loses nothing.
func MigrateState(store *config.Store) error {
	legacy := LegacyStatePath(store.Path)
	data, err := os.ReadFile(legacy)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	path := StatePath(store.Path)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		if st, err := parseState(data, legacy); err == nil {
			if err := SaveState(path, store, st); err != nil {
				return err
			}
			if _, err := LoadState(path, store); err != nil {
				return err
			}
		}
	}
	return config.RemoveIfExists(legacy)
}
