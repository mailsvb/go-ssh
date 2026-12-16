package ui

import (
	"io"
	"strings"
	"testing"

	"gioui.org/io/key"

	"go-ssh/internal/term"
)

func snapOf(lines ...string) *term.Snapshot {
	cols := 0
	for _, l := range lines {
		cols = max(cols, len([]rune(l)))
	}
	s := &term.Snapshot{Cols: cols, Rows: len(lines), Cells: make([]term.Cell, cols*len(lines))}
	for y, l := range lines {
		r := []rune(l)
		for x := 0; x < cols; x++ {
			ch := ' '
			if x < len(r) {
				ch = r[x]
			}
			s.Cells[y*cols+x] = term.Cell{Char: ch}
		}
	}
	return s
}

func TestSelectionText(t *testing.T) {
	s := snapOf(
		"hello world",
		"second line",
		"third",
	)
	cases := []struct {
		name string
		r    selRange
		want string
	}{
		{"single row", newRange(cellPos{0, 0}, cellPos{4, 0}), "hello"},
		{"reversed", newRange(cellPos{10, 0}, cellPos{6, 0}), "world"},
		{"multi row", newRange(cellPos{6, 0}, cellPos{5, 1}), "world\nsecond"},
		{"trailing blanks trimmed", newRange(cellPos{0, 1}, cellPos{10, 2}), "second line\nthird"},
		{"blank tail of row", newRange(cellPos{5, 2}, cellPos{10, 2}), ""},
		{"whole line", newRange(cellPos{0, 2}, cellPos{s.Cols - 1, 2}), "third"},
		{"out of range clamped", newRange(cellPos{-3, -1}, cellPos{99, 9}), "hello world\nsecond line\nthird"},
	}
	for _, c := range cases {
		if got := selectionText(s, c.r); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSelectionTextWideChars(t *testing.T) {
	// The emulator's view of "📖 ab☸️": a wide lead plus continuation cell,
	// then a cell carrying a variation selector.
	tm := term.New(io.Discard, 10, 1)
	tm.Write([]byte("📖 ab☸\uFE0F"))
	var s term.Snapshot
	tm.Snapshot(&s, 0)
	cases := []struct {
		name string
		r    selRange
		want string
	}{
		{"whole line", newRange(cellPos{0, 0}, cellPos{s.Cols - 1, 0}), "📖 ab☸\uFE0F"},
		{"starts on second column", newRange(cellPos{1, 0}, cellPos{3, 0}), "📖 a"},
		{"after the emoji", newRange(cellPos{2, 0}, cellPos{5, 0}), " ab☸\uFE0F"},
	}
	for _, c := range cases {
		if got := selectionText(&s, c.r); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSelectionRanges(t *testing.T) {
	var sel selection
	if sel.active() || sel.visible() {
		t.Fatal("empty selection is active")
	}
	sel.add(newRange(cellPos{7, 3}, cellPos{2, 1}), "first")
	row5 := newRange(cellPos{0, 5}, cellPos{9, 5})
	if !sel.add(row5, "second") {
		t.Error("add of a new range returned false")
	}
	if sel.add(row5, "second") {
		t.Error("add of a duplicate returned true")
	}
	if got := sel.text(); got != "first\nsecond" {
		t.Errorf("text = %q", got)
	}
	// A Ctrl-drag in progress on row 3.
	sel.dragging, sel.anchor, sel.head = true, cellPos{8, 3}, cellPos{9, 3}

	want := map[int][]colSpan{
		0: nil,
		1: {{2, 9}},
		2: {{0, 9}},
		3: {{0, 7}, {8, 9}},
		4: nil,
		5: {{0, 9}},
	}
	var buf []colSpan
	for y, w := range want {
		buf = sel.rowSpans(y, 10, buf)
		if len(buf) != len(w) {
			t.Errorf("row %d: got %v, want %v", y, buf, w)
			continue
		}
		for i := range w {
			if buf[i] != w[i] {
				t.Errorf("row %d: got %v, want %v", y, buf, w)
			}
		}
	}
}

func TestRowTextRange(t *testing.T) {
	s := snapOf(
		"   foo bar   ",
		"             ",
		"x",
	)
	cases := []struct {
		name string
		y    int
		ok   bool
		r    selRange
		text string
	}{
		{"indented", 0, true, newRange(cellPos{3, 0}, cellPos{9, 0}), "foo bar"},
		{"blank row", 1, false, selRange{}, ""},
		{"single character", 2, true, newRange(cellPos{0, 2}, cellPos{0, 2}), "x"},
	}
	for _, c := range cases {
		r, ok := rowTextRange(s, c.y)
		if ok != c.ok || r != c.r {
			t.Errorf("%s: got %v %v, want %v %v", c.name, r, ok, c.r, c.ok)
			continue
		}
		if ok {
			if got := selectionText(s, r); got != c.text {
				t.Errorf("%s: text %q, want %q", c.name, got, c.text)
			}
		}
	}
}

func TestRowTextRangeWideChars(t *testing.T) {
	tm := term.New(io.Discard, 10, 2)
	tm.Write([]byte("  ab📖\r\n📖 ab☸️"))
	var s term.Snapshot
	tm.Snapshot(&s, 0)
	// Ends on a wide character: the range covers its second column.
	r, ok := rowTextRange(&s, 0)
	if want := newRange(cellPos{2, 0}, cellPos{5, 0}); !ok || r != want {
		t.Errorf("row 0: got %v %v, want %v", r, ok, want)
	}
	if got := selectionText(&s, r); got != "ab📖" {
		t.Errorf("row 0 text %q", got)
	}
}

// screenOf feeds out to an emulator of the given size and returns its
// screen.
func screenOf(t *testing.T, cols, rows int, out string) *term.Snapshot {
	t.Helper()
	tm := term.New(io.Discard, cols, rows)
	t.Cleanup(tm.Close)
	tm.Write([]byte(out))
	var s term.Snapshot
	tm.Snapshot(&s, 0)
	return &s
}

func TestWordRange(t *testing.T) {
	// Row 1 wraps into row 2: "see https://example.org/a/b now".
	s := screenOf(t, 20, 4, "  ls -la /etc\t|x\r\n"+
		"see https://example.org/a/b now\r\n"+
		"📖ab 你好 c\u00a0d")
	cases := []struct {
		name string
		p    cellPos
		ok   bool
		text string
	}{
		{"middle of a word", cellPos{10, 0}, true, "/etc"},
		{"first letter", cellPos{2, 0}, true, "ls"},
		{"option", cellPos{6, 0}, true, "-la"},
		{"after a tab", cellPos{16, 0}, true, "|x"},
		{"on a blank", cellPos{4, 0}, false, ""},
		{"in the indentation", cellPos{0, 0}, false, ""},
		{"right of the text", cellPos{19, 0}, false, ""},
		{"start of a wrapped URL", cellPos{6, 1}, true, "https://example.org/a/b"},
		{"end of a wrapped URL", cellPos{1, 2}, true, "https://example.org/a/b"},
		{"word after the wrap", cellPos{9, 2}, true, "now"},
		{"word at row start", cellPos{0, 1}, true, "see"},
		{"wide char lead", cellPos{0, 3}, true, "📖ab"},
		{"wide char second column", cellPos{6, 3}, true, "你好"},
		{"before a no-break space", cellPos{10, 3}, true, "c"},
		{"on a no-break space", cellPos{11, 3}, false, ""},
	}
	for _, c := range cases {
		r, ok := wordRange(s, c.p)
		if ok != c.ok {
			t.Errorf("%s: ok = %v", c.name, ok)
			continue
		}
		if ok {
			if got := selectionText(s, r); got != c.text {
				t.Errorf("%s: text %q, want %q", c.name, got, c.text)
			}
		}
	}
}

func TestLineRange(t *testing.T) {
	const b = "\x1b]133;B\x07"
	cases := []struct {
		name string
		out  string
		y    int
		ok   bool
		text string
	}{
		{"after the prompt", "user@host:~$ " + b + "ls -la  ", 0, true, "ls -la"},
		{"blanks after the marker", "$" + b + "   git log", 0, true, "git log"},
		{"no marker: whole line with indentation", "  output text  ", 0, true, "  output text"},
		{"no marker: prompt included", "user@host:~$ ls", 0, true, "user@host:~$ ls"},
		{"empty prompt", "$ " + b, 0, false, ""},
		{"blank line", "x\r\n\r\ny", 1, false, ""},
		{"wrapped command", "$ " + b + "echo 0123456789abcdef", 1, true, "echo 0123456789abcdef"},
		{"wrapped output", "0123456789abcdefghijklmn", 0, true, "0123456789abcdefghijklmn"},
		{"prompt on the wrapped row", "0123456789abcdef$ " + b + "ls", 0, true, "ls"},
		{"last marker wins", "$ " + b + "x\r$ " + b + "y", 0, true, "y"},
		{"second prompt row", "~/src\r\n> " + b + "make", 1, true, "make"},
	}
	for _, c := range cases {
		s := screenOf(t, 16, 4, c.out)
		r, ok := lineRange(s, c.y)
		if ok != c.ok {
			t.Errorf("%s: ok = %v (range %v)", c.name, ok, r)
			continue
		}
		if ok {
			if got := selectionText(s, r); got != c.text {
				t.Errorf("%s: text %q, want %q", c.name, got, c.text)
			}
		}
	}
}

func TestSelectionTextJoinsWrappedRows(t *testing.T) {
	// "hello world again" wraps after "hello worl"; "next" is a line of its
	// own.
	s := screenOf(t, 10, 3, "hello world again\r\nnext")
	cases := []struct {
		name string
		r    selRange
		want string
	}{
		{"whole wrapped line", newRange(cellPos{0, 0}, cellPos{9, 1}), "hello world again"},
		{"across the wrap", newRange(cellPos{6, 0}, cellPos{0, 1}), "world"},
		{"wrap then real break", newRange(cellPos{0, 0}, cellPos{3, 2}), "hello world again\nnext"},
		{"ends on the wrapped row", newRange(cellPos{0, 0}, cellPos{4, 0}), "hello"},
	}
	for _, c := range cases {
		if got := selectionText(s, c.r); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSelectionDropLast(t *testing.T) {
	var sel selection
	sel.dropLast() // no-op when empty
	sel.add(newRange(cellPos{0, 0}, cellPos{3, 0}), "a")
	sel.add(newRange(cellPos{0, 1}, cellPos{3, 1}), "b")
	sel.dropLast()
	if got := sel.text(); got != "a" || len(sel.ranges) != 1 {
		t.Errorf("after dropLast: %q, %d ranges", got, len(sel.ranges))
	}
}

func TestAddsToSelection(t *testing.T) {
	cases := []struct {
		m    key.Modifiers
		goos string
		want bool
	}{
		{0, "darwin", false},
		{key.ModCtrl, "darwin", true},
		{key.ModCommand, "darwin", true},
		{key.ModCtrl, "windows", true},
		{key.ModCommand, "windows", false},
		{key.ModShift, "windows", false},
	}
	for _, c := range cases {
		if got := addsToSelection(c.m, c.goos); got != c.want {
			t.Errorf("addsToSelection(%v, %s) = %v, want %v", c.m, c.goos, got, c.want)
		}
	}
}

func TestSplitDisplayPath(t *testing.T) {
	tests := []struct{ dir, home, name, parent string }{
		{"/home/al", "/home/al", "~", ""},
		{"/home/al/src/go-ssh", "/home/al", "go-ssh", "~/src"},
		{"/home/al/src", "/home/al", "src", "~"},
		{"/home/alice", "/home/al", "alice", "/home"},
		{"/etc", "/home/al", "etc", "/"},
		{"/", "/home/al", "/", ""},
		{"/var/log", "", "log", "/var"},
	}
	for _, tt := range tests {
		name, parent := splitDisplayPath(tt.dir, tt.home)
		if name != tt.name || parent != tt.parent {
			t.Errorf("splitDisplayPath(%q, %q) = %q, %q; want %q, %q", tt.dir, tt.home, name, parent, tt.name, tt.parent)
		}
	}
}

func TestRangeShift(t *testing.T) {
	r := newRange(cellPos{3, 1}, cellPos{5, 2})
	if got, want := r.shift(10), newRange(cellPos{3, 11}, cellPos{5, 12}); got != want {
		t.Errorf("shift = %v, want %v", got, want)
	}
}

func TestLinesText(t *testing.T) {
	tm := term.New(io.Discard, 10, 4)
	defer tm.Close()
	// One line wrapped over 600 rows, so that chunks end within it.
	long := strings.Repeat("0123456789", 600)
	tm.Write([]byte("first\r\n" + long + "\r\nlast  "))
	cases := []struct {
		name string
		r    selRange
		want string
	}{
		{"everything", newRange(cellPos{0, 0}, cellPos{9, 601}), "first\n" + long + "\nlast"},
		{"parts of rows", newRange(cellPos{2, 0}, cellPos{1, 601}), "rst\n" + long + "\nla"},
		{"within the wrapped line", newRange(cellPos{5, 1}, cellPos{4, 300}), long[5:2995]},
		{"past the end", newRange(cellPos{0, 601}, cellPos{9, 700}), "last"},
	}
	for _, c := range cases {
		if got := strings.TrimRight(linesText(tm, c.r), "\n"); got != c.want {
			t.Errorf("%s: got %d bytes %.40q, want %d bytes", c.name, len(got), got, len(c.want))
		}
	}
}

// A wide character that does not fit leaves a blank at the end of the row,
// which is not part of the text.
func TestSelectionSkipsWrapPadding(t *testing.T) {
	for name, s := range map[string]*term.Snapshot{
		"as written": screenOf(t, 6, 3, "abcde你好"),
		"rewrapped": func() *term.Snapshot {
			tm := term.New(io.Discard, 20, 3)
			defer tm.Close()
			tm.Write([]byte("abcde你好"))
			tm.Resize(6, 3, 0)
			var s term.Snapshot
			tm.Snapshot(&s, 0)
			return &s
		}(),
	} {
		r, ok := wordRange(s, cellPos{1, 0})
		if got := selectionText(s, r); !ok || got != "abcde你好" {
			t.Errorf("%s: word %q %v", name, got, ok)
		}
	}
}
