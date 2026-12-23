// Package serial finds the serial devices of this computer, such as
// USB-to-serial converters, and opens them for a terminal.
//
// Most devices have a port of the operating system (/dev/cu.… or COM…). On
// macOS that leaves out FTDI converters with a product ID of their own, which
// no driver of the system takes; those are driven over USB directly, see
// ftdi_darwin.go.
package serial

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
)

var (
	// ErrNotFound means the device is not connected.
	ErrNotFound = errors.New("the device is not connected")
	// ErrBusy means another program has the device open.
	ErrBusy = errors.New("the device is in use by another program")
	// ErrPermission means the user may not open the device.
	ErrPermission = errors.New("no permission to open the device")
	// ErrDisconnected means the device went away while it was open.
	ErrDisconnected = errors.New("the device was disconnected")

	errClosed = errors.New("the port is closed")
)

// Device is a serial device that is connected.
type Device struct {
	// ID names the device across replugging and, for USB devices, across
	// computers: "usb:0403:6001:A50285BI", or "port:COM1" for a port that is
	// not on USB. If several ports would get the same one, the second and
	// later ones end in "#2", "#3" and so on.
	ID string
	// Name is what the device calls itself, or else its port.
	Name string
	// Detail tells devices of the same name apart: the port, or the USB IDs
	// for a device without one, and the serial number.
	Detail string

	// Port is the operating system's name of the port, "" for a device that
	// is driven over USB.
	Port string
	// usb is the handle of the USB interface of a device without a port.
	usb uint64
}

// Settings are how to talk to a device.
type Settings struct {
	Baud     int
	DataBits int    // 7 or 8
	Parity   string // ParityNone, ParityEven or ParityOdd
	StopBits int    // 1 or 2
}

// The values of Settings.Parity.
const (
	ParityNone = "N"
	ParityEven = "E"
	ParityOdd  = "O"
)

// Limits of Settings.Baud. Which rates in between work is up to the device.
const (
	MinBaud = 50
	MaxBaud = 12_000_000
)

// Defaults are the settings most consoles use.
var Defaults = Settings{Baud: 115200, DataBits: 8, Parity: ParityNone, StopBits: 1}

// String renders the settings the usual way, as "115200 8N1".
func (s Settings) String() string {
	return fmt.Sprintf("%d %d%s%d", s.Baud, s.DataBits, s.Parity, s.StopBits)
}

// Check reports what is wrong with s.
func (s Settings) Check() error {
	switch {
	case s.Baud < MinBaud || s.Baud > MaxBaud:
		return fmt.Errorf("the baud rate must be between %d and %d", MinBaud, MaxBaud)
	case s.DataBits != 7 && s.DataBits != 8:
		return errors.New("the data bits must be 7 or 8")
	case s.Parity != ParityNone && s.Parity != ParityEven && s.Parity != ParityOdd:
		return errors.New("the parity must be N, E or O")
	case s.StopBits != 1 && s.StopBits != 2:
		return errors.New("the stop bits must be 1 or 2")
	}
	return nil
}

// Find returns the connected device with the given ID.
func Find(id string) (Device, error) {
	list, err := List()
	if i := slices.IndexFunc(list, func(d Device) bool { return d.ID == id }); i >= 0 {
		return list[i], nil
	}
	if err != nil {
		return Device{}, err
	}
	return Device{}, ErrNotFound
}

// found is a device as an enumerator reports it.
type found struct {
	port         string // "" for a device driven over USB
	usb          uint64
	isUSB        bool
	vid, pid     uint16
	serial       string
	product      string
	manufacturer string
	order        int // of the ports of one USB device without port names
}

// devices names what the enumerators found, sorted by ID.
func devices(list []found) []Device {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b found) int {
		if c := comparePorts(a.port, b.port); c != 0 {
			return c
		}
		return a.order - b.order
	})
	seen := make(map[string]int)
	out := make([]Device, 0, len(list))
	for _, f := range list {
		d := Device{Port: f.port, usb: f.usb}
		if f.isUSB {
			d.ID = fmt.Sprintf("usb:%04x:%04x:%s", f.vid, f.pid, f.serial)
		} else {
			d.ID = "port:" + f.port
		}
		seen[d.ID]++
		n := seen[d.ID]
		if n > 1 {
			d.ID += "#" + strconv.Itoa(n)
		}

		d.Name = strings.TrimSpace(f.product)
		short := strings.TrimPrefix(f.port, "/dev/")
		if d.Name == "" {
			d.Name = short
		}
		if d.Name == "" {
			d.Name = "USB serial device"
		}
		var detail []string
		if m := strings.TrimSpace(f.manufacturer); m != "" && !strings.Contains(d.Name, m) {
			detail = append(detail, m)
		}
		switch {
		case f.port == "":
			detail = append(detail, fmt.Sprintf("USB %04x:%04x", f.vid, f.pid))
		case short != d.Name:
			detail = append(detail, short)
		}
		if f.serial != "" && !strings.Contains(short, f.serial) {
			detail = append(detail, f.serial)
		}
		if n > 1 {
			detail = append(detail, "port "+strconv.Itoa(n))
		}
		d.Detail = strings.Join(detail, " · ")
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b Device) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// comparePorts orders port names, COM9 before COM10.
func comparePorts(a, b string) int {
	if len(a) != len(b) && strings.HasPrefix(a, "COM") && strings.HasPrefix(b, "COM") {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

// Session passes on what an open port receives until it ends. It has the
// methods of an SSH shell, so a terminal can use either.
type Session struct {
	port io.ReadWriteCloser
	done chan struct{}
	once sync.Once

	mu  sync.Mutex
	err error // the first one
}

// Start hands what port receives to out, and takes over port.
func Start(port io.ReadWriteCloser, out io.Writer) *Session {
	s := &Session{port: port, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer s.Close()
		buf := make([]byte, 16<<10)
		for {
			n, err := port.Read(buf)
			if n > 0 {
				out.Write(buf[:n])
			}
			if err != nil {
				s.fail(err)
				return
			}
		}
	}()
	return s
}

func (s *Session) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err == nil {
		s.err = err
	}
}

// Write sends p to the device. If that fails, the session ends.
func (s *Session) Write(p []byte) (int, error) {
	n, err := s.port.Write(p)
	if err != nil {
		s.fail(err)
		s.Close()
	}
	return n, err
}

// Resize does nothing: a serial line cannot tell the size of the terminal.
func (s *Session) Resize(cols, rows int) error { return nil }

// Done is closed when the port has ended, closed or disconnected.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err returns why the port ended once Done is closed.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close closes the port.
func (s *Session) Close() error {
	var err error
	s.once.Do(func() { err = s.port.Close() })
	return err
}
