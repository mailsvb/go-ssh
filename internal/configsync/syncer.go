package configsync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.yaml.in/yaml/v4"

	"go-ssh/internal/config"
)

// payload is the plaintext of the remote file.
type payload struct {
	Version     int                 `yaml:"version"`
	Connections []config.Connection `yaml:"connections"`
	// View is config.Config.View. Older versions leave it out.
	View string `yaml:"view,omitempty"`
}

const payloadVersion = 1

// attempts is how often a sync starts over when another device wrote the
// remote file between reading and writing it.
const attempts = 3

// Result is the outcome of a sync.
type Result struct {
	// Connections is the merged list, which the device should now store.
	Connections []config.Connection
	// View is the merged view setting.
	View string
	// Uploaded says the remote file was written.
	Uploaded bool
	// Conflicts lists the fields both sides changed; the local value won.
	Conflicts []Conflict
	// State is the new sync state, to be saved once Connections are stored.
	State *State
	// Rekeyed says the remote file was opened with the legacy passphrase
	// and written again with the password.
	Rekeyed bool
}

// Sync merges the local connections and view setting with the remote file and writes the
// result back if the remote file lacks anything. password is the app
// password, which encrypts the remote file. If the file opens only with
// one of s.LegacyPassphrases, it is written again with password. st is the state of
// the last sync; it is not changed. The remote file is never written when
// it cannot be decrypted. On success the remote file opens with password,
// so the legacy passphrases are no longer needed.
func Sync(ctx context.Context, s config.SyncSettings, password string, local []config.Connection, view string, st *State) (*Result, error) {
	if !s.Enabled() {
		return nil, errors.New("sync is not set up")
	}
	c, err := newClient(s)
	if err != nil {
		return nil, err
	}
	var base []config.Connection
	var baseView string
	if st != nil && st.URL == s.URL {
		base, baseView = st.Base, st.BaseView
	}
	for range attempts {
		data, etag, err := c.get(ctx)
		if err != nil {
			return nil, err
		}
		var remote []config.Connection
		var remoteView string
		var salt []byte
		rekey := false
		if data != nil {
			plain, sl, err := Open(data, password)
			for _, old := range s.LegacyPassphrases {
				if !errors.Is(err, ErrDecrypt) || old == password {
					continue
				}
				plain, _, err = Open(data, old)
				sl, rekey = nil, err == nil // a new salt for the new password
			}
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
			remote, remoteView, salt = p.Connections, p.View, sl
		}

		merged, conflicts := Merge(base, local, remote)
		mergedView := MergeView(baseView, view, remoteView)
		res := &Result{Connections: merged, View: mergedView, Conflicts: conflicts}
		if data == nil || rekey || !SameSet(merged, remote) || mergedView != remoteView {
			plain, err := config.Marshal(payload{Version: payloadVersion, Connections: merged, View: mergedView})
			if err != nil {
				return nil, err
			}
			sealed, err := Seal(plain, password, salt)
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
			res.Uploaded, res.Rekeyed = true, rekey
		}
		res.State = &State{URL: s.URL, ETag: etag, Synced: time.Now(), Base: config.CloneConnections(merged), BaseView: mergedView}
		return res, nil
	}
	return nil, fmt.Errorf("%w %d times in a row; try again later", ErrConflict, attempts)
}

// MergeView merges the view setting: a change on this device since the last
// sync wins, else the remote value. A remote file without one (written by an
// older version) keeps the local value.
func MergeView(base, local, remote string) string {
	if local != base || remote == "" {
		return local
	}
	return remote
}

// Probe reports whether the remote file opens with password, without
// changing it. A missing remote file opens with any password.
func Probe(ctx context.Context, s config.SyncSettings, password string) error {
	c, err := newClient(s)
	if err != nil {
		return err
	}
	data, _, err := c.get(ctx)
	if err != nil || data == nil {
		return err
	}
	_, _, err = Open(data, password)
	return err
}
