// Package native holds the platform code Gio does not provide: file
// dialogs, drag and drop of files to and from the window, and the icon in
// the menu bar or notification area. macOS uses cgo and AppKit, Windows
// pure Go syscalls and COM, iOS and Android the system document pickers
// through gioui.org/x/explorer.
package native

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"gioui.org/app"
	"gioui.org/io/event"
)

// ErrCancelled is returned when the user dismisses a dialog.
var ErrCancelled = errors.New("cancelled")

// ErrUnsupported is returned on platforms without an implementation.
var ErrUnsupported = errors.New("not supported on this platform")

// Host is the native side of one window. Create it with New and pass every
// window event to Event, so it learns the native window handle.
type Host struct {
	mu     sync.Mutex
	win    *app.Window
	handle uintptr // NSView on macOS, HWND on Windows; 0 until known
	drop   DropHandler
	plat   platform
}

// New returns the Host for w; it is inert until the window's view event
// arrives.
func New(w *app.Window) *Host {
	h := &Host{win: w}
	h.platformInit()
	return h
}

// Event looks for the window's native view event.
func (h *Host) Event(e event.Event) {
	h.platformEvent(e)
	if v, ok := viewHandle(e); ok {
		h.mu.Lock()
		changed := v != h.handle
		h.handle = v
		h.mu.Unlock()
		if changed && v != 0 {
			h.attach(v)
		}
	}
}

func (h *Host) view() uintptr {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.handle
}

// OpenFiles shows a dialog to pick one or more existing files and returns
// their paths. It blocks; call it off the UI goroutine.
func (h *Host) OpenFiles(title string) ([]string, error) {
	return h.openFiles(title)
}

// OpenKeyFile shows a dialog to pick one private key file and returns its
// path. It starts in ~/.ssh when that exists and shows hidden files. It
// blocks; call it off the UI goroutine.
func (h *Host) OpenKeyFile(title string) (string, error) {
	return h.openKeyFile(title, sshDir())
}

// sshDir returns ~/.ssh if it exists, else "".
func sshDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(home, ".ssh")
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	return dir
}

// SaveFile shows a save dialog proposing name and returns the chosen path.
// The dialog itself asks before replacing an existing file. It blocks; call
// it off the UI goroutine.
func (h *Host) SaveFile(title, name string) (string, error) {
	return h.saveFile(title, name)
}

// FinishSave must be called once the file at a path SaveFile returned is
// written, with the error of writing it. On desktops it does nothing. On
// mobile, where SaveFile returns a scratch file, it asks where to export
// it, copies it there and removes the scratch file; it blocks.
func (h *Host) FinishSave(path string, err error) error {
	return h.finishSave(path, err)
}

// DropHandler receives files dragged over the window from other apps.
// Points are window pixels, origin top left, as Gio uses them. The calls
// come from the platform's UI thread and must not block.
type DropHandler interface {
	// DragOver reports whether files dropped at x, y would be taken.
	DragOver(x, y int) bool
	// DragExit is called when the drag leaves the window or is cancelled.
	DragExit()
	// Drop hands over the dropped paths; it reports whether they were taken.
	Drop(x, y int, paths []string) bool
}

// SetDropHandler makes the window accept dropped files and sends them to d.
func (h *Host) SetDropHandler(d DropHandler) {
	h.mu.Lock()
	h.drop = d
	h.mu.Unlock()
}

func (h *Host) dropHandler() DropHandler {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.drop
}

// DragItem is a remote file dragged out of the window. The file does not
// exist locally yet: the target (Finder, Explorer) asks for it on drop.
type DragItem struct {
	Name string
	Size int64 // -1 if unknown
	// Write is called from a background thread once the item was dropped;
	// it creates the file at dst and blocks until it is complete. Used where
	// the target names a destination path (macOS file promises).
	Write func(dst string) error
	// Open streams the file's content. Used where the target reads the data
	// itself (Windows virtual files); closing the reader early cancels.
	Open func() (io.ReadCloser, error)
	// Ended is called when the drag is over, from the platform's UI
	// thread; it must not block.
	Ended func(dropped bool)
}

// BeginDrag starts dragging item. Call it while the primary button is down
// and the pointer moves, from any goroutine. It reports whether a drag
// could be started.
func (h *Host) BeginDrag(item DragItem) bool {
	if item.Ended == nil {
		item.Ended = func(bool) {}
	}
	return h.beginDrag(item)
}
