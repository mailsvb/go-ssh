package vt10x

// Blank reports whether g shows no character. It may still have colors. The
// second column of a two-column character is not blank.
func (g Glyph) Blank() bool {
	return (g.Char == ' ' || g.Char == 0) && g.Comb == "" && !g.WideCont()
}

// ContentLen returns the length of line without its trailing blanks,
// whatever their colors are.
func ContentLen(line []Glyph) int {
	n := len(line)
	for n > 0 && line[n-1].Blank() {
		n--
	}
	return n
}

// RowEnd returns the end of the row that starts at cell start when line is
// wrapped at cols columns. A two-column character is never cut: when only
// its first half fits, the row ends before it.
func RowEnd(line []Glyph, start, cols int) int {
	end := start + cols
	if end >= len(line) {
		return len(line)
	}
	if cols > 1 && line[end-1].Wide() {
		end--
	}
	return end
}

func emptyRow(cols int) line {
	l := make(line, cols)
	for x := range l {
		l[x] = Glyph{Char: ' ', FG: DefaultFG, BG: DefaultBG}
	}
	return l
}

// rowUsed reports whether a row shows anything, including a background.
func rowUsed(l line) bool {
	for _, g := range l {
		if !g.Blank() || g.BG != DefaultBG {
			return true
		}
	}
	return false
}

// cropRows returns rows resized to cols x rows without wrapping, leaving
// out the first skip rows.
func cropRows(old []line, skip, cols, rows int) []line {
	out := make([]line, rows)
	for y := range out {
		out[y] = emptyRow(cols)
		if y+skip < len(old) {
			copy(out[y], old[y+skip])
			fixWideRow(out[y]) // the new edge can cut a two-column character
		}
	}
	return out
}

// textLine is a line of text, joined from the rows it was wrapped over.
type textLine struct {
	cells []Glyph
	n     int // cells that need room; those after it are trailing blanks
	// breaks are offsets at which a new row starts in any case.
	breaks []int
}

// rowEnd returns the end of the row that starts at cell start.
func (l *textLine) rowEnd(start, cols int) int {
	end := RowEnd(l.cells[:l.n], start, cols)
	for _, b := range l.breaks {
		if b > start && b < end {
			return b
		}
	}
	return end
}

// rows returns how many rows the line takes at cols columns.
func (l *textLine) rows(cols int) int {
	count := 1
	for end := l.rowEnd(0, cols); end < l.n; count++ {
		end = l.rowEnd(end, cols)
	}
	return count
}

// trackedCursor follows a cursor through a reflow.
type trackedCursor struct {
	cur       *Cursor
	line, off int // its cell; off may be past the end of the line
	row       int // resulting row
}

