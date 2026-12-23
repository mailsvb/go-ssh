//go:build (darwin && !ios) || windows

package serial

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	bug "go.bug.st/serial"
	"go.bug.st/serial/enumerator"
)

// Supported says whether this platform can open serial devices: macOS and
// Windows can, phones and tablets cannot.
const Supported = true

// vidFTDI is the USB vendor ID of FTDI.
const vidFTDI = 0x0403

// List returns the connected devices. With an error it still returns those
// that were found.
func List() ([]Device, error) {
	ports, err := enumerator.GetDetailedPortsList()
	var list []found
	for _, p := range ports {
		if p.Name == "" || internalPort(p.Name) {
			continue
		}
		f := found{port: p.Name, isUSB: p.IsUSB, product: p.Product, manufacturer: p.Manufacturer}
		if p.IsUSB {
			vid, err1 := strconv.ParseUint(p.VID, 16, 16)
			pid, err2 := strconv.ParseUint(p.PID, 16, 16)
			f.isUSB = err1 == nil && err2 == nil
			f.vid, f.pid = uint16(vid), uint16(pid)
			f.serial = usbSerial(f.vid, p.SerialNumber, onWindows)
		}
		list = append(list, f)
	}
	raw, rawErr := listFTDI()
	return devices(append(list, raw...)), errors.Join(err, rawErr)
}

// internalPort reports whether name is a port macOS always has, with nothing
// connected to it.
func internalPort(name string) bool {
	switch strings.TrimPrefix(name, "/dev/cu.") {
	case "Bluetooth-Incoming-Port", "debug-console", "wlan-debug":
		return true
	}
	return false
}

// usbSerial returns the serial number of a USB device. FTDI's Windows driver
// adds a letter for the port of the chip, A to D, which would make the ID
// differ from the one on other systems.
func usbSerial(vid uint16, s string, windows bool) string {
	if n := len(s); windows && vid == vidFTDI && n > 1 && s[n-1] >= 'A' && s[n-1] <= 'D' {
		return s[:n-1]
	}
	return s
}

// Open opens d with the settings s.
func Open(d Device, s Settings) (io.ReadWriteCloser, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	if d.Port == "" {
		return openFTDI(d.usb, s)
	}
	mode := &bug.Mode{BaudRate: s.Baud, DataBits: s.DataBits}
	switch s.Parity {
	case ParityEven:
		mode.Parity = bug.EvenParity
	case ParityOdd:
		mode.Parity = bug.OddParity
	}
	if s.StopBits == 2 {
		mode.StopBits = bug.TwoStopBits
	}
	p, err := bug.Open(d.Port, mode)
	if err != nil {
		return nil, portError(err)
	}
	return osPort{p}, nil
}

// osPort is a port of the operating system.
type osPort struct{ bug.Port }

func (p osPort) Read(b []byte) (int, error) {
	n, err := p.Port.Read(b)
	if err != nil {
		// Close is not told apart: who closes the port knows.
		err = fmt.Errorf("%w (%v)", ErrDisconnected, err)
	}
	return n, err
}

// Write sends all of b; the port may take only a part at a time.
func (p osPort) Write(b []byte) (int, error) {
	sent := 0
	for sent < len(b) {
		n, err := p.Port.Write(b[sent:])
		sent += max(n, 0)
		if err != nil {
			return sent, err
		}
		if n <= 0 {
			return sent, io.ErrShortWrite
		}
	}
	return sent, nil
}

func portError(err error) error {
	var pe *bug.PortError
	if errors.As(err, &pe) {
		switch pe.Code() {
		case bug.PortBusy:
			return ErrBusy
		case bug.PermissionDenied:
			return ErrPermission
		case bug.PortNotFound:
			return ErrNotFound
		}
	}
	return err
}
