package term

import (
	"io"
	"strings"
	"testing"
)

func TestResetModes(t *testing.T) {
	for name, in := range map[string]string{
		"main screen":       "",
		"alternate screen":  "\x1b[?1049h\x1b[2J\x1b[Hvim",
		"modes":             "\x1b[?1h\x1b[?25l\x1b[2;3r\x1b[31;7m\x1b(0\x1b[?7l\x1b[4;1H",
		"cut escape":        "\x1b[3",
		"cut title":         "\x1b]0;some tit",
		"cut UTF-8":         "\xe2\x82",
		"cut directory":     "\x1b]7;file://h/tm",
		"alternate, hidden": "\x1b[?1049h\x1b[?25l\x1b[?1h",
	} {
		t.Run(name, func(t *testing.T) {
			tm := New(io.Discard, 20, 4)
			defer tm.Close()
			io.WriteString(tm, "one\r\ntwo\r\nthree\r\nfour\r\nfive"+in)
			tm.ResetModes()
			io.WriteString(tm, "\r\nqx\x1b[K")

			var s Snapshot
			tm.Snapshot(&s, 0)
			if s.AltScreen || s.AppCursor || !s.CursorVisible {
				t.Errorf("alt %v, app cursor %v, cursor visible %v", s.AltScreen, s.AppCursor, s.CursorVisible)
			}
			c := s.At(0, s.CursorY)
			if c.Char != 'q' || c.FG != tm.Palette.FG || c.BG != tm.Palette.BG {
				t.Errorf("cell %+v", c)
			}
			var b strings.Builder
			tm.WriteText(&b)
			if got := b.String(); !strings.HasPrefix(got, "one\ntwo\nthree\nfour\n") || strings.Contains(got, "vim") || !strings.Contains(got, "qx") {
				t.Errorf("text %q", got)
			}
		})
	}
}
