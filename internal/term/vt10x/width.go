package vt10x

import (
	"unicode"

	"golang.org/x/text/width"
)

// Cell flags for characters that take two columns. They live in Glyph.Mode
// next to the upstream attributes and are never part of the cursor's
// attributes, so cleared cells never carry them.
const (
	attrWide     = 1 << 8 // lead cell of a two-column character
	attrWideCont = 1 << 9 // second column, covered by the lead cell
)

// attrPromptEnd marks the last cell of a shell prompt, as reported by the
// shell with OSC 133;B. Like the wide flags it is never part of the cursor's
// attributes, so a cell written or cleared later loses it.
const attrPromptEnd = 1 << 10

// attrWrapPad marks the blanks at the end of a wrapped row that ends early:
// where a two-column character did not fit, or where a resize kept a break.
// They are not part of the text.
const attrWrapPad = 1 << 11

// maxComb limits how many zero-width runes one cell keeps.
const maxComb = 32

// Wide reports whether g is the lead cell of a two-column character.
func (g Glyph) Wide() bool { return g.Mode&attrWide != 0 }

// WideCont reports whether g is the second column of a two-column
// character; its content is drawn by the cell to its left.
func (g Glyph) WideCont() bool { return g.Mode&attrWideCont != 0 }

// PromptEnd reports whether g is the last cell of a shell prompt: the
// command line starts after it.
func (g Glyph) PromptEnd() bool { return g.Mode&attrPromptEnd != 0 }

// markPromptEnd flags the cell before the cursor as the end of the prompt.
// It is called for OSC 133;B, which the shell sends right after the prompt.
// The prompt's own cell is flagged, not the first cell of the command, so
// the mark stays while the command is typed and edited.
func (t *State) markPromptEnd() {
	x, y := t.cur.X, t.cur.Y
	switch {
	case t.cur.State&cursorWrapNext != 0:
		// The prompt filled the row; the cursor still sits on its last cell.
	case x > 0:
		x--
	case y > 0 && t.lines[y-1][t.cols-1].Wrapped():
		// The prompt ended exactly at the end of the previous row.
		x, y = t.cols-1, y-1
	default:
		return // no prompt on this line
	}
	t.lines[y][x].Mode |= attrPromptEnd
	t.changed |= ChangedScreen
	t.dirty[y] = true
}

// runeWidth returns how many columns r takes, like wcwidth: 0 for combining
// marks and format characters (U+FE0F, U+200D, …), 2 for East Asian wide and
// fullwidth characters (CJK, most emoji), 1 otherwise.
func runeWidth(r rune) int {
	switch {
	case r < 0x300:
		return 1 // ASCII, Latin-1 (incl. soft hyphen U+00AD), no marks
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

// blankCell turns g into a space, keeping its colors.
func blankCell(g *Glyph) {
	g.Char = ' '
	g.Mode &^= attrWide | attrWideCont
	g.Comb = ""
}

// fixWide blanks halves of two-column characters on row y whose other half
// was overwritten, cleared or moved away.
func (t *State) fixWide(y int) { fixWideRow(t.lines[y]) }

func fixWideRow(row line) {
	for x := range row {
		g := &row[x]
		switch {
		case g.Mode&attrWide != 0 && (x+1 >= len(row) || row[x+1].Mode&attrWideCont == 0):
			blankCell(g)
		case g.Mode&attrWideCont != 0 && (x == 0 || row[x-1].Mode&attrWide == 0):
			blankCell(g)
		}
	}
}

// combine attaches a zero-width rune to the character before the cursor.
func (t *State) combine(c rune) {
	x, y := t.cur.X, t.cur.Y
	if t.cur.State&cursorWrapNext == 0 {
		x--
	}
	if x < 0 {
		return // nothing to attach to
	}
	row := t.lines[y]
	if row[x].Mode&attrWideCont != 0 && x > 0 {
		x--
	}
	g := &row[x]
	if len(g.Comb) >= maxComb {
		return
	}
	g.Comb += string(c)
	t.changed |= ChangedScreen
	t.dirty[y] = true
}

// Wrapped reports whether g is the last cell of a row whose text went on in
// the next row because the line was longer than the screen.
func (g Glyph) Wrapped() bool { return g.Mode&attrWrap != 0 }

// WrapPad reports whether g only fills the end of a wrapped row that ends
// early, for example where a two-column character did not fit.
func (g Glyph) WrapPad() bool { return g.Mode&attrWrapPad != 0 }

// ClearWrap removes the marks Wrapped and WrapPad report.
func (g *Glyph) ClearWrap() { g.Mode &^= attrWrap | attrWrapPad }
