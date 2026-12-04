package term

import (
	"io"
	"testing"
)

func TestWriteSplitUTF8AndColors(t *testing.T) {
	tm := New(io.Discard, 10, 3)
	s := "\x1b[31mä€\x1b[0m"
	b := []byte(s)
	// Feed byte by byte so multi-byte runes are split across writes.
	for i := range b {
		tm.Write(b[i : i+1])
	}
	var snap Snapshot
	tm.Snapshot(&snap, 0)
	if snap.At(0, 0).Char != 'ä' || snap.At(1, 0).Char != '€' {
		t.Fatalf("got %q %q", snap.At(0, 0).Char, snap.At(1, 0).Char)
	}
	if snap.At(0, 0).FG != tm.Palette.ANSI[1] {
		t.Errorf("fg = %v", snap.At(0, 0).FG)
	}
	if snap.CursorX != 2 || snap.CursorY != 0 {
		t.Errorf("cursor %d,%d", snap.CursorX, snap.CursorY)
	}
}

func TestResizeAndAppCursor(t *testing.T) {
	tm := New(io.Discard, 10, 3)
	tm.Write([]byte("\x1b[?1h"))
	tm.Resize(40, 12)
	var snap Snapshot
	tm.Snapshot(&snap, 0)
	if snap.Cols != 40 || snap.Rows != 12 || len(snap.Cells) != 480 || !snap.AppCursor {
		t.Fatalf("%+v", snap)
	}
}

func snapAfter(t *testing.T, cols, rows int, s string) *Snapshot {
	t.Helper()
	tm := New(io.Discard, cols, rows)
	tm.Write([]byte(s))
	var snap Snapshot
	tm.Snapshot(&snap, 0)
	return &snap
}

func TestWideCharTakesTwoCells(t *testing.T) {
	s := snapAfter(t, 10, 2, "📖 x你y")
	c0, c1 := s.At(0, 0), s.At(1, 0)
	if c0.Char != '📖' || !c0.Wide || c0.Cont || !c1.Cont || c1.Wide {
		t.Fatalf("cells 0,1 = %+v %+v", c0, c1)
	}
	if s.At(2, 0).Char != ' ' || s.At(3, 0).Char != 'x' {
		t.Errorf("x at wrong column: %q %q", s.At(2, 0).Char, s.At(3, 0).Char)
	}
	if !s.At(4, 0).Wide || !s.At(5, 0).Cont || s.At(6, 0).Char != 'y' {
		t.Errorf("CJK cells: %+v %+v %+v", s.At(4, 0), s.At(5, 0), s.At(6, 0))
	}
	if s.CursorX != 7 {
		t.Errorf("cursor x = %d, want 7", s.CursorX)
	}
}

func TestZeroWidthRunesCombine(t *testing.T) {
	s := snapAfter(t, 10, 2, "☸️ x́")
	if c := s.At(0, 0); c.Char != '☸' || c.Comb != "️" || c.Wide {
		t.Fatalf("cell 0 = %+v", c)
	}
	if c := s.At(2, 0); c.Char != 'x' || c.Text() != "x́" {
		t.Errorf("cell 2 = %+v", c)
	}
	if s.CursorX != 3 {
		t.Errorf("cursor x = %d, want 3", s.CursorX)
	}
	// After a wide character the mark attaches to its lead cell.
	s = snapAfter(t, 10, 2, "👍‍z")
	if c := s.At(0, 0); c.Comb != "‍" || s.At(2, 0).Char != 'z' {
		t.Errorf("cells = %+v %+v", c, s.At(2, 0))
	}
}

func TestWideCharWrapsAtRightEdge(t *testing.T) {
	s := snapAfter(t, 5, 3, "abcd💿e")
	if s.At(4, 0).Char != ' ' || s.At(4, 0).Wide {
		t.Errorf("last column = %+v", s.At(4, 0))
	}
	if !s.At(0, 1).Wide || s.At(0, 1).Char != '💿' || s.At(2, 1).Char != 'e' {
		t.Errorf("row 1 = %+v %+v", s.At(0, 1), s.At(2, 1))
	}
	// Ending exactly at the edge waits for the next character to wrap.
	s = snapAfter(t, 5, 3, "abc💿e")
	if !s.At(3, 0).Wide || s.At(0, 1).Char != 'e' {
		t.Errorf("edge = %+v, next row %q", s.At(3, 0), s.At(0, 1).Char)
	}
}

func TestOverwriteHalfOfWideChar(t *testing.T) {
	// Write into the second column of the emoji.
	s := snapAfter(t, 10, 2, "📖ab\x1b[1;2HX")
	if c := s.At(0, 0); c.Char != ' ' || c.Wide {
		t.Errorf("lead not blanked: %+v", c)
	}
	if c := s.At(1, 0); c.Char != 'X' || c.Cont {
		t.Errorf("cell 1 = %+v", c)
	}
	// Erase to end of line from the second column.
	s = snapAfter(t, 10, 2, "a📖b\x1b[1;3H\x1b[K")
	if c := s.At(1, 0); c.Char != ' ' || c.Wide {
		t.Errorf("lead not blanked by EL: %+v", c)
	}
	// Delete the first column of the emoji.
	s = snapAfter(t, 10, 2, "a📖b\x1b[1;2H\x1b[P")
	if c := s.At(1, 0); c.Cont || c.Wide || s.At(2, 0).Char != 'b' {
		t.Errorf("after DCH: %+v %+v", c, s.At(2, 0))
	}
}

func TestResizeCutsWideChar(t *testing.T) {
	tm := New(io.Discard, 6, 2)
	tm.Write([]byte("abcd📖"))
	tm.Resize(5, 2)
	var s Snapshot
	tm.Snapshot(&s, 0)
	if c := s.At(4, 0); c.Wide || c.Char != ' ' {
		t.Errorf("cut lead = %+v", c)
	}
}
