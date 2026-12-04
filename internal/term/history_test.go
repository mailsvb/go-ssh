package term

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go-ssh/internal/term/vt10x"
)

func glyphs(s string, mode int16, fg vt10x.Color) []vt10x.Glyph {
	var out []vt10x.Glyph
	for _, r := range s {
		out = append(out, vt10x.Glyph{Char: r, Mode: mode, FG: fg, BG: vt10x.DefaultBG})
	}
	return out
}

func TestEncodeLineRoundTrip(t *testing.T) {
	line := glyphs("ab", 0, vt10x.DefaultFG)
	line = append(line, glyphs("cd", 1<<2, 3)...)
	line = append(line, vt10x.Glyph{Char: '❤', Comb: "️", FG: 200, BG: 0x123456})
	line = append(line,
		vt10x.Glyph{Char: '你', Mode: 1 << 8, FG: vt10x.DefaultFG, BG: vt10x.DefaultBG},
		vt10x.Glyph{Char: 0, Mode: 1 << 9, FG: vt10x.DefaultFG, BG: vt10x.DefaultBG},
	)
	want := append([]vt10x.Glyph(nil), line...)
	// Trailing default blanks are dropped.
	line = append(line, glyphs("   ", 0, vt10x.DefaultFG)...)
	got := decodeLine(nil, encodeLine(nil, line))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if got := decodeLine(nil, encodeLine(nil, glyphs("    ", 0, vt10x.DefaultFG))); len(got) != 0 {
		t.Errorf("blank line decoded to %d cells", len(got))
	}
}

func lineText(g []vt10x.Glyph) string {
	var sb strings.Builder
	for _, c := range g {
		sb.WriteRune(c.Char)
	}
	return sb.String()
}

func historyFiles(t *testing.T) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(os.TempDir(), "go-ssh-history-*"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestHistorySpillsToFileAndReadsBack(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	h := newHistory()
	h.spillHigh, h.spillLow, h.cacheBytes = 4000, 1000, 2000
	const n = 5000
	for i := range n {
		h.append(glyphs(fmt.Sprintf("line %05d", i), 0, vt10x.Color(i%256)))
		if h.hotBytes > h.spillHigh {
			t.Fatalf("after line %d: %d bytes in memory", i, h.hotBytes)
		}
	}
	if h.len() != n || h.fileLines == 0 || h.file == nil {
		t.Fatalf("len %d, file lines %d", h.len(), h.fileLines)
	}
	if h.hotBytes > h.spillHigh {
		t.Errorf("hot bytes %d", h.hotBytes)
	}
	// Read in an order that crosses blocks back and forth.
	var buf []vt10x.Glyph
	for _, i := range []int{0, n - 1, 1, 257, 256, 255, h.fileLines - 1, h.fileLines, 4000, 3, 2999} {
		buf = h.line(i, buf)
		if want := fmt.Sprintf("line %05d", i); lineText(buf) != want || buf[0].FG != vt10x.Color(i%256) {
			t.Fatalf("line %d = %q fg %d", i, lineText(buf), buf[0].FG)
		}
	}
	for i := range n {
		buf = h.line(i, buf)
		if want := fmt.Sprintf("line %05d", i); lineText(buf) != want {
			t.Fatalf("line %d = %q", i, lineText(buf))
		}
		if h.cacheUsed > h.cacheBytes+blockLines*20 {
			t.Fatalf("cache holds %d bytes", h.cacheUsed)
		}
	}
	h.close()
	if m := historyFiles(t); len(m) != 0 {
		t.Errorf("history files left: %v", m)
	}
}

func TestHistoryReadAfterMoreSpills(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	h := newHistory()
	h.spillHigh, h.spillLow = 3000, 500
	var buf []vt10x.Glyph
	for i := range 2000 {
		h.append(glyphs(fmt.Sprintf("%d", i), 0, vt10x.DefaultFG))
		// Reading the newest file line caches a partial block, which must
		// not hide lines written to that block by the next spill.
		if h.fileLines > 0 {
			buf = h.line(h.fileLines-1, buf)
			if want := fmt.Sprintf("%d", h.fileLines-1); lineText(buf) != want {
				t.Fatalf("line %d = %q", h.fileLines-1, lineText(buf))
			}
		}
	}
	for i := range 2000 {
		if buf = h.line(i, buf); lineText(buf) != fmt.Sprintf("%d", i) {
			t.Fatalf("line %d = %q", i, lineText(buf))
		}
	}
	h.close()
}

func TestSnapshotScrollsIntoHistory(t *testing.T) {
	tm := New(io.Discard, 10, 3)
	defer tm.Close()
	tm.Write([]byte("a\r\nb\r\n\x1b[31mc\x1b[m\r\nd\r\ne"))
	// Screen: c d e; history: a b.
	if n := tm.HistoryLines(); n != 2 {
		t.Fatalf("history lines = %d", n)
	}
	rows := func(s *Snapshot) string {
		var out []string
		for y := range s.Rows {
			out = append(out, string(s.At(0, y).Char))
		}
		return strings.Join(out, "")
	}
	var s Snapshot
	tm.Snapshot(&s, 0)
	if rows(&s) != "cde" || !s.CursorVisible || s.CursorY != 2 {
		t.Fatalf("live: %q cursor %v %d", rows(&s), s.CursorVisible, s.CursorY)
	}
	tm.Snapshot(&s, 1)
	if rows(&s) != "bcd" || s.Scroll != 1 || s.CursorVisible {
		t.Fatalf("scroll 1: %q scroll %d cursor %v", rows(&s), s.Scroll, s.CursorVisible)
	}
	if s.At(0, 1).FG != tm.Palette.ANSI[1] {
		t.Errorf("red screen row lost its color after shifting")
	}
	tm.Snapshot(&s, 99)
	if rows(&s) != "abc" || s.Scroll != 2 || s.HistoryLines != 2 {
		t.Fatalf("scroll max: %q scroll %d", rows(&s), s.Scroll)
	}
	if s.At(5, 0).Char != ' ' || s.At(5, 0).BG != tm.Palette.BG {
		t.Errorf("history row not padded with blanks")
	}
	// The alternate screen shows no history.
	tm.Write([]byte("\x1b[?1049h"))
	tm.Snapshot(&s, 2)
	if s.Scroll != 0 || !s.AltScreen {
		t.Errorf("alt screen scroll %d", s.Scroll)
	}
}

func TestScrolledColorsFromHistory(t *testing.T) {
	tm := New(io.Discard, 10, 2)
	defer tm.Close()
	tm.Write([]byte("\x1b[32mgreen\x1b[m\r\nx\r\ny"))
	var s Snapshot
	tm.Snapshot(&s, 1)
	if s.At(0, 0).Char != 'g' || s.At(0, 0).FG != tm.Palette.ANSI[2] {
		t.Fatalf("history row %+v", s.At(0, 0))
	}
}
