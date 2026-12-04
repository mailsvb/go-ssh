package ui

import (
	"errors"
	"testing"
)

func TestDecodeEditable(t *testing.T) {
	for _, c := range []struct {
		in   string
		txt  string
		crlf bool
		err  error
	}{
		{"", "", false, nil},
		{"a\nb\n", "a\nb\n", false, nil},
		{"a\r\nb\r\n", "a\nb\n", true, nil},
		{"a\r\nb\nc\r\n", "a\nb\nc\n", true, nil}, // mostly CRLF
		{"a\nb\nc\r\n", "a\nb\nc\r\n", false, nil}, // mostly LF: left alone
		{"\xef\xbb\xbfbom\n", "\xef\xbb\xbfbom\n", false, nil},
		{"bin\x00ary", "", false, errNotText},
		{"latin\xe9", "", false, errNotText},
	} {
		txt, crlf, err := decodeEditable([]byte(c.in))
		if txt != c.txt || crlf != c.crlf || !errors.Is(err, c.err) {
			t.Errorf("decodeEditable(%q) = %q, %v, %v; want %q, %v, %v", c.in, txt, crlf, err, c.txt, c.crlf, c.err)
		}
		if err == nil {
			if back := string(encodeEditable(txt, crlf)); c.in != "a\r\nb\nc\r\n" && back != c.in {
				t.Errorf("round trip of %q gave %q", c.in, back)
			}
		}
	}
	if got := string(encodeEditable("a\nb", true)); got != "a\r\nb" {
		t.Errorf("encode CRLF = %q", got)
	}
}
