package vt10x

import (
	"io"
	"strings"
	"testing"
)

func extractStr(term Terminal, x0, x1, row int) string {
	var s []rune
	for i := x0; i <= x1; i++ {
		attr := term.Cell(i, row)
		s = append(s, attr.Char)
	}
	return string(s)
}

func TestPlainChars(t *testing.T) {
	term := New()
	expected := "Hello world!"
	_, err := term.Write([]byte(expected))
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	actual := extractStr(term, 0, len(expected)-1, 0)
	if expected != actual {
		t.Fatal(actual)
	}
}

func TestNewline(t *testing.T) {
	term := New()
	expected := "Hello world!\n...and more."
	_, err := term.Write([]byte("\033[20h")) // set CRLF mode
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	_, err = term.Write([]byte(expected))
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}

	split := strings.Split(expected, "\n")
	actual := extractStr(term, 0, len(split[0])-1, 0)
	actual += "\n"
	actual += extractStr(term, 0, len(split[1])-1, 1)
	if expected != actual {
		t.Fatal(actual)
	}

	// A newline with a color set should not make the next line that color,
	// which used to happen if it caused a scroll event.
	st := (term.(*terminal))
	st.moveTo(0, st.rows-1)
	_, err = term.Write([]byte("\033[1;37m\n$ \033[m"))
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	cur := term.Cursor()
	attr := term.Cell(cur.X, cur.Y)
	if attr.FG != DefaultFG {
		t.Fatal(st.cur.X, st.cur.Y, attr.FG, attr.BG)
	}
}

func newRecorder(cols, rows int) (Terminal, *[]string) {
	var saved []string
	term := New(WithSize(cols, rows), WithScrollOut(func(l []Glyph) {
		var s []rune
		for _, g := range l {
			s = append(s, g.Char)
		}
		saved = append(saved, strings.TrimRight(string(s), " "))
	}))
	return term, &saved
}

func TestScrollOut(t *testing.T) {
	term, saved := newRecorder(10, 3)
	term.Write([]byte("a\r\nb\r\nc\r\nd\r\ne"))
	if got := strings.Join(*saved, ","); got != "a,b" {
		t.Fatalf("saved %q", got)
	}
	// DL and a scroll region below the top line don't save.
	term.Write([]byte("\x1b[1;1H\x1b[M"))
	term.Write([]byte("\x1b[2;3r\x1b[3;1H\n\n"))
	if got := strings.Join(*saved, ","); got != "a,b" {
		t.Fatalf("after DL/region: %q", got)
	}
}

func TestScrollOutAltScreen(t *testing.T) {
	term, saved := newRecorder(10, 3)
	term.Write([]byte("\x1b[?1049h1\r\n2\r\n3\r\n4\x1b[2J\x1b[?1049l"))
	if len(*saved) != 0 {
		t.Fatalf("alt screen saved %q", *saved)
	}
}

func TestScrollOutClearAndResize(t *testing.T) {
	term, saved := newRecorder(10, 4)
	term.Write([]byte("a\r\nb\r\n\x1b[H\x1b[2J"))
	if got := strings.Join(*saved, ","); got != "a,b" {
		t.Fatalf("after clear: %q", got)
	}
	*saved = nil
	term.Write([]byte("1\r\n2\r\n3\r\n4"))
	term.Resize(10, 2) // cursor on row 4: rows 1 and 2 slide out
	if got := strings.Join(*saved, ","); got != "1,2" {
		t.Fatalf("after resize: %q", got)
	}
}

func TestReset(t *testing.T) {
	for _, size := range [][2]int{{20, 4}, {4, 20}} {
		cols, rows := size[0], size[1]
		fill := strings.Repeat("x", cols*rows)
		for _, c := range []struct{ name, in string }{
			{"main screen", fill},
			{"alternate screen", fill + "\x1b[?1049h\x1b[H" + fill},
		} {
			term := New(WithSize(cols, rows))
			term.Write([]byte(c.in + "\x1bc"))
			blank := strings.Repeat("|", rows-1)
			checkScreen(t, c.name, term, blank, 0, 0)
			if term.Mode()&ModeAltScreen != 0 {
				t.Errorf("%s: still on the alternate screen", c.name)
			}
			// The other screen must not hold old text either.
			term.Write([]byte("\x1b[?1049h"))
			checkScreen(t, c.name+", other screen", term, blank, 0, 0)
		}
	}
}
