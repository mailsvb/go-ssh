package native

import (
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The notification area reports clicks as messages to a window. The tray has
// its own, never shown, with its own message loop on a locked OS thread. It
// must be a top-level window: message-only ones miss the broadcast that asks
// for the icon again after a restart of Explorer. A second copy of the app
// finds it by its class and title and asks it to open the app's window.

var (
	procRegisterClassEx          = user32.NewProc("RegisterClassExW")
	procCreateWindowEx           = user32.NewProc("CreateWindowExW")
	procDefWindowProc            = user32.NewProc("DefWindowProcW")
	procGetMessage               = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessage          = user32.NewProc("DispatchMessageW")
	procRegisterWindowMessage    = user32.NewProc("RegisterWindowMessageW")
	procFindWindow               = user32.NewProc("FindWindowW")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procShowWindow               = user32.NewProc("ShowWindow")
	procIsIconic                 = user32.NewProc("IsIconic")
	procLoadImage                = user32.NewProc("LoadImageW")
	procLoadIcon                 = user32.NewProc("LoadIconW")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procSetThreadDpiAwareness    = user32.NewProc("SetThreadDpiAwarenessContext")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenu               = user32.NewProc("AppendMenuW")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")

	procShellNotifyIcon = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandle = kernel32.NewProc("GetModuleHandleW")
)

const (
	trayClass = "go-ssh-tray"

	wmNull        = 0x0000
	wmContextMenu = 0x007b
	wmTrayNotify  = 0x8000 + 0x6a2 // WM_APP + n: from the notification area
	wmTrayShow    = 0x8000 + 0x6a3 // from a second copy of the app

	ninSelect    = 0x0400 // click
	ninKeySelect = 0x0401 // Enter or Space

	nimAdd        = 0
	nimDelete     = 2
	nimSetVersion = 4

	nifMessage = 0x01
	nifIcon    = 0x02
	nifTip     = 0x04
	nifShowTip = 0x80

	notifyIconVersion4 = 4

	mfString    = 0x000
	mfGrayed    = 0x001
	mfPopup     = 0x010
	mfSeparator = 0x800

	tpmRightButton = 0x002
	tpmReturnCmd   = 0x100

	swHide    = 0
	swShow    = 5
	swRestore = 9

	smCXSmIcon     = 49
	smCYSmIcon     = 50
	imageIcon      = 1
	appIconID      = 1     // in rsrc_windows_*.syso
	idiApplication = 32512 // the system's default icon

	// Menu commands; 0 means nothing was picked.
	cmdOpen    = 1
	cmdExit    = 2
	cmdConnect = 100 // plus the index of the connection
)

// dpiPerMonitorV2 is DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, what Gio's
// window threads use.
const dpiPerMonitorV2 = ^uintptr(3) // -4

// wndClassEx is WNDCLASSEXW.
type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSm     uintptr
}

// notifyIconData is NOTIFYICONDATAW.
type notifyIconData struct {
	size            uint32
	hwnd            uintptr
	id              uint32
	flags           uint32
	callbackMessage uint32
	icon            uintptr
	tip             [128]uint16
	state           uint32
	stateMask       uint32
	info            [256]uint16
	version         uint32
	infoTitle       [64]uint16
	infoFlags       uint32
	guid            windows.GUID
	balloonIcon     uintptr
}

// message is MSG.
type message struct {
	hwnd    uintptr
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	x, y    int32
	private uint32
}

// tray is the state of the one tray.
var tray struct {
	sync.Mutex
	handler TrayHandler
	hwnd    uintptr
	icon    uintptr
	// shown is whether the notification area has taken the icon.
	shown  bool
	conns  []TrayConnection
	locked bool

	taskbarCreated uintptr // message; only used on the tray's thread
}

