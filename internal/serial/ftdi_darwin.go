//go:build darwin && !ios

package serial

/*
#cgo LDFLAGS: -framework CoreFoundation -framework IOKit
#include <IOKit/IOReturn.h>
#include <IOKit/usb/USB.h>
#include <stdlib.h>
#include "ftdi_darwin.h"

// The macros use casts that cgo cannot evaluate.
static const int gossh_timeout = kIOUSBTransactionTimeout;
static const int gossh_exclusive = kIOReturnExclusiveAccess;
static const int gossh_noDevice = kIOReturnNoDevice;
static const int gossh_notPermitted = kIOReturnNotPermitted;
*/
import "C"

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"unsafe"
)

// This file drives FTDI's converters that macOS has no driver for. Its own
// takes only FTDI's standard product IDs, so a converter whose maker gave it
// another one gets no /dev/cu.… port. No program has to be installed or run
// as root for this: any app may open a USB interface no driver uses.

const (
	ftdiReadMS  = 500    // the chip answers every ftdiLatencyMS
	ftdiWriteMS = 10_000 // a write waits for the slow line behind it

	// ftdiMaxErrors is how many reads in a row must fail for the device to
	// count as gone. An unplugged one fails them all at once.
	ftdiMaxErrors = 5
)

// listFTDI returns the FTDI converters without a serial port.
func listFTDI() ([]found, error) {
	infos := make([]C.gossh_ftdi_info, 64)
	n := C.gossh_ftdi_list(&infos[0], C.int(len(infos)))
	if n < 0 {
		return nil, errors.New("cannot list the USB devices")
	}
	var list []found
	for i := range infos[:n] {
		d := &infos[i]
		list = append(list, found{
			usb: uint64(d.entry), isUSB: true, vid: uint16(d.vid), pid: uint16(d.pid), order: int(d.itf),
			serial: C.GoString(&d.serial[0]), product: C.GoString(&d.product[0]), manufacturer: C.GoString(&d.vendor[0]),
		})
	}
	return list, nil
}

// ftdiPort is an open converter.
type ftdiPort struct {
	d *C.gossh_ftdi // in C memory, as calls that block hold on to it
	// use is held for reading by the calls that use d, and for writing to
	// close it.
	use    sync.RWMutex
	closed atomic.Bool
	buf    []byte // of a USB transfer
	rest   []byte // part of buf that Read has yet to return
	chunk  int    // bytes per transfer of Write
}

func openFTDI(entry uint64, s Settings) (io.ReadWriteCloser, error) {
	d := (*C.gossh_ftdi)(C.calloc(1, C.sizeof_gossh_ftdi))
	if r := C.gossh_ftdi_open(C.uint64_t(entry), d); r != 0 {
		C.free(unsafe.Pointer(d))
		return nil, ftdiError("open the device", r)
	}
	p := &ftdiPort{d: d}
	if err := p.setup(s); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *ftdiPort) setup(s Settings) error {
	ch := uint16(p.d.channel)
	value, index, err := ftdiDivisor(s.Baud, uint16(p.d.version), ch)
	if err != nil {
		return err
	}
	control := func(request uint8, value, index uint16) C.int {
		return C.gossh_ftdi_control(p.d, C.uint8_t(request), C.uint16_t(value), C.uint16_t(index))
	}
	if r := control(ftdiReset, 0, ch); r != 0 {
		return ftdiError("reset the device", r)
	}
	control(ftdiBitMode, 0, ch) // the oldest chips have no other mode to leave
	for _, q := range []struct {
		what         string
		request      uint8
		value, index uint16
	}{
		{"set the latency", ftdiLatency, ftdiLatencyMS, ch},
		{"set the baud rate", ftdiBaudRate, value, index},
		{"set the data format", ftdiData, ftdiFraming(s), ch},
		{"turn off flow control", ftdiFlowCtrl, 0, ch},
		{"set DTR and RTS", ftdiModemCtrl, ftdiDTRRTSHigh, ch},
		{"clear the receive buffer", ftdiReset, ftdiPurgeRX, ch},
		{"clear the send buffer", ftdiReset, ftdiPurgeTX, ch},
	} {
		if r := control(q.request, q.value, q.index); r != 0 {
			return ftdiError(q.what, r)
		}
	}
	// A read ends when it is full or the line pauses. About 20 ms of data per
	// read keeps steady output flowing to the screen.
	packet := int(p.d.packet)
	p.buf = make([]byte, min(max(s.Baud/10/50/packet, 1)+1, 256)*packet)
	p.chunk = 512
	if s.Baud < 9600 {
		p.chunk = 64 // so that it gets out within ftdiWriteMS
	}
	return nil
}

// Read waits for data. Only one goroutine may read.
func (p *ftdiPort) Read(b []byte) (int, error) {
	p.use.RLock()
	defer p.use.RUnlock()
	failed := 0
	for len(p.rest) == 0 {
		if p.closed.Load() {
			return 0, errClosed
		}
		n := C.uint32_t(len(p.buf))
		r := C.gossh_ftdi_read(p.d, unsafe.Pointer(&p.buf[0]), &n, ftdiReadMS)
		switch {
		case r == C.gossh_timeout:
			continue
		case p.closed.Load():
			return 0, errClosed
		case r != 0:
			failed++
			if r == C.gossh_noDevice || failed >= ftdiMaxErrors {
				return 0, fmt.Errorf("%w (USB error %#x)", ErrDisconnected, uint32(r))
			}
			C.gossh_ftdi_recover(p.d)
			continue
		}
		failed = 0
		p.rest = p.buf[:ftdiPayload(p.buf[:n], int(p.d.packet))]
	}
	n := copy(b, p.rest)
	p.rest = p.rest[n:]
	return n, nil
}

// Write sends b.
func (p *ftdiPort) Write(b []byte) (int, error) {
	p.use.RLock()
	defer p.use.RUnlock()
	sent := 0
	for sent < len(b) {
		if p.closed.Load() {
			return sent, errClosed
		}
		c := b[sent:min(sent+p.chunk, len(b))]
		if r := C.gossh_ftdi_write(p.d, unsafe.Pointer(&c[0]), C.uint32_t(len(c)), ftdiWriteMS); r != 0 {
			return sent, ftdiError("send", r)
		}
		sent += len(c)
	}
	return sent, nil
}

// Close ends running reads and writes and gives the device back.
func (p *ftdiPort) Close() error {
	if p.closed.Swap(true) {
		return nil
	}
	C.gossh_ftdi_abort(p.d)
	p.use.Lock()
	defer p.use.Unlock()
	C.gossh_ftdi_close(p.d)
	C.free(unsafe.Pointer(p.d))
	p.d = nil
	return nil
}

func ftdiError(what string, r C.int) error {
	switch r {
	case C.gossh_exclusive:
		return ErrBusy
	case C.gossh_noDevice:
		return ErrNotFound
	case C.gossh_notPermitted:
		return ErrPermission
	}
	return fmt.Errorf("cannot %s (USB error %#x)", what, uint32(r))
}
