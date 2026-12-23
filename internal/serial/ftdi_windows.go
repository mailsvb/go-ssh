package serial

import "io"

// The driver of the operating system or of FTDI gives every device a port
// here.

func listFTDI() ([]found, error) { return nil, nil }

func openFTDI(uint64, Settings) (io.ReadWriteCloser, error) { return nil, ErrNotFound }
