package term

import (
	"bufio"
	"encoding/binary"
	"errors"
	"os"
	"runtime"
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
)

// history stores every line that left the top of the main screen, oldest
// first. It is not safe for concurrent use.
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
	}
}

// len returns the number of stored lines.
func (h *history) len() int { return h.fileLines + len(h.hot) }

// append stores a copy of line.
func (h *history) append(line []vt10x.Glyph) {
	h.scratch = encodeLine(h.scratch[:0], line)
	b := make([]byte, len(h.scratch))
	copy(b, h.scratch)
	h.hot = append(h.hot, b)
	h.hotBytes += len(b)
	if h.hotBytes > h.spillHigh && !h.noFile {
		if err := h.spill(); err != nil {
			h.noFile = true
		}
	}
}

// spill moves the oldest in-memory lines to the file until at most
// spillLow bytes remain in memory.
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
	for n < len(h.hot) && size > h.spillLow {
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
	line = line[:end]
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
