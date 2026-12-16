package term

import (
	"bufio"
	"encoding/binary"
	"errors"
	"os"
	"runtime"
	"sort"
	"unicode/utf8"

	"go-ssh/internal/term/vt10x"
)

const (
	// History is kept in memory until it reaches spillHigh bytes; then the
	// oldest lines are moved to a file until spillLow bytes remain.
	defaultSpillHigh = 5 << 20
	defaultSpillLow  = 1 << 20
	// Lines are read back from the file in blocks of blockLines, and up to
	// cacheBytes of encoded blocks stay cached.
	blockLines        = 256
	defaultCacheBytes = 1 << 20

	// Longer lines are stored in pieces of at most maxLineCells cells, so
	// that showing a part of one does not decode all of it.
	maxLineCells = 8192
)

// lineMeta describes a stored line: its number of cells, not counting
// trailing blanks, and two flags.
type lineMeta uint16

const (
	metaWide  lineMeta = 1 << 15 // has two-column characters
	metaCont  lineMeta = 1 << 14 // goes on in the next line, or on the screen
	metaCells          = metaCont - 1
)

func (m lineMeta) cells() int { return int(m & metaCells) }

// history stores every line that left the top of the main screen, oldest
// first. Lines are stored whole, not in the rows they were wrapped over;
// which rows they take is worked out for the current width, so a resize
// leaves the stored lines alone. It is not safe for concurrent use.
type history struct {
	spillHigh, spillLow, cacheBytes int

	// Newest lines, encoded, in memory.
	hot      [][]byte
	hotBytes int

	// Oldest lines, in the file. blockOff[b] is where line b*blockLines
	// starts; fileEnd is where the next line will be written.
	file      *os.File
	fileLines int
	fileEnd   int64
	blockOff  []int64
	noFile    bool // the file failed once; keep everything in memory

	cache     map[int]*histBlock
	cacheUsed int
	tick      uint64

	scratch []byte
	cells   []vt10x.Glyph // scratch for append

	// The newest line is still growing: the next row appended belongs to it.
	// growPad is set when its last row ended before a two-column character.
	grow, growPad bool

	// Rows at cols columns. meta has an entry per line, blockRow the first
	// row of each block of blockLines lines.
	cols     int
	meta     []lineMeta
	rowCount int
	blockRow []int

	// First rows of the lines in block idxBlock (-1 for none).
	idxBlock int
	idxRow   []int
	// The line decoded last (-1 for none), see content.
	curLine int
	cur     []vt10x.Glyph
}

type histBlock struct {
	lines [][]byte
	size  int
	used  uint64
}

func newHistory() *history {
	return &history{
		spillHigh:  defaultSpillHigh,
		spillLow:   defaultSpillLow,
		cacheBytes: defaultCacheBytes,
		cache:      make(map[int]*histBlock),
		idxBlock:   -1,
		curLine:    -1,
	}
}

// len returns the number of stored lines.
func (h *history) len() int { return h.fileLines + len(h.hot) }

// append stores a copy of a row that left the screen, which must have the
// current width. If the row before it was wrapped, it goes on with that line.
func (h *history) append(row []vt10x.Glyph) {
	cont, pad := false, 0
	if n := len(row); n > 0 && row[n-1].Wrapped() {
		cont = true
		for pad < n && row[n-1-pad].WrapPad() {
			pad++
		}
		row = row[:n-pad]
	}
	h.cells = append(h.cells[:0], row...)
	row = h.cells
	var meta lineMeta
	for i := range row {
		row[i].ClearWrap()
		if row[i].Wide() {
			meta |= metaWide
		}
	}
	n := len(row)
	if cont {
		meta |= metaCont
		h.scratch = encodeCells(h.scratch[:0], row)
	} else {
		n = vt10x.ContentLen(row)
		h.scratch = encodeLine(h.scratch[:0], row)
	}

	last := len(h.meta) - 1
	// A row that ended early for a two-column character is only full if such
	// a character follows.
	grow := h.grow && (!h.growPad || (len(row) > 0 && row[0].Wide()))
	if grow && h.meta[last].cells()+len(row) <= maxLineCells {
		// Even a blank rest keeps its row.
		n = h.meta[last].cells() + max(n, 1)
		h.meta[last] = lineMeta(n) | (h.meta[last] & metaWide) | meta
		h.hot[len(h.hot)-1] = append(h.hot[len(h.hot)-1], h.scratch...)
		h.rowCount++
	} else {
		n = min(n, int(metaCells))
		last++
		if last%blockLines == 0 {
			h.blockRow = append(h.blockRow, h.rowCount)
		}
		h.meta = append(h.meta, lineMeta(n)|meta)
		h.hot = append(h.hot, append([]byte(nil), h.scratch...))
		h.rowCount += countRows(row[:n], h.cols)
	}
	// A row that ended even earlier is not how this line would be wrapped:
	// what follows is stored as a line of its own.
	h.grow, h.growPad = cont && pad <= 1, pad == 1
	h.forget(last)

	h.hotBytes += len(h.scratch)
	if h.hotBytes > h.spillHigh && !h.noFile {
		if err := h.spill(); err != nil {
			h.noFile = true
		}
	}
}

