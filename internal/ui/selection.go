package ui

import (
	"strings"
	"unicode"

	"go-ssh/internal/term"
)

// cellPos is a cell (column X, row Y). Y counts the rows of a snapshot, or
// absolute lines (see term.Snapshot.Top) where that is noted.
type cellPos struct{ X, Y int }

// before reports whether p comes before q in reading order.
func (p cellPos) before(q cellPos) bool {
	return p.Y < q.Y || (p.Y == q.Y && p.X < q.X)
}

// selRange is a stream (line-wise) range of cells, both ends inclusive,
// stored in reading order.
type selRange struct{ start, end cellPos }

// newRange orders a and b.
func newRange(a, b cellPos) selRange {
	if b.before(a) {
		a, b = b, a
	}
	return selRange{a, b}
}

// shift moves r down by dy rows, e.g. from snapshot rows to absolute lines.
func (r selRange) shift(dy int) selRange {
	r.start.Y += dy
	r.end.Y += dy
	return r
}

// blankCell reports whether c shows nothing: a space or an empty cell.
func blankCell(c term.Cell) bool {
	return !c.Cont && c.Comb == "" && (c.Char == ' ' || c.Char == 0)
}

// spaceAt reports whether the cell at x, y shows whitespace or nothing. The
// second column of a wide character counts as that character, and the fill at
// the end of a wrapped row as the character before it.
func spaceAt(s *term.Snapshot, x, y int) bool {
	c := s.At(x, y)
	for c.Pad && x > 0 {
		x--
		c = s.At(x, y)
	}
	if c.Cont && x > 0 {
		c = s.At(x-1, y)
	}
	return !c.Cont && c.Comb == "" && (c.Char == 0 || unicode.IsSpace(c.Char))
}

// rowTextRange returns the part of row y that holds text: from the first
// non-blank cell to the last one. ok is false for a blank row.
func rowTextRange(s *term.Snapshot, y int) (r selRange, ok bool) {
	if s.Cols == 0 || s.Rows == 0 {
		return selRange{}, false
	}
	y = min(max(y, 0), s.Rows-1)
	first, last := -1, -1
	for x := 0; x < s.Cols; x++ {
		c := s.At(x, y)
		if c.Cont || blankCell(c) {
			continue
		}
		if first < 0 {
			first = x
		}
		last = x
		if c.Wide && x+1 < s.Cols {
			last = x + 1 // cover the second column of a wide character
		}
	}
	if first < 0 {
		return selRange{}, false
	}
	return selRange{cellPos{first, y}, cellPos{last, y}}, true
}

// lineRows returns the first and last row of the line that row y is part
// of: rows wrapped because the line was longer than the screen is wide
// belong together. Only rows on the screen are counted.
func lineRows(s *term.Snapshot, y int) (top, bottom int) {
	top, bottom = y, y
	for top > 0 && s.Wraps(top-1) {
		top--
	}
	for bottom < s.Rows-1 && s.Wraps(bottom) {
		bottom++
	}
	return top, bottom
}

// prevCell returns the cell before p in its line, across wrapped rows.
func prevCell(s *term.Snapshot, p cellPos) (cellPos, bool) {
	switch {
	case p.X > 0:
		return cellPos{p.X - 1, p.Y}, true
	case p.Y > 0 && s.Wraps(p.Y-1):
		return cellPos{s.Cols - 1, p.Y - 1}, true
	}
	return p, false
}

// nextCell returns the cell after p in its line, across wrapped rows.
func nextCell(s *term.Snapshot, p cellPos) (cellPos, bool) {
	switch {
	case p.X < s.Cols-1:
		return cellPos{p.X + 1, p.Y}, true
	case p.Y < s.Rows-1 && s.Wraps(p.Y):
		return cellPos{0, p.Y + 1}, true
	}
	return p, false
}

// wordRange returns the word at p: the cells around it up to the nearest
// whitespace on either side, following the line across wrapped rows. ok is
// false when p is on whitespace.
func wordRange(s *term.Snapshot, p cellPos) (r selRange, ok bool) {
	if s.Cols == 0 || s.Rows == 0 {
		return selRange{}, false
	}
	p = cellPos{min(max(p.X, 0), s.Cols-1), min(max(p.Y, 0), s.Rows-1)}
	if spaceAt(s, p.X, p.Y) {
		return selRange{}, false
	}
	start, end := p, p
	for {
		q, ok := prevCell(s, start)
		if !ok || spaceAt(s, q.X, q.Y) {
			break
		}
		start = q
	}
	for {
		q, ok := nextCell(s, end)
		if !ok || spaceAt(s, q.X, q.Y) {
			break
		}
		end = q
	}
	return selRange{start, end}, true
}

// lineRange returns the line row y is part of, across wrapped rows: from
// right after the shell prompt, if the shell marked one, or from column 0,
// to the last non-blank cell. ok is false when there is nothing to select.
func lineRange(s *term.Snapshot, y int) (r selRange, ok bool) {
	if s.Cols == 0 || s.Rows == 0 {
		return selRange{}, false
	}
	top, bottom := lineRows(s, min(max(y, 0), s.Rows-1))
	start := cellPos{0, top}
	prompt := false
mark:
	for row := bottom; row >= top; row-- {
		for x := s.Cols - 1; x >= 0; x-- {
			if !s.At(x, row).PromptEnd {
				continue
			}
			p, more := nextCell(s, cellPos{x, row})
			if !more {
				return selRange{}, false // the prompt ends the line
			}
			start, prompt = p, true
			break mark
		}
	}
	if prompt {
		// The command, without the blanks between it and the prompt.
		for spaceAt(s, start.X, start.Y) {
			p, more := nextCell(s, start)
			if !more {
				return selRange{}, false
			}
			start = p
		}
	}
	end := cellPos{s.Cols - 1, bottom}
	for spaceAt(s, end.X, end.Y) {
		p, more := prevCell(s, end)
		if !more || p.before(start) {
			return selRange{}, false
		}
		end = p
	}
	if end.before(start) {
		return selRange{}, false
	}
	return selRange{start, end}, true
}

