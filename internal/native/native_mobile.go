//go:build ios || android

package native

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"gioui.org/io/event"
	"gioui.org/x/explorer"
)

// On iOS and Android files live behind the system document picker, not at
// paths. Picked files are copied into the app's cache so the rest of the
// app can keep working with paths; saved files are written there first and
// exported by FinishSave. There is no drag and drop.

// keepImports is how long copies of picked files stay in the cache. They
// are read by uploads that may still be queued when the next pick happens.
const keepImports = time.Hour

type platform struct {
	ex *explorer.Explorer
}

func (h *Host) platformInit() { h.plat.ex = explorer.NewExplorer(h.win) }

func (h *Host) platformEvent(e event.Event) { h.plat.ex.ListenEvents(e) }

func viewHandle(event.Event) (uintptr, bool) { return 0, false }

func (h *Host) attach(uintptr) {}

func (h *Host) beginDrag(DragItem) bool { return false }

// scratchDir returns a new, empty directory below the app's cache.
func scratchDir(kind string) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	parent := filepath.Join(base, "go-ssh", kind)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, "")
}

// pruneScratch removes directories made by scratchDir(kind) more than age
// ago.
func pruneScratch(kind string, age time.Duration) {
	base, err := os.UserCacheDir()
	if err != nil {
		return
	}
	parent := filepath.Join(base, "go-ssh", kind)
	ents, _ := os.ReadDir(parent)
	for _, e := range ents {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > age {
			os.RemoveAll(filepath.Join(parent, e.Name()))
		}
	}
}

func pickerErr(err error) error {
	if errors.Is(err, explorer.ErrUserDecline) {
		return ErrCancelled
	}
	return err
}

// importFile lets the user pick one file and copies it into the cache.
func (h *Host) importFile() (string, error) {
	r, err := h.plat.ex.ChooseFile()
	if err != nil {
		return "", pickerErr(err)
	}
	defer r.Close()
	name := "file"
	if n, ok := r.(interface{ Name() string }); ok {
		if b := filepath.Base(n.Name()); b != "" && b != "." && b != "/" {
			name = b
		}
	}
	pruneScratch("import", keepImports)
	dir, err := scratchDir("import")
	if err != nil {
		return "", err
	}
	dst := filepath.Join(dir, name)
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dst, nil
}

// The mobile pickers take one file at a time.
func (h *Host) openFiles(string) ([]string, error) {
	p, err := h.importFile()
	if err != nil {
		return nil, err
	}
	return []string{p}, nil
}

func (h *Host) openKeyFile(string, string) (string, error) { return h.importFile() }

func (h *Host) saveFile(_, name string) (string, error) {
	pruneScratch("export", keepImports)
	dir, err := scratchDir("export")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(name)), nil
}

func (h *Host) finishSave(path string, err error) error {
	defer os.RemoveAll(filepath.Dir(path))
	if err != nil {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	w, err := h.plat.ex.CreateFile(filepath.Base(path))
	if err != nil {
		return pickerErr(err)
	}
	if w == nil { // explorer returns no error when it cannot stage the file
		return errors.New("cannot export the file")
	}
	_, err = io.Copy(w, src)
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	return err
}
