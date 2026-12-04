package term

import (
	"bufio"
	"io"
	"strings"

	"go-ssh/internal/term/vt10x"
)

// WriteText writes everything the session shows, as plain text: all
// history lines, oldest first, then the screen without its empty rows at
// the bottom. Colors and attributes are dropped, rows that were wrapped
// because the line was too long are joined again, and trailing blanks are
// trimmed. Lines end with "\n". Output is blocked while it runs.
func (t *Terminal) WriteText(w io.Writer) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.vt.Lock()
	defer t.vt.Unlock()

	bw := bufio.NewWriterSize(w, 64<<10)
	tw := textWriter{w: bw}
	var line []vt10x.Glyph
	for i, n := 0, t.hist.len(); i < n; i++ {
		line = t.hist.line(i, line)
		tw.line(line)
	}
	cols, rows := t.vt.Size()
	row := make([]vt10x.Glyph, cols)
	screenRow := func(y int) []vt10x.Glyph {
		for x := range row {
			row[x] = t.vt.Cell(x, y)
		}
		return row
	}
	last := rows - 1
	for ; last >= 0; last-- {
		if strings.TrimSpace(glyphText(screenRow(last))) != "" {
			break
		}
	}
	for y := 0; y <= last; y++ {
		tw.line(screenRow(y))
	}
	tw.end()
	if tw.err != nil {
		return tw.err
	}
	return bw.Flush()
}

// textWriter joins wrapped rows into lines.
type textWriter struct {
	w       *bufio.Writer
	pending strings.Builder // start of a line that wrapped
	err     error
}

func (tw *textWriter) line(row []vt10x.Glyph) {
	tw.pending.WriteString(glyphText(row))
	if len(row) > 0 && row[len(row)-1].Wrapped() {
		return
	}
	tw.flush()
}

func (tw *textWriter) end() {
	if tw.pending.Len() > 0 {
		tw.flush()
	}
}

func (tw *textWriter) flush() {
	s := strings.TrimRight(tw.pending.String(), " ")
	tw.pending.Reset()
	if tw.err != nil {
		return
	}
	if _, err := tw.w.WriteString(s); err != nil {
		tw.err = err
		return
	}
	tw.err = tw.w.WriteByte('\n')
}

// glyphText renders a row as text: the second column of a wide character
// is skipped, empty cells become spaces.
func glyphText(row []vt10x.Glyph) string {
	var sb strings.Builder
	for _, g := range row {
		if g.WideCont() {
			continue
		}
		if g.Char == 0 {
			sb.WriteByte(' ')
		} else {
			sb.WriteRune(g.Char)
		}
		sb.WriteString(g.Comb)
	}
	return sb.String()
}