// StartTray puts the icon into the notification area and sends what the user
// picks to t. The menu has no connections until SetTrayConnections. instance
// is what a second copy of the app passes to ActivateRunning to find this
// one.
func (h *Host) StartTray(t TrayHandler, instance string) {
	tray.Lock()
	tray.handler, tray.locked = t, true
	tray.Unlock()
	ready := make(chan struct{})
	go func() {
		// Never unlocked: the thread ends with its message loop.
		runtime.LockOSThread()
		ok := createTray(instance)
		close(ready)
		if ok {
			trayLoop()
		}
	}()
	<-ready
}

// HasTray reports whether the icon is there to bring back a hidden window.
func (h *Host) HasTray() bool {
	tray.Lock()
	defer tray.Unlock()
	return tray.shown
}

// StopTray removes the icon.
func (h *Host) StopTray() {
	tray.Lock()
	shown, hwnd := tray.shown, tray.hwnd
	tray.handler, tray.shown = nil, false
	tray.Unlock()
	if shown {
		notifyIcon(nimDelete, &notifyIconData{hwnd: hwnd})
	}
}

// SetTrayConnections replaces the entries of the Connect menu. locked says
// that they are not known yet.
func (h *Host) SetTrayConnections(list []TrayConnection, locked bool) {
	tray.Lock()
	tray.conns, tray.locked = list, locked
	tray.Unlock()
}

// ShowWindow shows the window, hidden or not, in front of all others. It
// waits for the window's thread, so call it off the UI goroutine, which that
// thread may be waiting for.
func (h *Host) ShowWindow() {
	hwnd := h.view()
	if hwnd == 0 {
		return
	}
	// Restoring also un-maximizes a window that is not minimized.
	cmd := uintptr(swShow)
	if r, _, _ := procIsIconic.Call(hwnd); r != 0 {
		cmd = swRestore
	}
	procShowWindow.Call(hwnd, cmd)
	procSetForegroundWindow.Call(hwnd)
}

// HideWindow takes the window off the screen and the taskbar until
// ShowWindow.
func (h *Host) HideWindow() {
	if hwnd := h.view(); hwnd != 0 {
		onWindowThread(func() { procShowWindow.Call(hwnd, swHide) })
	}
}

// ActivateRunning opens the window of a running copy of the app that passed
// the same instance to StartTray. It reports whether there is one.
func ActivateRunning(instance string) bool {
	class, _ := windows.UTF16PtrFromString(trayClass)
	title, err := windows.UTF16PtrFromString(instance)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		return false
	}
	// This copy was just started by the user, so it may pass on the right to
	// come to the front.
	var pid uint32
	procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	procAllowSetForegroundWindow.Call(uintptr(pid))
	r, _, _ := procPostMessage.Call(hwnd, wmTrayShow, 0, 0)
	return r != 0
}

// createTray makes the tray's window and adds the icon.
func createTray(instance string) bool {
	if procSetThreadDpiAwareness.Find() == nil { // Windows 10 1607
		procSetThreadDpiAwareness.Call(dpiPerMonitorV2)
	}
	module, _, _ := procGetModuleHandle.Call(0)
	class, _ := windows.UTF16PtrFromString(trayClass)
	title, err := windows.UTF16PtrFromString(instance)
	if err != nil {
		return false
	}
	wc := wndClassEx{wndProc: syscall.NewCallback(trayProc), instance: module, className: class}
	wc.size = uint32(unsafe.Sizeof(wc))
	if r, _, _ := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return false
	}
	name, _ := windows.UTF16PtrFromString("TaskbarCreated")
	tray.taskbarCreated, _, _ = procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(name)))
	hwnd, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		0, 0, 0, 0, 0, 0, 0, module, 0)
	if hwnd == 0 {
		return false
	}
	w, _, _ := procGetSystemMetrics.Call(smCXSmIcon)
	h, _, _ := procGetSystemMetrics.Call(smCYSmIcon)
	icon, _, _ := procLoadImage.Call(module, appIconID, imageIcon, w, h, 0)
	if icon == 0 {
		icon, _, _ = procLoadIcon.Call(0, idiApplication)
	}
	tray.Lock()
	tray.hwnd, tray.icon = hwnd, icon
	tray.Unlock()
	addTrayIcon()
	return true
}

