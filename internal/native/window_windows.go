package native

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Gio runs each window's message loop on its own locked OS thread. OLE drag
// and drop must be set up on that thread, so the window procedure is
// replaced by one that runs queued Go functions on a private message and
// passes everything else on to Gio.

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	procSetWindowLongPtr = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProc   = user32.NewProc("CallWindowProcW")
	procPostMessage      = user32.NewProc("PostMessageW")
	procScreenToClient   = user32.NewProc("ScreenToClient")

	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procOleInitialize    = ole32.NewProc("OleInitialize")
	procRegisterDragDrop = ole32.NewProc("RegisterDragDrop")
	procRevokeDragDrop   = ole32.NewProc("RevokeDragDrop")
	procReleaseStgMedium = ole32.NewProc("ReleaseStgMedium")
	procDoDragDrop       = ole32.NewProc("DoDragDrop")

	shell32            = windows.NewLazySystemDLL("shell32.dll")
	procDragQueryFileW = shell32.NewProc("DragQueryFileW")

	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalAlloc  = kernel32.NewProc("GlobalAlloc")
	procGlobalLock   = kernel32.NewProc("GlobalLock")
	procGlobalUnlock = kernel32.NewProc("GlobalUnlock")
	procGlobalFree   = kernel32.NewProc("GlobalFree")
)

const (
	gwlpWndProc = ^uintptr(3) // -4
	wmDestroy   = 0x0002
	wmRunQueued = 0x8000 + 0x6a1 // WM_APP + n
)

// winThread is the window thread of the one go-ssh window.
var winThread struct {
	sync.Mutex
	hwnd    uintptr
	oldProc uintptr
	queue   []func()
}

var wndProcCallback = syscall.NewCallback(wndProc)

func wndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch msg {
	case wmRunQueued:
		winThread.Lock()
		q := winThread.queue
		winThread.queue = nil
		winThread.Unlock()
		for _, f := range q {
			f()
		}
		return 0
	case wmDestroy:
		procRevokeDragDrop.Call(hwnd)
	}
	winThread.Lock()
	old := winThread.oldProc
	winThread.Unlock()
	r, _, _ := procCallWindowProc.Call(old, hwnd, msg, wparam, lparam)
	return r
}

// attachWindow hooks the window procedure of hwnd and sets up OLE there.
func attachWindow(h *Host, hwnd uintptr) {
	winThread.Lock()
	if winThread.hwnd == hwnd {
		winThread.Unlock()
		return
	}
	winThread.hwnd = hwnd
	old, _, _ := procSetWindowLongPtr.Call(hwnd, gwlpWndProc, wndProcCallback)
	winThread.oldProc = old
	winThread.Unlock()
	onWindowThread(func() {
		procOleInitialize.Call(0)
		registerDropTarget(h, hwnd)
	})
}

// onWindowThread runs f on the window's thread, asynchronously.
func onWindowThread(f func()) bool {
	winThread.Lock()
	hwnd := winThread.hwnd
	if hwnd == 0 {
		winThread.Unlock()
		return false
	}
	winThread.queue = append(winThread.queue, f)
	winThread.Unlock()
	r, _, _ := procPostMessage.Call(hwnd, wmRunQueued, 0, 0)
	return r != 0
}

// clientPoint converts a screen point packed as POINTL to window pixels.
func clientPoint(hwnd, pt uintptr) (x, y int) {
	p := struct{ X, Y int32 }{int32(uint32(pt)), int32(uint32(pt >> 32))}
	procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	return int(p.X), int(p.Y)
}
