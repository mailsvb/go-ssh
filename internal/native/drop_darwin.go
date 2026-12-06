//go:build darwin && !ios

package native

/*
#include <stdint.h>
#include <CoreFoundation/CoreFoundation.h>

void gossh_attachDrop(CFTypeRef view);
*/
import "C"

import (
	"bytes"
	"sync/atomic"
	"unsafe"
)

// dropHost is the Host whose view takes drops; go-ssh has one window.
var dropHost atomic.Pointer[Host]

func attachDrop(h *Host, view uintptr) {
	dropHost.Store(h)
	C.gossh_attachDrop(C.CFTypeRef(view))
}

func currentDropHandler() DropHandler {
	if h := dropHost.Load(); h != nil {
		return h.dropHandler()
	}
	return nil
}

//export gosshDragOver
func gosshDragOver(x, y C.double) C.int {
	if d := currentDropHandler(); d != nil && d.DragOver(int(x), int(y)) {
		return 1
	}
	return 0
}

//export gosshDragExit
func gosshDragExit() {
	if d := currentDropHandler(); d != nil {
		d.DragExit()
	}
}

//export gosshDrop
func gosshDrop(x, y C.double, buf *C.char, n C.int) C.int {
	d := currentDropHandler()
	if d == nil {
		return 0
	}
	var paths []string
	for _, p := range bytes.Split(C.GoBytes(unsafe.Pointer(buf), n), []byte{0}) {
		if len(p) > 0 {
			paths = append(paths, string(p))
		}
	}
	if len(paths) == 0 || !d.Drop(int(x), int(y), paths) {
		return 0
	}
	return 1
}
