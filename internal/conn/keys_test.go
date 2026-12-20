package conn

import (
	"strings"
	"testing"
)

func TestEncodeKeys(t *testing.T) {
	for _, tc := range []struct {
		text      string
		keys      []string
		appCursor bool
		want      string
		err       string
	}{
		{text: "q", want: "q"},
		{text: "a\nb\r\nc", want: "a\rb\rc"},
		{text: "y", keys: []string{"Enter"}, want: "y\r"},
		{keys: []string{"escape", "tab", "backspace", "space", "delete"}, want: "\x1b\t\x7f \x1b[3~"},
		{keys: []string{"page_up", "Page-Down", "f1", "F12"}, want: "\x1b[5~\x1b[6~\x1bOP\x1b[24~"},
		{keys: []string{"up", "down", "right", "left", "home", "end"}, want: "\x1b[A\x1b[B\x1b[C\x1b[D\x1b[H\x1b[F"},
		{keys: []string{"up", "left"}, appCursor: true, want: "\x1bOA\x1bOD"},
		{keys: []string{"ctrl-c", "Ctrl+D", "ctrl-z"}, want: "\x03\x04\x1a"},
		{keys: []string{"enter", "hyper"}, err: `unknown key "hyper"`},
		{keys: []string{"ctrl-1"}, err: "unknown key"},
		{text: "a\x00", err: "NUL"},
		{err: "give text or keys"},
	} {
		got, err := encodeKeys(tc.text, tc.keys, tc.appCursor)
		switch {
		case tc.err != "":
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q %q: %q, %v, want error %q", tc.text, tc.keys, got, err, tc.err)
			}
		case err != nil || string(got) != tc.want:
			t.Errorf("%q %q: %q, %v, want %q", tc.text, tc.keys, got, err, tc.want)
		}
	}
}