// reflow wraps the main screen's rows, old, for a screen of cols x rows and
// returns the new rows. cur and saved are moved along with the text they are
// on. Rows that do not fit go to the scrollback. If the text reached the
// bottom of the screen, room that becomes free is filled from there.
//
// With hold, rows of the line the cursor is on are not joined. A shell that
// is told about a wider screen moves up by the rows its command line took
// before and redraws it; with fewer rows it would erase the text above.
func (t *State) reflow(old []line, cols, rows int, cur, saved *Cursor, hold bool) []line {
	last := min(cur.Y, len(old)-1)
	for y := len(old) - 1; y > last; y-- {
		if rowUsed(old[y]) {
			last = y
		}
	}
	full := len(old) > 0 && last == len(old)-1

	// Join the rows into lines.
	var lines []textLine
	tracked := []*trackedCursor{{cur: cur, line: -1}, {cur: saved, line: -1}}
	joined := false // the row goes on with the line of the row before
	for y := 0; y <= last; y++ {
		row := old[y]
		wrapped := y < last && row[len(row)-1].Wrapped()
		for wrapped && len(row) > 0 && row[len(row)-1].WrapPad() {
			row = row[:len(row)-1]
		}
		if !joined {
			lines = append(lines, textLine{})
		}
		l := &lines[len(lines)-1]
		if joined {
			l.breaks = append(l.breaks, len(l.cells))
		}
		for _, tc := range tracked {
			if tc.cur.Y == y {
				tc.line, tc.off = len(lines)-1, len(l.cells)+tc.cur.X
				if tc.cur.State&cursorWrapNext != 0 {
					tc.off++
				}
			}
		}
		for _, g := range row {
			g.Mode &^= attrWrap | attrWrapPad
			l.cells = append(l.cells, g)
		}
		joined = wrapped
	}
	for i := range lines {
		lines[i].n = ContentLen(lines[i].cells)
		if !hold || i != tracked[0].line {
			lines[i].breaks = nil
		}
	}
	if tc := tracked[0]; tc.line >= 0 {
		// Keep the blanks up to the cursor, such as the one after a prompt.
		l := &lines[tc.line]
		l.n = max(l.n, min(tc.off, len(l.cells)))
	}

	// Take lines back from the scrollback: the start of the first line, and
	// more while there is room.
	pull := func() bool {
		if t.scrollBack == nil {
			return false
		}
		cells, cont, ok := t.scrollBack()
		if !ok {
			return false
		}
		if t.topCont && len(lines) > 0 {
			first := &lines[0]
			for _, tc := range tracked {
				if tc.line == 0 {
					tc.off += len(cells)
				}
			}
			first.n += len(cells)
			if hold && tracked[0].line == 0 {
				for i := range first.breaks {
					first.breaks[i] += len(cells)
				}
				first.breaks = append([]int{len(cells)}, first.breaks...)
			}
			first.cells = append(cells, first.cells...)
		} else {
			lines = append([]textLine{{cells: cells, n: ContentLen(cells)}}, lines...)
			for _, tc := range tracked {
				if tc.line >= 0 {
					tc.line++
				}
			}
		}
		t.topCont = cont
		return true
	}
	if t.topCont {
		pull()
	}
	if full {
		used := 0
		for i := range lines {
			used += lines[i].rows(cols)
		}
		for used < rows {
			before := 0
			if t.topCont {
				before = lines[0].rows(cols)
			}
			if !pull() {
				break
			}
			used += lines[0].rows(cols) - before
		}
	}

	// Split the lines into rows again.
	var out []line
	for i := range lines {
		l := &lines[i]
		for start := 0; ; {
			end := l.rowEnd(start, cols)
			more := end < l.n
			for _, tc := range tracked {
				if tc.line == i && tc.off >= start && (tc.off < end || !more) {
					tc.row = len(out)
					x := tc.off - start
					tc.cur.State &^= cursorWrapNext
					if x >= cols {
						x = cols - 1
						tc.cur.State |= cursorWrapNext
					}
					tc.cur.X = x
					tc.line = -2 // done
				}
			}
			row := emptyRow(cols)
			if more {
				copy(row, l.cells[start:end])
				row[cols-1].Mode |= attrWrap
				for x := end - start; x < cols; x++ {
					row[x].Mode |= attrWrapPad
				}
			} else {
				copy(row, l.cells[start:])
			}
			fixWideRow(row)
			out = append(out, row)
			if !more {
				break
			}
			start = end
		}
	}

	// Rows over the limit leave at the top, but the cursor stays visible.
	drop := 0
	if over := len(out) - rows; over > 0 {
		drop = min(over, tracked[0].row)
		for _, l := range out[:drop] {
			t.saveLine(l)
		}
		out = out[drop:]
		if len(out) > rows {
			out = out[:rows]
			out[rows-1][cols-1].Mode &^= attrWrap
		}
	}
	for _, tc := range tracked {
		if tc.line == -1 { // below the text
			tc.row = tc.cur.Y
			tc.cur.State &^= cursorWrapNext
		}
		tc.cur.Y = clamp(tc.row-drop, 0, rows-1)
		tc.cur.X = clamp(tc.cur.X, 0, cols-1)
	}
	for len(out) < rows {
		out = append(out, emptyRow(cols))
	}
	return out
}

// breakTop notes that the main screen's first row no longer goes on with
// the line that left the screen before it.
func (t *State) breakTop() {
	if t.topCont {
		t.topCont = false
		if t.scrollCut != nil {
			t.scrollCut()
		}
	}
}