// cut ends the newest line: the rows that followed it are gone.
func (h *history) cut() {
	if n := len(h.meta); n > 0 {
		h.meta[n-1] &^= metaCont
	}
	h.grow = false
}

// pop removes the newest line and returns it. cont reports whether the line
// before it goes on in it. ok is false when there is no line in memory.
func (h *history) pop() (line []vt10x.Glyph, cont, ok bool) {
	if len(h.hot) == 0 {
		return nil, false, false
	}
	last := len(h.meta) - 1
	line = append(line, h.content(last)...)
	h.rowCount -= h.lineRows(last)
	h.hotBytes -= len(h.hot[len(h.hot)-1])
	h.hot[len(h.hot)-1] = nil
	h.hot = h.hot[:len(h.hot)-1]
	h.meta = h.meta[:last]
	if last%blockLines == 0 {
		h.blockRow = h.blockRow[:len(h.blockRow)-1]
	}
	h.forget(last)
	// What comes next starts a new row, but the line before may have ended
	// in the middle of one.
	h.grow = false
	return line, last > 0 && h.meta[last-1]&metaCont != 0, true
}

// forget drops what is cached about line i, the newest one.
func (h *history) forget(i int) {
	if h.idxBlock == i/blockLines {
		h.idxBlock = -1
	}
	if h.curLine == i {
		h.curLine = -1
	}
}

// countRows returns how many rows a line takes at cols columns.
func countRows(line []vt10x.Glyph, cols int) int {
	if cols <= 0 {
		return 1
	}
	count := 1
	for end := vt10x.RowEnd(line, 0, cols); end < len(line); count++ {
		end = vt10x.RowEnd(line, end, cols)
	}
	return count
}

// setWidth wraps the lines at cols columns from now on.
func (h *history) setWidth(cols int) {
	if cols == h.cols {
		return
	}
	h.cols = cols
	h.rowCount = 0
	h.idxBlock = -1
	for i := range h.meta {
		if i%blockLines == 0 {
			h.blockRow[i/blockLines] = h.rowCount
		}
		h.rowCount += h.lineRows(i)
	}
}

// lineRows returns how many rows line i takes.
func (h *history) lineRows(i int) int {
	m := h.meta[i]
	n := m.cells()
	switch {
	case h.cols <= 0 || n <= h.cols:
		return 1
	case m&metaWide == 0 || h.cols == 1:
		return (n + h.cols - 1) / h.cols
	}
	// Rows have h.cols cells, or one less before a two-column character. Only
	// look at the line if that makes a difference.
	if lo, hi := (n+h.cols-1)/h.cols, (n+h.cols-2)/(h.cols-1); lo == hi {
		return lo
	}
	return countRows(h.content(i)[:n], h.cols)
}

// content returns line i, with at least as many cells as its meta entry
// says. The slice is valid until the next call.
func (h *history) content(i int) []vt10x.Glyph {
	if h.curLine != i {
		h.cur = h.line(i, h.cur)
		for len(h.cur) < h.meta[i].cells() {
			h.cur = append(h.cur, vt10x.Glyph{Char: ' ', FG: vt10x.DefaultFG, BG: vt10x.DefaultBG})
		}
		h.curLine = i
	}
	return h.cur
}

// rows returns how many rows the lines take at the current width.
func (h *history) rows() int { return h.rowCount }

// index loads the first rows of the lines in block b.
func (h *history) index(b int) {
	if h.idxBlock == b {
		return
	}
	h.idxRow = h.idxRow[:0]
	r := h.blockRow[b]
	for i := b * blockLines; i < min((b+1)*blockLines, len(h.meta)); i++ {
		h.idxRow = append(h.idxRow, r)
		r += h.lineRows(i)
	}
	h.idxBlock = b
}

