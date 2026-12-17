// Package term wraps the VT emulator and exposes a renderer-friendly
// snapshot of the screen with resolved RGB colors.
package term

import (
	"image/color"
	"io"
	"sync"
	"unicode/utf8"

	"go-ssh/internal/term/vt10x"
)

// Attribute bits of vt10x.Glyph.Mode (unexported upstream).
const (
	attrReverse   = 1 << 0
	attrUnderline = 1 << 1
	attrBold      = 1 << 2
	attrItalic    = 1 << 4
)

// Cell is one resolved screen cell.
type Cell struct {
	Char rune
	// Comb holds zero-width runes drawn together with Char (e.g. U+FE0F).
	Comb      string
	FG, BG    color.NRGBA
	Bold      bool
	Italic    bool
	Underline bool
	// Wide marks a character that takes this cell and the next one; Cont
	// marks that next cell, which has nothing of its own to draw.
	Wide, Cont bool
	// Pad marks a blank that only fills the end of a wrapped row that ends
	// early, for example where a two-column character did not fit. It is not
	// part of the text.
	Pad bool
	// PromptEnd marks the last cell of a shell prompt, as reported by the
	// shell (OSC 133;B): the command line starts after it.
	PromptEnd bool
}

// Text returns the cell's character with its zero-width runes.
func (c Cell) Text() string {
	if c.Comb == "" {
		return string(c.Char)
	}
	return string(c.Char) + c.Comb
}

// Snapshot is a consistent copy of the screen.
type Snapshot struct {
	Cols, Rows int
	Cells      []Cell // row-major, len Cols*Rows
	// Wrapped[y] is set when row y goes on in row y+1 because its line was
	// longer than the screen is wide.
	Wrapped       []bool
	CursorX       int
	CursorY       int
	CursorVisible bool
	AppCursor     bool
	// Scroll is how many history lines are shown above the screen (the
	// requested amount, clamped); HistoryLines is how many there are.
	Scroll       int
	HistoryLines int
	// AltScreen is set while a full-screen program (vim, less, …) uses the
	// alternate screen; history is not shown then.
	AltScreen bool
}

// At returns the cell at x, y.
func (s *Snapshot) At(x, y int) Cell { return s.Cells[y*s.Cols+x] }

// Wraps reports whether row y goes on in row y+1; false for rows outside
// the screen.
func (s *Snapshot) Wraps(y int) bool { return y >= 0 && y < len(s.Wrapped) && s.Wrapped[y] }

// Top returns the absolute number of the line in row 0. Lines are counted
// from the oldest history line (0) to the bottom of the screen. A line keeps
// its number when it scrolls off the screen, so the number stays valid while
// output arrives.
func (s *Snapshot) Top() int { return s.HistoryLines - s.Scroll }

// Terminal is a thread-safe VT emulator.
type Terminal struct {
	mu      sync.Mutex
	vt      vt10x.Terminal
	pending []byte
	osc7    osc7Scanner
	hist    *history
	anchor  viewAnchor
	Palette *Palette

	// OnCWD, if set before the first Write, receives directories the host
	// reports with OSC 7. It is called on the writing goroutine.
	OnCWD func(dir string)
}

// viewAnchor is the text a scrolled view was at before a resize: cell off of
// a history line, shown in the given row since. It is kept over a series of
// resizes; taking the start of the top row each time would let the view creep
// towards the start of a wrapped line.
type viewAnchor struct {
	set            bool
	line, off, row int
}

// New creates an emulator of the given size. Responses the emulator
// generates (e.g. device attribute replies) are written to w.
func New(w io.Writer, cols, rows int) *Terminal {
	t := &Terminal{hist: newHistory(), Palette: DefaultPalette()}
	// Called with t.mu held: the emulator only changes in Write and Resize.
	save := func(line []vt10x.Glyph) { t.hist.append(line) }
	t.hist.setWidth(cols)
	t.vt = vt10x.New(vt10x.WithWriter(w), vt10x.WithSize(cols, rows),
		vt10x.WithScrollOut(save), vt10x.WithScrollBack(t.hist.pop, t.hist.cut))
	return t
}

// HistoryLines returns how many lines have scrolled off the screen, as
// wrapped at the current width.
func (t *Terminal) HistoryLines() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.hist.rows()
}

// Close releases the history and its file.
func (t *Terminal) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.hist.close()
}

// Write feeds host output into the emulator. Incomplete trailing UTF-8
// sequences are buffered until the next write.
func (t *Terminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if dir, ok := t.osc7.feed(p); ok && t.OnCWD != nil {
		t.OnCWD(dir)
	}
	buf := append(t.pending, p...)
	cut := completePrefix(buf)
	if cut > 0 {
		if _, err := t.vt.Write(buf[:cut]); err != nil {
			return 0, err
		}
	}
	t.pending = append(t.pending[:0:0], buf[cut:]...)
	return len(p), nil
}

// ResetModes makes the terminal ready for a new shell after the last one was
// cut off: it leaves the alternate screen and resets colors, modes and
// unfinished sequences. The text on the screen and the history stay.
func (t *Terminal) ResetModes() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pending, t.osc7 = nil, osc7Scanner{}
	t.vt.ResetModes()
}

// completePrefix returns the length of buf without a trailing, incomplete
// UTF-8 sequence.
func completePrefix(buf []byte) int {
	n := len(buf)
	// Look back at most UTFMax-1 bytes for the start of the last rune.
	for i := n - 1; i >= 0 && i >= n-utf8.UTFMax; i-- {
		if utf8.RuneStart(buf[i]) {
			if !utf8.FullRune(buf[i:]) {
				return i
			}
			return n
		}
	}
	return n
}

