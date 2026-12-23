//go:build (darwin && !ios) || windows

package serial

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"
	"time"
)

// The expected values are those of pyftdi for a chip's first port.
func TestFTDIDivisor(t *testing.T) {
	for _, tc := range []struct {
		version, value, index uint16
		baud                  int
	}{
		{0x0400, 0x2710, 0, 300},
		{0x0400, 0x4138, 0, 9600},
		{0x0400, 0xc034, 0, 57600},
		{0x0400, 0x001a, 0, 115200},
		{0x0600, 0x4006, 0, 460800},
		{0x0600, 0x8003, 0, 921600},
		{0x0600, 0x0001, 0, 2000000},
		{0x0600, 0x0000, 0, 3000000},
		{0x0500, 0x001a, 0x0001, 115200},
		{0x0700, 0x2710, 0x0001, 300},
		{0x0700, 0x04e2, 0x0201, 9600},
		{0x0700, 0x00d0, 0x0301, 57600},
		{0x0700, 0xc068, 0x0201, 115200},
		{0x0700, 0x0004, 0x0201, 3000000},
		{0x1000, 0x001a, 0x0001, 115200},
	} {
		v, i, err := ftdiDivisor(tc.baud, tc.version, 1)
		if err != nil || v != tc.value || i != tc.index {
			t.Errorf("chip %#04x, %d baud: %#04x %#04x %v, want %#04x %#04x", tc.version, tc.baud, v, i, err, tc.value, tc.index)
		}
	}
	for _, baud := range []int{100, 2_600_000, 4_000_000} {
		if v, i, err := ftdiDivisor(baud, 0x0400, 1); err == nil {
			t.Errorf("%d baud accepted: %#04x %#04x", baud, v, i)
		}
	}
}

func TestFTDIFraming(t *testing.T) {
	for want, s := range map[uint16]Settings{
		0x0008: {DataBits: 8, Parity: ParityNone, StopBits: 1},
		0x0207: {DataBits: 7, Parity: ParityEven, StopBits: 1},
		0x1108: {DataBits: 8, Parity: ParityOdd, StopBits: 2},
	} {
		if got := ftdiFraming(s); got != want {
			t.Errorf("%v: %#04x, want %#04x", s, got, want)
		}
	}
}

func TestFTDIPayload(t *testing.T) {
	for in, want := range map[string]string{
		"":                   "",
		"SS":                 "",
		"SSab":               "ab",
		"SSabcdefSSghijklSS": "abcdefghijkl",
		"SSabcdefSSg":        "abcdefg",
	} {
		b := []byte(in)
		if got := string(b[:ftdiPayload(b, 8)]); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestDevices(t *testing.T) {
	list := devices([]found{
		{port: "COM10", isUSB: true, vid: 0x0403, pid: 0x6010, serial: "FT1", product: "Dual"},
		{port: "COM9", isUSB: true, vid: 0x0403, pid: 0x6010, serial: "FT1", product: "Dual"},
		{port: "COM1"},
		{usb: 7, isUSB: true, vid: 0x0403, pid: 0xf3c0, serial: "X1", product: "TTL", manufacturer: "Maker"},
	})
	want := []Device{
		{ID: "port:COM1", Name: "COM1", Port: "COM1"},
		{ID: "usb:0403:6010:FT1", Name: "Dual", Detail: "COM9 · FT1", Port: "COM9"},
		{ID: "usb:0403:6010:FT1#2", Name: "Dual", Detail: "COM10 · FT1 · port 2", Port: "COM10"},
		{ID: "usb:0403:f3c0:X1", Name: "TTL", Detail: "Maker · USB 0403:f3c0 · X1", usb: 7},
	}
	if !slices.Equal(list, want) {
		t.Errorf("got  %+v\nwant %+v", list, want)
	}
}

func TestUSBSerial(t *testing.T) {
	if got := usbSerial(vidFTDI, "AB12CD34A", true); got != "AB12CD34" {
		t.Errorf("FTDI on Windows: %q", got)
	}
	if got := usbSerial(vidFTDI, "AB12CDEA", false); got != "AB12CDEA" {
		t.Errorf("FTDI elsewhere: %q", got)
	}
	if got := usbSerial(0x10c4, "0001A", true); got != "0001A" {
		t.Errorf("other maker: %q", got)
	}
}

// pipePort is a port whose device is the test.
type pipePort struct {
	*io.PipeReader
	writeErr error
}

func (p pipePort) Write(b []byte) (int, error) { return len(b), p.writeErr }

func TestSession(t *testing.T) {
	wait := func(s *Session) error {
		t.Helper()
		select {
		case <-s.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("session did not end")
		}
		return s.Err()
	}

	r, w := io.Pipe()
	var out bytes.Buffer
	s := Start(pipePort{PipeReader: r}, &out)
	w.Write([]byte("hello "))
	w.Write([]byte("world"))
	w.CloseWithError(ErrDisconnected)
	if err := wait(s); !errors.Is(err, ErrDisconnected) || out.String() != "hello world" {
		t.Errorf("unplugged: %v, %q", err, out.String())
	}

	// A device that takes no input any more is as good as gone.
	r, _ = io.Pipe()
	broken := errors.New("broken")
	s = Start(pipePort{PipeReader: r, writeErr: broken}, io.Discard)
	s.Write([]byte("x"))
	if err := wait(s); !errors.Is(err, broken) {
		t.Errorf("failed write: %v", err)
	}
}
