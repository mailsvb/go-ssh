package ui

import (
	"bytes"
	"testing"
)

func TestCtrlBytes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []byte
	}{
		{"c", []byte{0x03}},
		{"C", []byte{0x03}},
		{"a", []byte{0x01}},
		{"z", []byte{0x1a}},
		{"[", []byte{0x1b}},
		{"\\", []byte{0x1c}},
		{"_", []byte{0x1f}},
		{" ", []byte{0x00}},
		{"?", []byte{0x7f}},
		{"dx", []byte{0x04, 'x'}}, // only the first character
		{"1", []byte("1")},        // no control character: unchanged
		{"ä", []byte("ä")},
		{"", nil},
	} {
		if got := ctrlBytes(tc.in); !bytes.Equal(got, tc.want) {
			t.Errorf("ctrlBytes(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
