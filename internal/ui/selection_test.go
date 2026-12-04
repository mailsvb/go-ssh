package ui

import (
	"io"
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
		name       string
		y          int
		withIndent bool
		ok         bool
		r          selRange
		text       string
	}{
		{"double, indented", 0, false, true, newRange(cellPos{3, 0}, cellPos{9, 0}), "foo bar"},
		{"triple, indented", 0, true, true, newRange(cellPos{0, 0}, cellPos{9, 0}), "   foo bar"},
		{"double, blank row", 1, false, false, selRange{}, ""},
		{"triple, blank row", 1, true, false, selRange{}, ""},
		{"single character", 2, false, true, newRange(cellPos{0, 2}, cellPos{0, 2}), "x"},
	}
	for _, c := range cases {
		r, ok := rowTextRange(s, c.y, c.withIndent)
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
	r, ok := rowTextRange(&s, 0, false)
	if want := newRange(cellPos{2, 0}, cellPos{5, 0}); !ok || r != want {
		t.Errorf("row 0: got %v %v, want %v", r, ok, want)
	}
	if got := selectionText(&s, r); got != "ab📖" {
		t.Errorf("row 0 text %q", got)
	}
	r, ok = rowTextRange(&s, 1, true)
	if want := newRange(cellPos{0, 1}, cellPos{5, 1}); !ok || r != want {
		t.Errorf("row 1: got %v %v, want %v", r, ok, want)
	}
	if got := selectionText(&s, r); got != "📖 ab☸️" {
		t.Errorf("row 1 text %q", got)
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
