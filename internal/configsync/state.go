package configsync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v3"

	"go-ssh/internal/config"
)

// StateFile is kept next to config.yaml. It holds the connections as last
// synced, with their secrets, so it is as private as config.yaml itself.
const StateFile = "sync-state.yaml"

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
}

// StatePath returns the state file belonging to a config file.
func StatePath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), StateFile)
}

// LoadState reads the state; a missing file is an empty state.
func LoadState(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &State{}, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := yaml.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	config.DefaultPorts(s.Base)
	return &s, nil
}

// SaveState writes the state atomically, readable by the owner only.
func SaveState(path string, s *State) error {
	data, err := config.Marshal(s)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(path, data)
}
