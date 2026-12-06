package configsync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.yaml.in/yaml/v3"

	"go-ssh/internal/config"
)

// payload is the plaintext of the remote file.
type payload struct {
	Version     int                 `yaml:"version"`
	Connections []config.Connection `yaml:"connections"`
}

const payloadVersion = 1

// attempts is how often a sync starts over when another device wrote the
// remote file between reading and writing it.
const attempts = 3

// Result is the outcome of a sync.
type Result struct {
	// Connections is the merged list, which the device should now store.
	Connections []config.Connection
	// Uploaded says the remote file was written.
	Uploaded bool
	// Conflicts lists the fields both sides changed; the local value won.
	Conflicts []Conflict
	// State is the new sync state, to be saved once Connections are stored.
	State *State
}

// Sync merges the local connections with the remote file and writes the
// result back if the remote file lacks anything. st is the state of the
// last sync; it is not changed. The remote file is never written when it
// cannot be decrypted.
func Sync(ctx context.Context, s config.SyncSettings, local []config.Connection, st *State) (*Result, error) {
	if !s.Enabled() {
		return nil, errors.New("sync is not set up")
	}
	c, err := newClient(s)
	if err != nil {
		return nil, err
	}
	var base []config.Connection
	if st != nil && st.URL == s.URL {
		base = st.Base
	}
	for range attempts {
		data, etag, err := c.get(ctx)
		if err != nil {
			return nil, err
		}
		var remote []config.Connection
		var salt []byte
		if data != nil {
			plain, sl, err := Open(data, s.Passphrase)
			if err != nil {
				return nil, err
			}
			var p payload
			if err := yaml.Unmarshal(plain, &p); err != nil {
				return nil, fmt.Errorf("the synced file cannot be read: %w", err)
			}
			if p.Version > payloadVersion {
				return nil, fmt.Errorf("the synced file was written by a newer go-ssh (format %d)", p.Version)
			}
			config.DefaultPorts(p.Connections)
			remote, salt = p.Connections, sl
		}

		merged, conflicts := Merge(base, local, remote)
		res := &Result{Connections: merged, Conflicts: conflicts}
		if data == nil || !SameSet(merged, remote) {
			plain, err := config.Marshal(payload{Version: payloadVersion, Connections: merged})
			if err != nil {
				return nil, err
			}
			sealed, err := Seal(plain, s.Passphrase, salt)
			if err != nil {
				return nil, err
			}
			etag, err = c.put(ctx, sealed, etag)
			if errors.Is(err, ErrConflict) {
				continue
			}
			if err != nil {
				return nil, err
			}
			res.Uploaded = true
		}
		res.State = &State{URL: s.URL, ETag: etag, Synced: time.Now(), Base: config.CloneConnections(merged)}
		return res, nil
	}
	return nil, fmt.Errorf("%w %d times in a row; try again later", ErrConflict, attempts)
}
