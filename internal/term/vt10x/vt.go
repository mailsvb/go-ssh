package vt10x

import (
	"bufio"
	"fmt"
	"io"
	"io/ioutil"
)

// Terminal represents the virtual terminal emulator.
type Terminal interface {
	// View displays the virtual terminal.
	View

	// Write parses input and writes terminal changes to state.
	io.Writer

	// Parse blocks on read on pty or io.Reader, then parses sequences until
	// buffer empties. State is locked as soon as first rune is read, and unlocked
	// when buffer is empty.
	Parse(bf *bufio.Reader) error
}

// View represents the view of the virtual terminal emulator.
type View interface {
	// String dumps the virtual terminal contents.
	fmt.Stringer

	// Size returns the size of the virtual terminal.
	Size() (cols, rows int)

	// Resize changes the size of the virtual terminal.
	Resize(cols, rows int)

	// Mode returns the current terminal mode.//
	Mode() ModeFlag

	// Title represents the title of the console window.
	Title() string

	// ResetModes drops what a program that ended without cleaning up has left
	// behind; the text on the main screen stays.
	ResetModes()

	// Cell returns the glyph containing the character code, foreground color, and
	// background color at position (x, y) relative to the top left of the terminal.
	Cell(x, y int) Glyph

	// Cursor returns the current position of the cursor.
	Cursor() Cursor

	// CursorVisible returns the visible state of the cursor.
	CursorVisible() bool

	// Lock locks the state object's mutex.
	Lock()

	// Unlock resets change flags and unlocks the state object's mutex.
	Unlock()
}

type TerminalOption func(*TerminalInfo)

type TerminalInfo struct {
	w          io.Writer
	cols, rows int
	scrollOut  func(line []Glyph)
	scrollBack func() (line []Glyph, cont, ok bool)
	scrollCut  func()
}

func WithWriter(w io.Writer) TerminalOption {
	return func(info *TerminalInfo) {
		info.w = w
	}
}

func WithSize(cols, rows int) TerminalOption {
	return func(info *TerminalInfo) {
		info.cols = cols
		info.rows = rows
	}
}

// WithScrollOut sets a function that receives each line of the main screen
// that leaves the top of the screen: scrolled away, dropped by a resize or
// cleared with ED 2. It is called with the state locked; the slice is only
// valid during the call. Lines of the alternate screen are never passed. If
// the last cell is Wrapped, the next line passed goes on with the same text.
func WithScrollOut(f func(line []Glyph)) TerminalOption {
	return func(info *TerminalInfo) {
		info.scrollOut = f
	}
}

// WithScrollBack lets a resize take lines back that were passed to the
// function set with WithScrollOut.
//
// pull removes and returns the newest line, with all rows it was wrapped
// over; the terminal keeps the slice. cont reports whether the line before it
// goes on in the returned one. cut is called when the line passed last will
// not go on after all, because the row that followed it was cleared.
func WithScrollBack(pull func() (line []Glyph, cont, ok bool), cut func()) TerminalOption {
	return func(info *TerminalInfo) {
		info.scrollBack, info.scrollCut = pull, cut
	}
}

// New returns a new virtual terminal emulator.
func New(opts ...TerminalOption) Terminal {
	info := TerminalInfo{
		w:    ioutil.Discard,
		cols: 80,
		rows: 24,
	}
	for _, opt := range opts {
		opt(&info)
	}
	return newTerminal(info)
}