// at returns the line that row v shows and the cells [start, end) of it;
// more is set when the line takes further rows. v must exist.
func (h *history) at(v int) (line, start, end int, more bool) {
	b := sort.SearchInts(h.blockRow, v+1) - 1
	h.index(b)
	k := sort.SearchInts(h.idxRow, v+1) - 1
	line = b*blockLines + k
	n := h.meta[line].cells()
	if h.cols <= 0 || n <= h.cols {
		return line, 0, n, false
	}
	sub := v - h.idxRow[k]
	if h.meta[line]&metaWide == 0 {
		start = sub * h.cols
		return line, start, min(start+h.cols, n), start+h.cols < n
	}
	cells := h.content(line)[:n]
	end = vt10x.RowEnd(cells, 0, h.cols)
	for ; sub > 0; sub-- {
		start, end = end, vt10x.RowEnd(cells, end, h.cols)
	}
	return line, start, end, end < n
}

// row returns the cells of row v, without the blanks that fill it up, and
// whether its text goes on in the next row. The slice is valid until the
// next call.
func (h *history) row(v int) (cells []vt10x.Glyph, wrapped bool) {
	line, start, end, more := h.at(v)
	cells = h.content(line)
	if more {
		return cells[start:end], true
	}
	// Trailing blanks can have colors; they are shown as far as they fit.
	end = len(cells)
	if h.cols > 0 {
		end = min(end, start+h.cols)
	}
	return cells[start:end], h.meta[line]&metaCont != 0
}

// rowOf returns the row that shows cell off of a line, or rows() if the
// line no longer exists.
func (h *history) rowOf(line, off int) int {
	if line >= len(h.meta) {
		return h.rowCount
	}
	h.index(line / blockLines)
	row := h.idxRow[line%blockLines]
	for {
		_, _, end, more := h.at(row)
		if off < end || !more {
			return row
		}
		row++
	}
}

// spill moves the oldest in-memory lines to the file until at most
// spillLow bytes remain in memory. The newest line stays, as it may grow.
func (h *history) spill() error {
	if h.file == nil {
		f, err := os.CreateTemp("", "go-ssh-history-*")
		if err != nil {
			return err
		}
		if runtime.GOOS != "windows" {
			// The open descriptor keeps the data; nothing is left behind
			// even if the app does not exit cleanly.
			os.Remove(f.Name())
		}
		h.file = f
	}
	w := bufio.NewWriterSize(&offsetWriter{f: h.file, off: h.fileEnd}, 1<<16)
	n, size := 0, h.hotBytes
	var lenBuf [binary.MaxVarintLen64]byte
	off := h.fileEnd
	blockOff := h.blockOff
	for n < len(h.hot)-1 && size > h.spillLow {
		if (h.fileLines+n)%blockLines == 0 {
			blockOff = append(blockOff, off)
		}
		l := h.hot[n]
		k := binary.PutUvarint(lenBuf[:], uint64(len(l)))
		w.Write(lenBuf[:k])
		w.Write(l)
		off += int64(k + len(l))
		size -= len(l)
		n++
	}
	if err := w.Flush(); err != nil {
		return err
	}
	h.blockOff = blockOff
	h.fileEnd = off
	// The last block may have been read while it was still being filled.
	h.dropBlock((h.fileLines - 1) / blockLines)
	h.fileLines += n
	h.hot = append([][]byte(nil), h.hot[n:]...)
	h.hotBytes = size
	return nil
}

type offsetWriter struct {
	f   *os.File
	off int64
}

func (w *offsetWriter) Write(p []byte) (int, error) {
	n, err := w.f.WriteAt(p, w.off)
	w.off += int64(n)
	return n, err
}

// line decodes line i (0 is the oldest) into dst. A line that cannot be
// read back is returned empty.
func (h *history) line(i int, dst []vt10x.Glyph) []vt10x.Glyph {
	dst = dst[:0]
	if i < 0 || i >= h.len() {
		return dst
	}
	if i >= h.fileLines {
		return decodeLine(dst, h.hot[i-h.fileLines])
	}
	blk, err := h.block(i / blockLines)
	if err != nil {
		return dst
	}
	return decodeLine(dst, blk.lines[i%blockLines])
}

