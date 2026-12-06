//go:build darwin && !ios

package native

/*
#cgo LDFLAGS: -framework UniformTypeIdentifiers

#include <stdint.h>
#include <stdlib.h>
#include <CoreFoundation/CoreFoundation.h>

void gossh_beginDrag(CFTypeRef view, uintptr_t id, const char *name);
*/
import "C"

import (
	"sync"
	"unsafe"
)

// Running drags, keyed by the id handed to Objective-C.
var (
	dragMu    sync.Mutex
	dragID    uintptr
	dragItems = map[uintptr]DragItem{}
)

func (h *Host) beginDrag(item DragItem) bool {
	view := h.view()
	if view == 0 {
		return false
	}
	dragMu.Lock()
	dragID++
	id := dragID
	dragItems[id] = item
	dragMu.Unlock()
	cn := C.CString(item.Name)
	defer C.free(unsafe.Pointer(cn))
	C.gossh_beginDrag(C.CFTypeRef(view), C.uintptr_t(id), cn)
	return true
}

func dragItem(id C.uintptr_t) (DragItem, bool) {
	dragMu.Lock()
	defer dragMu.Unlock()
	it, ok := dragItems[uintptr(id)]
	return it, ok
}

// gosshPromiseWrite runs on an operation queue thread: it writes the file
// and returns NULL, or a malloc'ed error message.
//
//export gosshPromiseWrite
func gosshPromiseWrite(id C.uintptr_t, path *C.char) *C.char {
	it, ok := dragItem(id)
	if !ok {
		return C.CString("the drag is no longer known")
	}
	if err := it.Write(C.GoString(path)); err != nil {
		return C.CString(err.Error())
	}
	return nil
}

//export gosshDragEnded
func gosshDragEnded(id C.uintptr_t, dropped C.int) {
	it, ok := dragItem(id)
	if !ok {
		return
	}
	if dropped == 0 {
		// Nothing will ask for the file any more.
		dragMu.Lock()
		delete(dragItems, uintptr(id))
		dragMu.Unlock()
	}
	it.Ended(dropped != 0)
}

//export gosshPromiseDone
func gosshPromiseDone(id C.uintptr_t) {
	dragMu.Lock()
	delete(dragItems, uintptr(id))
	dragMu.Unlock()
}
