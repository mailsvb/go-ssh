package term

import (
	"fmt"
	"io"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"go-ssh/internal/term/vt10x"
)

// allRows returns the text of every row, history and screen, without
// trailing blanks; rows that wrap end with "+".
func allRows(tm *Terminal) []string {
	var s Snapshot
	tm.Lines(&s, 0, 1<<20)
	var out []string
	for y := range s.Rows {
		var sb strings.Builder
		for x := range s.Cols {
			if c := s.At(x, y); !c.Cont && !c.Pad {
				sb.WriteString(c.Text())
			}
		}
		if s.Wraps(y) {
			out = append(out, sb.String()+"+")
		} else {
			out = append(out, strings.TrimRight(sb.String(), " "))
		}
	}
	return out
}

// wrapText is what allRows should return for a line, worked out naively.
func wrapText(line string, cols int) []string {
	var out []string
	row, w := "", 0
	for _, r := range strings.TrimRight(line, " ") {
		rw := 1
		if r >= 0x1100 {
			rw = 2
		}
		if w+rw > cols {
			out = append(out, row+"+")
			row, w = "", 0
		}
		row += string(r)
		w += rw
	}
	return append(out, row)
}

func text(t *testing.T, tm *Terminal) string {
	t.Helper()
	var sb strings.Builder
	if err := tm.WriteText(&sb); err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

func TestNarrowAndWidenRestoresScreen(t *testing.T) {
	tm := New(io.Discard, 40, 6)
	defer tm.Close()
	for i := range 20 {
		fmt.Fprintf(tm, " \x1b[3%dmline %02d\x1b[m some 你好 text to the edge >>>>>>>>>\r\n", i%8, i)
	}
	tm.Write([]byte("nas:~ # \x1b]133;B\x07"))
	var before, after Snapshot
	tm.Snapshot(&before, 3)
	rows := allRows(tm)
	for _, w := range []int{25, 11, 10, 33, 80, 40} {
		tm.Resize(w, 6, 0)
	}
	tm.Snapshot(&after, 3)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("snapshot changed:\n%+v\n%+v", before, after)
	}
	if got := allRows(tm); !reflect.DeepEqual(got, rows) {
		t.Errorf("rows changed:\n%q\n%q", rows, got)
	}
}

// Random output and resizes, compared with wrapping the text naively. With
// odd seeds lines can end in blanks, which may take rows of their own, and a
// resize can come while the cursor is on a wrapped line, which may keep its
// breaks; only the text is compared then.
func TestRandomResizes(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	for seed := range uint64(300) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		cols, rows := 10+rnd.IntN(30), 2+rnd.IntN(8)
		tm := New(io.Discard, cols, rows)
		tm.hist.spillHigh, tm.hist.spillLow = 3000, 1000
		lines := []string{""}
		for step := range 120 {
			switch rnd.IntN(5) {
			case 0:
				if seed%2 == 0 {
					tm.Write([]byte("\r\n"))
					lines = append(lines, "")
				}
				cols, rows = 10+rnd.IntN(30), 2+rnd.IntN(8)
				tm.Resize(cols, rows, 0)
			case 1:
				tm.Write([]byte("\r\n"))
				lines = append(lines, "")
			default:
				var sb strings.Builder
				for range rnd.IntN(40) {
					sb.WriteRune([]rune("abc defg 你好")[rnd.IntN(11)])
				}
				if seed%2 == 0 {
					sb.WriteByte('.')
				}
				fmt.Fprintf(tm, "\x1b[3%dm%s", rnd.IntN(8), sb.String())
				lines[len(lines)-1] += sb.String()
			}
			at := fmt.Sprintf("seed %d step %d, %dx%d", seed, step, cols, rows)
			want := []string{}
			for _, l := range lines {
				want = append(want, wrapText(l, cols)...)
			}
			got := allRows(tm)
			if seed%2 == 0 && (len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want)) {
				t.Fatalf("%s:\ngot  %q\nwant %q", at, got, want)
			}
			var txt strings.Builder
			for _, l := range lines {
				txt.WriteString(strings.TrimRight(l, " ") + "\n")
			}
			if got, want := strings.TrimRight(text(t, tm), "\n"), strings.TrimRight(txt.String(), "\n"); got != want {
				t.Fatalf("%s:\ntext %q\nwant %q", at, got, want)
			}
		}
		tm.Close()
	}
}

func TestResizeKeepsScrolledView(t *testing.T) {
	tm := New(io.Discard, 30, 5)
	defer tm.Close()
	for i := range 600 {
		fmt.Fprintf(tm, "line %03d with some more text\r\n", i)
	}
	var s Snapshot
	tm.Snapshot(&s, 200)
	top := s.At(7, 0).Char
	scroll := 200
	for _, w := range []int{12, 10, 17, 80, 30} {
		var hist int
		scroll, hist = tm.Resize(w, 5, scroll)
		tm.Snapshot(&s, scroll)
		if s.Scroll != scroll || s.HistoryLines != hist || s.At(0, 0).Char != 'l' || s.At(7, 0).Char != top {
			t.Fatalf("width %d: scroll %d, top row starts %q%q", w, scroll, s.At(0, 0).Char, s.At(7, 0).Char)
		}
	}
	if scroll != 200 {
		t.Errorf("scroll %d after returning to the first width", scroll)
	}
}