// Resize changes the emulator size and wraps the text, including the
// history, for the new width. A line gets another number by that (see
// Snapshot.Top). For a view that is scrolled up by scroll lines, Resize
// returns the amount that keeps the same text at its top, together with the
// new number of history lines.
func (t *Terminal) Resize(cols, rows, scroll int) (newScroll, historyLines int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cols < 1 || rows < 1 {
		return scroll, t.hist.rows()
	}
	scroll = min(max(scroll, 0), t.hist.rows())
	a := &t.anchor
	if top := t.hist.rows() - scroll; scroll == 0 {
		a.set = false
	} else if !a.set || a.row != top {
		a.set = true
		a.line, a.off, _, _ = t.hist.at(top)
	}
	t.hist.setWidth(cols) // first: the resize moves lines in and out
	t.vt.Resize(cols, rows)
	historyLines = t.hist.rows()
	if a.set {
		a.row = t.hist.rowOf(a.line, a.off)
		newScroll = historyLines - a.row
	}
	return newScroll, historyLines
}

// Size returns the current size.
func (t *Terminal) Size() (cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.vt.Size()
}

// Snapshot copies the current screen into s, reusing its buffer. With
// scroll > 0 the view is moved up by that many lines into the history: the
// top rows show history lines and the screen is shifted down.
func (t *Terminal) Snapshot(s *Snapshot, scroll int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.vt.Lock()
	defer t.vt.Unlock()

	cols, rows := t.vt.Size()
	mode := t.vt.Mode()
	s.AltScreen = mode&vt10x.ModeAltScreen != 0
	s.HistoryLines = t.hist.rows()
	if s.AltScreen {
		scroll = 0
	}
	scroll = min(max(scroll, 0), s.HistoryLines)
	s.Scroll = scroll
	t.fill(s, s.Top(), rows)

	cur := t.vt.Cursor()
	s.CursorX = min(max(cur.X, 0), cols-1)
	s.CursorY = min(max(cur.Y, 0), rows-1) + scroll
	s.CursorVisible = t.vt.CursorVisible() && s.CursorY < rows
	s.CursorY = min(s.CursorY, rows-1)
	s.AppCursor = mode&vt10x.ModeAppCursor != 0
}

// Lines copies up to n lines into s, starting at the absolute line first
// (see Snapshot.Top), whether they are in the history or on the screen. Only
// Cols, Rows, Cells and Wrapped of s are set; Rows is smaller than n when
// the lines end before.
func (t *Terminal) Lines(s *Snapshot, first, n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.vt.Lock()
	defer t.vt.Unlock()

	_, rows := t.vt.Size()
	first = max(first, 0)
	t.fill(s, first, max(min(n, t.hist.rows()+rows-first), 0))
}

// fill sets the size and the cells of s to the rows lines from the absolute
// line first on, which must exist. Both locks must be held.
func (t *Terminal) fill(s *Snapshot, first, rows int) {
	cols, _ := t.vt.Size()
	s.Cols, s.Rows = cols, rows
	if cap(s.Cells) < cols*rows {
		s.Cells = make([]Cell, cols*rows)
	}
	s.Cells = s.Cells[:cols*rows]
	if cap(s.Wrapped) < rows {
		s.Wrapped = make([]bool, rows)
	}
	s.Wrapped = s.Wrapped[:rows]
	globalReverse := t.vt.Mode()&vt10x.ModeReverse != 0
	hist := t.hist.rows()

	blank := vt10x.Glyph{Char: ' ', FG: vt10x.DefaultFG, BG: vt10x.DefaultBG}
	for y := 0; y < rows; y++ {
		row := s.Cells[y*cols : (y+1)*cols]
		if first+y < hist {
			line, wrapped := t.hist.row(first + y)
			for x := range row {
				g := blank
				if x < len(line) {
					g = line[x]
				}
				// A screen too narrow for a two-column character.
				if x == cols-1 && g.Wide() {
					g = blank
				}
				row[x] = t.cell(g, globalReverse)
				row[x].Pad = wrapped && x >= len(line)
			}
			s.Wrapped[y] = wrapped
			continue
		}
		sy := first + y - hist // row on the screen
		for x := range row {
			row[x] = t.cell(t.vt.Cell(x, sy), globalReverse)
		}
		s.Wrapped[y] = t.vt.Cell(cols-1, sy).Wrapped()
	}
}

// cell resolves a glyph's colors and attributes.
func (t *Terminal) cell(g vt10x.Glyph, globalReverse bool) Cell {
	bold := g.Mode&attrBold != 0
	fg := t.Palette.Resolve(g.FG, true, bold)
	bg := t.Palette.Resolve(g.BG, false, false)
	if (g.Mode&attrReverse != 0) != globalReverse {
		fg, bg = bg, fg
	}
	ch := g.Char
	if ch == 0 {
		ch = ' '
	}
	return Cell{
		Char: ch, Comb: g.Comb, FG: fg, BG: bg,
		Bold: bold, Italic: g.Mode&attrItalic != 0, Underline: g.Mode&attrUnderline != 0,
		Wide: g.Wide(), Cont: g.WideCont(), PromptEnd: g.PromptEnd(), Pad: g.WrapPad(),
	}
}
