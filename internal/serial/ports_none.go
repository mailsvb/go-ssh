//go:build !windows && (!darwin || ios)

package serial

import "io"

// Supported says whether this platform can open serial devices.
const Supported = false

// List returns no devices.
func List() ([]Device, error) { return nil, nil }

// Open always fails.
func Open(Device, Settings) (io.ReadWriteCloser, error) { return nil, ErrNotFound }
