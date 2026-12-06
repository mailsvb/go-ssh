//go:build darwin && !ios

package native

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -Wno-deprecated-declarations
#cgo LDFLAGS: -framework AppKit -framework Foundation

#include <stdint.h>
#include <CoreFoundation/CoreFoundation.h>

void gossh_openFiles(CFTypeRef view, uintptr_t id, const char *title);
void gossh_openKeyFile(CFTypeRef view, uintptr_t id, const char *title, const char *dir);
void gossh_saveFile(CFTypeRef view, uintptr_t id, const char *title, const char *name);
*/
import "C"

import (
	"bytes"
	"sync"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"
)

type platform struct{}

func viewHandle(e event.Event) (uintptr, bool) {
	if v, ok := e.(app.AppKitViewEvent); ok {
		return v.View, true
	}
	return 0, false
}

func (h *Host) attach(view uintptr) { attachDrop(h, view) }

// Pending dialog answers, keyed by the id handed to Objective-C.
var (
	callMu  sync.Mutex
	callID  uintptr
	pending = map[uintptr]chan []string{}
)

func newCall() (uintptr, chan []string) {
	callMu.Lock()
	defer callMu.Unlock()
	callID++
	ch := make(chan []string, 1)
	pending[callID] = ch
	return callID, ch
}

//export gosshDialogDone
func gosshDialogDone(id C.uintptr_t, buf *C.char, n C.int) {
	callMu.Lock()
	ch := pending[uintptr(id)]
	delete(pending, uintptr(id))
	callMu.Unlock()
	if ch == nil {
		return
	}
	if buf == nil {
		ch <- nil
		return
	}
	var paths []string
	for _, p := range bytes.Split(C.GoBytes(unsafe.Pointer(buf), n), []byte{0}) {
		if len(p) > 0 {
			paths = append(paths, string(p))
		}
	}
	ch <- paths
}

func (h *Host) openFiles(title string) ([]string, error) {
	id, ch := newCall()
	ct := C.CString(title)
	defer C.free(unsafe.Pointer(ct))
	C.gossh_openFiles(C.CFTypeRef(h.view()), C.uintptr_t(id), ct)
	paths := <-ch
	if len(paths) == 0 {
		return nil, ErrCancelled
	}
	return paths, nil
}

func (h *Host) openKeyFile(title, dir string) (string, error) {
	id, ch := newCall()
	ct, cd := C.CString(title), C.CString(dir)
	defer C.free(unsafe.Pointer(ct))
	defer C.free(unsafe.Pointer(cd))
	C.gossh_openKeyFile(C.CFTypeRef(h.view()), C.uintptr_t(id), ct, cd)
	paths := <-ch
	if len(paths) == 0 {
		return "", ErrCancelled
	}
	return paths[0], nil
}

func (h *Host) saveFile(title, name string) (string, error) {
	id, ch := newCall()
	ct, cn := C.CString(title), C.CString(name)
	defer C.free(unsafe.Pointer(ct))
	defer C.free(unsafe.Pointer(cn))
	C.gossh_saveFile(C.CFTypeRef(h.view()), C.uintptr_t(id), ct, cn)
	paths := <-ch
	if len(paths) == 0 {
		return "", ErrCancelled
	}
	return paths[0], nil
}