// span returns the selected columns [x0, x1] of row y and whether the row is
// part of the range at all.
func (r selRange) span(y, cols int) (x0, x1 int, ok bool) {
	if y < r.start.Y || y > r.end.Y {
		return 0, 0, false
	}
	x0, x1 = 0, cols-1
	if y == r.start.Y {
		x0 = r.start.X
	}
	if y == r.end.Y {
		x1 = r.end.X
	}
	return x0, x1, x0 <= x1
}

// colSpan is a selected column interval on one row, both ends inclusive.
type colSpan struct{ x0, x1 int }

// selection is a set of text ranges plus the range currently being dragged.
// All positions are in absolute lines, so they stay on their text when the
// view scrolls or output arrives.
type selection struct {
	ranges   []selRange // finished pieces, in the order they were added
	texts    []string   // text of each range, captured when it was added
	dragging bool       // mouse button held, the drag range follows the pointer
	moved    bool       // the pointer moved since the press: not a plain click
	anchor   cellPos    // where the drag started
	head     cellPos    // where the pointer is
}

// active reports whether there is anything to copy.
func (s *selection) active() bool { return len(s.ranges) > 0 }

// visible reports whether a highlight should be drawn.
func (s *selection) visible() bool { return s.active() || (s.dragging && s.anchor != s.head) }

// add appends a finished range and its text and reports whether it did; an
// identical range is ignored.
func (s *selection) add(r selRange, text string) bool {
	for _, have := range s.ranges {
		if have == r {
			return false
		}
	}
	s.ranges = append(s.ranges, r)
	s.texts = append(s.texts, text)
	return true
}

// dropLast removes the range added last.
func (s *selection) dropLast() {
	if n := len(s.ranges); n > 0 {
		s.ranges = s.ranges[:n-1]
		s.texts = s.texts[:n-1]
	}
}

// text joins the text of all ranges, in the order they were added.
func (s *selection) text() string { return strings.Join(s.texts, "\n") }

// rowSpans returns the highlighted column spans of line y, including the
// range being dragged. Spans may overlap.
func (s *selection) rowSpans(y, cols int, out []colSpan) []colSpan {
	out = out[:0]
	add := func(r selRange) {
		if x0, x1, ok := r.span(y, cols); ok {
			out = append(out, colSpan{x0, x1})
		}
	}
	for _, r := range s.ranges {
		add(r)
	}
	if s.dragging && s.anchor != s.head {
		add(newRange(s.anchor, s.head))
	}
	return out
}

// selectionText extracts the text of r, in rows of the snapshot. Rows are
// joined with "\n", except rows that were wrapped because their line was
// longer than the screen is wide, which are joined directly. Trailing blanks
// of each line are dropped; there is no trailing newline.
func selectionText(s *term.Snapshot, r selRange) string {
	if s.Cols == 0 || s.Rows == 0 {
		return ""
	}
	r = newRange(r.start, r.end)
	r.start.Y = min(max(r.start.Y, 0), s.Rows-1)
	r.end.Y = min(max(r.end.Y, 0), s.Rows-1)
	var b rangeText
	b.add(s, 0, r)
	return b.sb.String()
}

// textChunk is how many lines linesText reads at a time.
const textChunk = 256

// linesText extracts the text of r, in absolute lines, like selectionText.
// The range may be longer than the screen; it is read in chunks, as a
// snapshot of a long history would take a lot of memory.
func linesText(t *term.Terminal, r selRange) string {
	var b rangeText
	var s term.Snapshot
	for y := max(r.start.Y, 0); y <= r.end.Y; y += s.Rows {
		t.Lines(&s, y, min(textChunk, r.end.Y-y+1))
		if s.Rows == 0 || s.Cols == 0 {
			break
		}
		b.add(&s, y, r)
	}
	return b.sb.String()
}

// rangeText collects the text of a range from one or more snapshots.
type rangeText struct {
	sb   strings.Builder
	line strings.Builder // the current line, over its wrapped rows
}

// add appends the rows of s that are part of r. Row 0 of s is line first, in
// the numbering of r.
func (b *rangeText) add(s *term.Snapshot, first int, r selRange) {
	for y := max(r.start.Y-first, 0); y < s.Rows && y+first <= r.end.Y; y++ {
		x0, x1 := 0, s.Cols-1
		if y+first == r.start.Y {
			x0 = min(max(r.start.X, 0), s.Cols-1)
		}
		last := y+first == r.end.Y
		if last {
			x1 = min(max(r.end.X, 0), s.Cols-1)
		}
		for x := x0; x <= x1; x++ {
			c := s.At(x, y)
			if c.Pad {
				continue
			}
			if c.Cont {
				if x == x0 && x > 0 && s.At(x-1, y).Wide {
					// Range starts on the second column of a wide character.
					b.line.WriteString(s.At(x-1, y).Text())
				}
				continue
			}
			b.line.WriteString(c.Text())
		}
		if !last && s.Wraps(y) {
			continue // the line goes on in the next row
		}
		b.sb.WriteString(strings.TrimRight(b.line.String(), " "))
		b.line.Reset()
		if !last {
			b.sb.WriteByte('\n')
		}
	}
}
