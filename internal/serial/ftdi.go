//go:build (darwin && !ios) || windows

package serial

import (
	"fmt"
	"math"
)

// Requests of FTDI's chips.
const (
	ftdiReset      = 0
	ftdiModemCtrl  = 1
	ftdiFlowCtrl   = 2
	ftdiBaudRate   = 3
	ftdiData       = 4
	ftdiLatency    = 9
	ftdiBitMode    = 11
	ftdiPurgeRX    = 1 // values of ftdiReset
	ftdiPurgeTX    = 2
	ftdiDTRRTSHigh = 0x0303

	// ftdiStatusLen is how many bytes of modem and line status start every
	// packet the chip sends.
	ftdiStatusLen = 2
	// ftdiLatencyMS is after how long the chip sends a packet that is not
	// full. It also sends an empty one that often.
	ftdiLatencyMS = 16
)

// ftdiDivisor returns the value and index of the request that sets the baud
// rate of a chip of the given version (bcdDevice). channel counts the ports
// of the chip from 1.
func ftdiDivisor(baud int, version uint16, channel uint16) (value, index uint16, err error) {
	clock, fast := 3_000_000, false
	switch version {
	case 0x0700, 0x0800, 0x0900, 0x2800, 0x2900, 0x3000, 0x3100, 0x3200, 0x3300, 0x3600:
		// The Hi-Speed chips have a faster clock too, which cannot go as low.
		if baud >= 1200 {
			clock, fast = 12_000_000, true
		}
	}
	if baud > clock || baud <= clock>>14 {
		return 0, 0, fmt.Errorf("the device cannot do %d baud", baud)
	}
	// The divisor counts in eighths, which have a code of their own.
	eighths := (8*clock + baud/2) / baud
	if eighths > 8 && eighths < 16 {
		eighths = (eighths + 2) / 4 * 4 // between 1 and 2 there is only 1.5
	}
	real := float64(8*clock) / float64(eighths)
	if math.Abs(real-float64(baud))/float64(baud) > 0.03 {
		return 0, 0, fmt.Errorf("the device cannot do %d baud, the closest is %.0f", baud, real)
	}
	div := uint32(eighths>>3) | [8]uint32{0, 3, 2, 4, 1, 5, 6, 7}[eighths&7]<<14
	switch div {
	case 1: // clock / 1
		div = 0
	case 0x4001: // clock / 1.5
		div = 1
	}
	if fast {
		div |= 0x20000
	}
	value, index = uint16(div), uint16(div>>16)
	if version == 0x0500 || version >= 0x0700 {
		index = index<<8 | channel
	}
	return value, index, nil
}

// ftdiFraming returns the value of the request that sets data bits, parity
// and stop bits.
func ftdiFraming(s Settings) uint16 {
	v := uint16(s.DataBits)
	switch s.Parity {
	case ParityOdd:
		v |= 1 << 8
	case ParityEven:
		v |= 2 << 8
	}
	if s.StopBits == 2 {
		v |= 2 << 11
	}
	return v
}

// ftdiPayload moves the data of the packets in b together, without the
// status that starts each, and returns its length.
func ftdiPayload(b []byte, packet int) int {
	n := 0
	for at := 0; at < len(b); at += packet {
		end := min(at+packet, len(b))
		if end-at > ftdiStatusLen {
			n += copy(b[n:], b[at+ftdiStatusLen:end])
		}
	}
	return n
}