// block returns block b of the file, from the cache or read from disk.
func (h *history) block(b int) (*histBlock, error) {
	h.tick++
	if blk, ok := h.cache[b]; ok {
		blk.used = h.tick
		return blk, nil
	}
	start := h.blockOff[b]
	end := h.fileEnd
	if b+1 < len(h.blockOff) {
		end = h.blockOff[b+1]
	}
	buf := make([]byte, end-start)
	if _, err := h.file.ReadAt(buf, start); err != nil {
		return nil, err
	}
	blk := &histBlock{size: len(buf), used: h.tick}
	for len(buf) > 0 {
		n, k := binary.Uvarint(buf)
		if k <= 0 || uint64(len(buf)-k) < n {
			return nil, errors.New("history: corrupt block")
		}
		blk.lines = append(blk.lines, buf[k:k+int(n)])
		buf = buf[k+int(n):]
	}
	if want := min(blockLines, h.fileLines-b*blockLines); len(blk.lines) != want {
		return nil, errors.New("history: short block")
	}
	h.cache[b] = blk
	h.cacheUsed += blk.size
	for h.cacheUsed > h.cacheBytes && len(h.cache) > 1 {
		oldest, ob := -1, uint64(0)
		for k, v := range h.cache {
			if k != b && (oldest < 0 || v.used < ob) {
				oldest, ob = k, v.used
			}
		}
		h.dropBlock(oldest)
	}
	return blk, nil
}

func (h *history) dropBlock(b int) {
	if blk, ok := h.cache[b]; ok {
		h.cacheUsed -= blk.size
		delete(h.cache, b)
	}
}

// close releases the file and memory.
func (h *history) close() {
	if h.file != nil {
		name := h.file.Name()
		h.file.Close()
		if runtime.GOOS == "windows" {
			os.Remove(name)
		}
		h.file = nil
	}
	h.noFile = true
	h.hot, h.hotBytes = nil, 0
	h.fileLines, h.fileEnd, h.blockOff = 0, 0, nil
	clear(h.cache)
	h.cacheUsed = 0
	h.meta, h.blockRow, h.rowCount = nil, nil, 0
	h.idxBlock, h.curLine, h.grow = -1, -1, false
}

// Line encoding: runs of cells with equal attributes, each
//
//	uvarint(mode) uvarint(fg) uvarint(bg) uvarint(cells) runes…
//
// with one UTF-8 rune per cell. A cell with zero-width runes is a run of its
// own whose cell count is 0, followed by its rune and uvarint(len(comb))
// comb. Trailing blank cells with default attributes are not stored.

func encodeLine(dst []byte, line []vt10x.Glyph) []byte {
	end := len(line)
	for end > 0 {
		g := line[end-1]
		if (g.Char != ' ' && g.Char != 0) || g.Comb != "" || g.Mode != 0 || g.FG != vt10x.DefaultFG || g.BG != vt10x.DefaultBG {
			break
		}
		end--
	}
	return encodeCells(dst, line[:end])
}

// encodeCells encodes all cells of line. Encoded parts of a line can be
// joined by joining their bytes.
func encodeCells(dst []byte, line []vt10x.Glyph) []byte {
	for i := 0; i < len(line); {
		g := line[i]
		dst = binary.AppendUvarint(dst, uint64(uint16(g.Mode)))
		dst = binary.AppendUvarint(dst, uint64(g.FG))
		dst = binary.AppendUvarint(dst, uint64(g.BG))
		if g.Comb != "" {
			dst = binary.AppendUvarint(dst, 0)
			dst = utf8.AppendRune(dst, g.Char)
			dst = binary.AppendUvarint(dst, uint64(len(g.Comb)))
			dst = append(dst, g.Comb...)
			i++
			continue
		}
		j := i + 1
		for j < len(line) && line[j].Comb == "" && line[j].Mode == g.Mode && line[j].FG == g.FG && line[j].BG == g.BG {
			j++
		}
		dst = binary.AppendUvarint(dst, uint64(j-i))
		for _, c := range line[i:j] {
			dst = utf8.AppendRune(dst, c.Char)
		}
		i = j
	}
	return dst
}

func decodeLine(dst []vt10x.Glyph, b []byte) []vt10x.Glyph {
	next := func() (uint64, bool) {
		v, k := binary.Uvarint(b)
		if k <= 0 {
			return 0, false
		}
		b = b[k:]
		return v, true
	}
	nextRune := func() rune {
		r, k := utf8.DecodeRune(b)
		b = b[k:]
		return r
	}
	for len(b) > 0 {
		mode, ok1 := next()
		fg, ok2 := next()
		bg, ok3 := next()
		n, ok4 := next()
		if !ok1 || !ok2 || !ok3 || !ok4 {
			break
		}
		g := vt10x.Glyph{Mode: int16(uint16(mode)), FG: vt10x.Color(fg), BG: vt10x.Color(bg)}
		if n == 0 {
			g.Char = nextRune()
			cl, ok := next()
			if !ok || uint64(len(b)) < cl {
				break
			}
			g.Comb = string(b[:cl])
			b = b[cl:]
			dst = append(dst, g)
			continue
		}
		for ; n > 0 && len(b) > 0; n-- {
			g.Char = nextRune()
			dst = append(dst, g)
		}
	}
	return dst
}
