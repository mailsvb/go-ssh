//go:build darwin && !ios

package native

/*
#include <stdlib.h>
#include <CoreFoundation/CoreFoundation.h>

void gossh_startTray(const char *open, const char *connect, const char *exit);
void gossh_stopTray(void);
void gossh_setTrayConnections(const void *buf, int n, const char *placeholder);
void gossh_showWindow(CFTypeRef view);
void gossh_hideWindow(CFTypeRef view);
*/
import "C"

import (
	"strings"
	"sync/atomic"
	"unsafe"
)

// trayTarget is the handler of the one tray; nil while there is none.
var trayTarget atomic.Pointer[TrayHandler]

// StartTray puts the icon into the menu bar and sends what the user picks to
// t. The menu has no connections until SetTrayConnections. instance is not
// used on macOS, where the system keeps a second copy from starting.
func (h *Host) StartTray(t TrayHandler, instance string) {
	trayTarget.Store(&t)
	open, connect, exit := C.CString(trayTextOpen), C.CString(trayTextConnect), C.CString(trayTextExit)
	defer C.free(unsafe.Pointer(open))
	defer C.free(unsafe.Pointer(connect))
	defer C.free(unsafe.Pointer(exit))
	C.gossh_startTray(open, connect, exit)
	h.SetTrayConnections(nil, true)
}

// HasTray reports whether the icon is there to bring back a hidden window.
func (h *Host) HasTray() bool { return trayTarget.Load() != nil }

// StopTray removes the icon.
func (h *Host) StopTray() {
	if trayTarget.Swap(nil) != nil {
		C.gossh_stopTray()
	}
}

// SetTrayConnections replaces the entries of the Connect menu. locked says
// that they are not known yet.
func (h *Host) SetTrayConnections(list []TrayConnection, locked bool) {
	if !h.HasTray() {
		return
	}
	var b strings.Builder
	for _, c := range list {
		b.WriteString(strings.ReplaceAll(c.ID, "\x00", ""))
		b.WriteByte(0)
		b.WriteString(strings.ReplaceAll(c.Name, "\x00", ""))
		b.WriteByte(0)
	}
	buf := C.CBytes([]byte(b.String()))
	defer C.free(buf)
	text := C.CString(trayPlaceholder(locked))
	defer C.free(unsafe.Pointer(text))
	C.gossh_setTrayConnections(buf, C.int(b.Len()), text)
}

// ShowWindow shows the window, hidden or not, in front of all others. Call
// it off the UI goroutine.
func (h *Host) ShowWindow() {
	if v := h.view(); v != 0 {
		C.gossh_showWindow(C.CFTypeRef(v))
	}
}

// HideWindow takes the window off the screen until ShowWindow.
func (h *Host) HideWindow() {
	if v := h.view(); v != 0 {
		C.gossh_hideWindow(C.CFTypeRef(v))
	}
}

// ActivateRunning does nothing on macOS: the system itself shows the running
// app when it is started again.
func ActivateRunning(instance string) bool { return false }

//export gosshTrayOpen
func gosshTrayOpen() {
	if t := trayTarget.Load(); t != nil {
		(*t).TrayOpen()
	}
}

//export gosshTrayConnect
func gosshTrayConnect(id *C.char) {
	if t := trayTarget.Load(); t != nil {
		(*t).TrayConnect(C.GoString(id))
	}
}

//export gosshTrayExit
func gosshTrayExit() {
	if t := trayTarget.Load(); t != nil {
		(*t).TrayExit()
	}
}