// The top row is in the middle of a wrapped line.
func TestResizeKeepsScrolledViewInLine(t *testing.T) {
	tm := New(io.Discard, 40, 5)
	defer tm.Close()
	var sb strings.Builder
	for i := range 500 {
		fmt.Fprintf(&sb, "%03d,", i)
	}
	tm.Write([]byte(sb.String() + "\r\n"))
	scroll := 20
	var before, after Snapshot
	tm.Snapshot(&before, scroll)
	for w := 39; w >= 10; w-- {
		scroll, _ = tm.Resize(w, 5, scroll)
	}
	for w := 11; w <= 40; w++ {
		scroll, _ = tm.Resize(w, 5, scroll)
	}
	tm.Snapshot(&after, scroll)
	if scroll != 20 || !reflect.DeepEqual(before, after) {
		t.Errorf("scroll %d, top row starts with %q", scroll, after.At(0, 0).Char)
	}
}

func TestClearedRowEndsHistoryLine(t *testing.T) {
	tm := New(io.Discard, 10, 2)
	defer tm.Close()
	// The line's first row is in the history when the rest is cleared.
	tm.Write([]byte("0123456789abc\r\n\x1b[H\x1b[Jnew\r\nx\r\ny"))
	tm.Resize(20, 2, 0)
	if got := strings.Join(allRows(tm), "|"); got != "0123456789|new|x|y" {
		t.Errorf("got %q", got)
	}
}

func TestVeryLongLine(t *testing.T) {
	tm := New(io.Discard, 100, 5)
	defer tm.Close()
	var sb strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&sb, "%05d,", i)
	}
	tm.Write([]byte(sb.String()))
	for _, w := range []int{33, 77, 10, 100} {
		tm.Resize(w, 5, 0)
		if got := text(t, tm); got != sb.String()+"\n" {
			t.Fatalf("width %d: text changed", w)
		}
	}
	if n := tm.hist.len(); n < 2 || n > 10 {
		t.Errorf("%d pieces", n)
	}
}

func TestHistoryRowLookup(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	h := newHistory()
	defer h.close()
	h.spillHigh, h.spillLow, h.cacheBytes = 9000, 2000, 3000
	h.setWidth(50)
	var lines []string
	for i := range 1500 {
		l := fmt.Sprintf("%04d%s", i, strings.Repeat("x", i%47))
		lines = append(lines, l)
		h.append(glyphs(l, 0, vt10x.DefaultFG))
	}
	check := func() {
		t.Helper()
		v := 0
		for i, l := range lines {
			for off := 0; off < len(l); off += h.cols {
				end := min(off+h.cols, len(l))
				got, wrapped := h.row(v)
				if lineText(got) != l[off:end] || wrapped != (end < len(l)) {
					t.Fatalf("width %d row %d = %q %v, want %q", h.cols, v, lineText(got), wrapped, l[off:end])
				}
				if r := h.rowOf(i, off); r != v {
					t.Fatalf("width %d rowOf(%d, %d) = %d, want %d", h.cols, i, off, r, v)
				}
				v++
			}
		}
		if h.rows() != v {
			t.Fatalf("width %d: %d rows, want %d", h.cols, h.rows(), v)
		}
	}
	for _, w := range []int{50, 10, 23, 200} {
		h.setWidth(w)
		check()
	}
	if h.fileLines == 0 {
		t.Fatal("history did not spill")
	}
	h.setWidth(10)
	for len(h.hot) > 0 {
		l, _, ok := h.pop()
		if want := lines[len(lines)-1]; !ok || lineText(l) != want {
			t.Fatalf("popped %q %v, want %q", lineText(l), ok, want)
		}
		lines = lines[:len(lines)-1]
	}
	check()
	if _, _, ok := h.pop(); ok {
		t.Error("popped a line from the file")
	}
	lines = append(lines, "again")
	h.append(glyphs("again", 0, vt10x.DefaultFG))
	check()
}

func BenchmarkResizeLongHistory(b *testing.B) {
	for _, c := range []struct{ name, line string }{
		{"ascii", strings.Repeat("log line ", 13)},
		{"wide", strings.Repeat("你好 text ", 11)},
	} {
		b.Run(c.name, func(b *testing.B) {
			tm := New(io.Discard, 120, 40)
			defer tm.Close()
			for range 1_000_000 {
				tm.Write([]byte(c.line + "\r\n"))
			}
			for i := 0; b.Loop(); i++ {
				tm.Resize(80+i%40, 40, 0)
			}
		})
	}
}
