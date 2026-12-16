package vt10x

import (
	"strings"
	"testing"
)

// screen returns the rows without trailing blanks; wrapped rows end in "+".
func screen(term Terminal) string {
	cols, rows := term.Size()
	var out []string
	for y := range rows {
		var sb strings.Builder
		for x := range cols {
			if g := term.Cell(x, y); !g.WideCont() {
				sb.WriteRune(g.Char)
			}
		}
		s := strings.TrimRight(sb.String(), " ")
		if term.Cell(cols-1, y).Wrapped() {
			s += "+"
		}
		out = append(out, s)
	}
	return strings.Join(out, "|")
}

func checkScreen(t *testing.T, name string, term Terminal, want string, x, y int) {
	t.Helper()
	if got := screen(term); got != want {
		t.Errorf("%s: screen %q, want %q", name, got, want)
	}
	if c := term.Cursor(); c.X != x || c.Y != y {
		t.Errorf("%s: cursor %d,%d, want %d,%d", name, c.X, c.Y, x, y)
	}
}

func TestReflow(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		cols, rows int
		want       string
		x, y       int
	}{
		{"narrow", "abcdefgh\r\n$ ", 5, 4, "abcde+|fgh|$|", 2, 2},
		{"cursor in the text", "abcdefgh\x1b[1;7H", 5, 4, "abcde+|fgh||", 1, 1},
		{"cursor after a full row", "abcde", 5, 4, "abcde|||", 4, 0},
		{"widen", "abcdefghijkl\r\n$ ", 20, 4, "abcdefghijkl|$||", 2, 1},
		{"pending wrap", "abcdefghij", 20, 4, "abcdefghij|||", 10, 0},
		{"colored fill", "\x1b[41mab\x1b[K\x1b[m\r\nc", 5, 4, "ab|c||", 1, 1},
		{"colored cursor", "ab\x1b[41m", 20, 4, "ab|||", 2, 0},
		{"blank in the middle", "ab\r\n\r\ncd", 5, 4, "ab||cd|", 2, 2},
		{"fewer rows", "a\r\nb\r\nc\r\nd", 10, 2, "c|d", 1, 1},
		{"empty rows go first", "a\r\nb", 10, 2, "a|b", 1, 1},
	}
	for _, c := range cases {
		term := New(WithSize(10, 4))
		term.Write([]byte(c.in))
		term.Resize(c.cols, c.rows)
		checkScreen(t, c.name, term, c.want, c.x, c.y)
		if c.name == "colored cursor" && term.Cell(15, 2).BG != DefaultBG {
			t.Error("new cells take the cursor's background")
		}
	}
}

func TestPendingWrapAfterReflow(t *testing.T) {
	term := New(WithSize(10, 4))
	term.Write([]byte("abcde"))
	term.Resize(5, 4)
	term.Write([]byte("f"))
	checkScreen(t, "narrow", term, "abcde+|f||", 1, 1)
	// The shell expects the two rows it knows about, and redraws them.
	term.Resize(10, 4)
	checkScreen(t, "wide", term, "abcde+|f||", 1, 1)
	// Once the cursor is elsewhere the line is joined.
	term.Write([]byte("\r\n"))
	term.Resize(12, 4)
	checkScreen(t, "next line", term, "abcdef|||", 0, 1)
}

func TestReflowSavedCursor(t *testing.T) {
	term := New(WithSize(10, 4))
	term.Write([]byte("abcdefgh\x1b7\r\nx"))
	term.Resize(5, 4)
	term.Write([]byte("\x1b8!"))
	checkScreen(t, "restored", term, "abcde+|fgh!|x|", 4, 1)
}

func TestReflowAltScreen(t *testing.T) {
	term := New(WithSize(10, 4))
	term.Write([]byte("abcdefgh\r\n$ \x1b[?1049h\x1b[Hfullscreen\x1b[4;1Hstatus"))
	term.Resize(5, 4)
	checkScreen(t, "alt", term, "fulls|||statu", 4, 3)
	term.Resize(8, 3)
	checkScreen(t, "alt, fewer rows", term, "||statu", 4, 2)
	term.Write([]byte("\x1b[2J\x1b[?1049l"))
	checkScreen(t, "main", term, "abcdefgh|$|", 2, 1)
}

// linesBack is a minimal scrollback: whole lines, as the terminal wants them.
func linesBack(cols, rows int) (Terminal, *[][]Glyph) {
	var saved [][]Glyph
	cont := false
	term := New(WithSize(cols, rows), WithScrollOut(func(l []Glyph) {
		c := l[len(l)-1].Wrapped()
		row := append([]Glyph(nil), l...)
		if cont {
			saved[len(saved)-1] = append(saved[len(saved)-1], row...)
		} else {
			saved = append(saved, row)
		}
		cont = c
	}), WithScrollBack(func() ([]Glyph, bool, bool) {
		if len(saved) == 0 {
			return nil, false, false
		}
		l := saved[len(saved)-1]
		saved, cont = saved[:len(saved)-1], false
		return l, false, true
	}, func() { cont = false }))
	return term, &saved
}

func TestReflowTakesLinesBack(t *testing.T) {
	term, saved := linesBack(10, 3)
	term.Write([]byte("1aaaaaaa\r\n2bbbbbbb\r\n$ "))
	term.Resize(5, 3)
	checkScreen(t, "narrow", term, "2bbbb+|bbb|$", 2, 2)
	if len(*saved) != 1 {
		t.Fatalf("%d lines saved", len(*saved))
	}
	term.Resize(10, 3)
	checkScreen(t, "wide", term, "1aaaaaaa|2bbbbbbb|$", 2, 2)
	term.Resize(10, 1)
	term.Resize(10, 3)
	checkScreen(t, "rows", term, "1aaaaaaa|2bbbbbbb|$", 2, 2)

	// A cleared screen stays clear.
	term.Write([]byte("\x1b[H\x1b[2J$ "))
	term.Resize(20, 5)
	checkScreen(t, "cleared", term, "$||||", 2, 0)
	if len(*saved) != 3 {
		t.Errorf("%d lines saved", len(*saved))
	}
}

func TestTabStopsAfterWidening(t *testing.T) {
	term := New(WithSize(20, 2))
	term.Resize(6, 2)
	term.Resize(40, 2)
	term.Write([]byte("\x1b[1;23H\tx"))
	if c := term.Cell(24, 0); c.Char != 'x' {
		t.Errorf("cell 24 = %q, cursor %d", c.Char, term.Cursor().X)
	}
}