// addTrayIcon adds the icon to the notification area. It fails while there
// is none, such as early in a logon; Explorer announces it later.
func addTrayIcon() {
	tray.Lock()
	active := tray.handler != nil
	d := notifyIconData{
		hwnd:            tray.hwnd,
		flags:           nifMessage | nifIcon | nifTip | nifShowTip,
		callbackMessage: wmTrayNotify,
		icon:            tray.icon,
	}
	tray.Unlock()
	if !active {
		return
	}
	copy(d.tip[:], windows.StringToUTF16("go-ssh"))
	// Not under the lock: trayProc takes it, and Windows may call that while
	// this waits for Explorer.
	shown := notifyIcon(nimAdd, &d)
	if shown {
		d.version = notifyIconVersion4
		notifyIcon(nimSetVersion, &d)
	}
	tray.Lock()
	tray.shown = shown
	tray.Unlock()
}

func notifyIcon(msg uintptr, d *notifyIconData) bool {
	d.size = uint32(unsafe.Sizeof(*d))
	r, _, _ := procShellNotifyIcon.Call(msg, uintptr(unsafe.Pointer(d)))
	return r != 0
}

func trayLoop() {
	var m message
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func trayProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	tray.Lock()
	t := tray.handler
	tray.Unlock()
	switch {
	case msg == wmTrayShow:
		if t != nil {
			t.TrayOpen()
		}
		return 0
	case msg == wmTrayNotify:
		if t == nil {
			return 0
		}
		switch lparam & 0xffff {
		case ninSelect, ninKeySelect:
			t.TrayOpen()
		case wmContextMenu:
			trayMenu(hwnd, t, int(int16(wparam)), int(int16(wparam>>16)))
		}
		return 0
	case msg == tray.taskbarCreated && msg != 0:
		addTrayIcon()
		return 0
	}
	r, _, _ := procDefWindowProc.Call(hwnd, msg, wparam, lparam)
	return r
}

// trayMenu shows the menu at the screen point x, y and runs what is picked.
func trayMenu(hwnd uintptr, t TrayHandler, x, y int) {
	tray.Lock()
	conns, locked := tray.conns, tray.locked
	tray.Unlock()

	sub, _, _ := procCreatePopupMenu.Call()
	for i, c := range conns {
		appendMenu(sub, mfString, cmdConnect+uintptr(i), menuText(c.Name))
	}
	if len(conns) == 0 {
		appendMenu(sub, mfString|mfGrayed, 0, trayPlaceholder(locked))
	}
	menu, _, _ := procCreatePopupMenu.Call()
	defer procDestroyMenu.Call(menu) // and its submenu
	appendMenu(menu, mfString, cmdOpen, trayTextOpen)
	appendMenu(menu, mfPopup, sub, trayTextConnect)
	procAppendMenu.Call(menu, mfSeparator, 0, 0)
	appendMenu(menu, mfString, cmdExit, trayTextExit)

	// Only the menu of a foreground window closes on a click elsewhere, and
	// the message makes it close the next time as well.
	procSetForegroundWindow.Call(hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd, uintptr(x), uintptr(y), 0, hwnd, 0)
	procPostMessage.Call(hwnd, wmNull, 0, 0)

	switch i := int(cmd) - cmdConnect; {
	case cmd == cmdOpen:
		t.TrayOpen()
	case cmd == cmdExit:
		t.TrayExit()
	case i >= 0 && i < len(conns):
		t.TrayConnect(conns[i].ID)
	}
}

func appendMenu(menu, flags, id uintptr, text string) {
	p, err := windows.UTF16PtrFromString(text)
	if err != nil {
		p, _ = windows.UTF16PtrFromString("?")
	}
	procAppendMenu.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
}

// menuText makes s show as it is: & marks a shortcut key in a menu and a tab
// starts another column.
func menuText(s string) string {
	return strings.NewReplacer("&", "&&", "\t", " ").Replace(s)
}
