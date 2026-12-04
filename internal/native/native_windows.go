package native

import (
	"runtime"
	"syscall"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"
	"golang.org/x/sys/windows"
)

type platform struct{}

func viewHandle(e event.Event) (uintptr, bool) {
	if v, ok := e.(app.Win32ViewEvent); ok {
		return v.HWND, true
	}
	return 0, false
}

func (h *Host) attach(hwnd uintptr) { attachWindow(h, hwnd) }

var (
	comdlg32             = windows.NewLazySystemDLL("comdlg32.dll")
	procGetOpenFileNameW = comdlg32.NewProc("GetOpenFileNameW")
	procGetSaveFileNameW = comdlg32.NewProc("GetSaveFileNameW")
	procCommDlgExtError  = comdlg32.NewProc("CommDlgExtendedError")
)

// openFileName is OPENFILENAMEW.
type openFileName struct {
	structSize      uint32
	owner           uintptr
	instance        uintptr
	filter          *uint16
	customFilter    *uint16
	maxCustomFilter uint32
	filterIndex     uint32
	file            *uint16
	maxFile         uint32
	fileTitle       *uint16
	maxFileTitle    uint32
	initialDir      *uint16
	title           *uint16
	flags           uint32
	fileOffset      uint16
	fileExtension   uint16
	defExt          *uint16
	custData        uintptr
	fnHook          uintptr
	templateName    *uint16
	pvReserved      uintptr
	dwReserved      uint32
	flagsEx         uint32
}

const (
	ofnOverwritePrompt   = 0x2
	ofnNoChangeDir       = 0x8
	ofnAllowMultiSelect  = 0x200
	ofnPathMustExist     = 0x800
	ofnFileMustExist     = 0x1000
	ofnExplorer          = 0x80000
	ofnDontAddToRecent   = 0x2000000
	dialogBufferUTF16Len = 1 << 16
)

// dialogOptions are the optional settings of runDialog.
type dialogOptions struct {
	filter string // "Name\x00pattern\x00…"; default: all files
	dir    string // initial folder
}

func (h *Host) runDialog(proc *windows.LazyProc, title, name string, flags uint32, opts dialogOptions) ([]uint16, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
		defer windows.CoUninitialize()
	}
	buf := make([]uint16, dialogBufferUTF16Len)
	copy(buf, windows.StringToUTF16(name))
	if opts.filter == "" {
		opts.filter = "All files (*.*)\x00*.*\x00"
	}
	filter := windows.StringToUTF16(opts.filter)
	t, _ := windows.UTF16PtrFromString(title)
	ofn := openFileName{
		owner:   h.view(),
		filter:  &filter[0],
		file:    &buf[0],
		maxFile: uint32(len(buf)),
		title:   t,
		flags:   flags | ofnExplorer | ofnNoChangeDir | ofnDontAddToRecent,
	}
	if opts.dir != "" {
		ofn.initialDir, _ = windows.UTF16PtrFromString(opts.dir)
	}
	ofn.structSize = uint32(unsafe.Sizeof(ofn))
	if r, _, _ := proc.Call(uintptr(unsafe.Pointer(&ofn))); r == 0 {
		if code, _, _ := procCommDlgExtError.Call(); code != 0 {
			return nil, syscall.Errno(code)
		}
		return nil, ErrCancelled
	}
	return buf, nil
}

func (h *Host) openFiles(title string) ([]string, error) {
	buf, err := h.runDialog(procGetOpenFileNameW, title, "",
		ofnAllowMultiSelect|ofnFileMustExist|ofnPathMustExist, dialogOptions{})
	if err != nil {
		return nil, err
	}
	// One file: its full path. Several: the folder, then each name, each
	// NUL-terminated, ending with an empty string.
	var parts []string
	for start, i := 0, 0; i < len(buf); i++ {
		if buf[i] == 0 {
			if i == start {
				break
			}
			parts = append(parts, windows.UTF16ToString(buf[start:i]))
			start = i + 1
		}
	}
	if len(parts) <= 1 {
		return parts, nil
	}
	dir := parts[0]
	paths := make([]string, 0, len(parts)-1)
	for _, n := range parts[1:] {
		paths = append(paths, dir+`\`+n)
	}
	return paths, nil
}

func (h *Host) openKeyFile(title, dir string) (string, error) {
	buf, err := h.runDialog(procGetOpenFileNameW, title, "", ofnFileMustExist|ofnPathMustExist, dialogOptions{
		filter: "Key files (*.ppk;*.pem;*.key;id_*)\x00*.ppk;*.pem;*.key;id_*\x00All files (*.*)\x00*.*\x00",
		dir:    dir,
	})
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

func (h *Host) saveFile(title, name string) (string, error) {
	buf, err := h.runDialog(procGetSaveFileNameW, title, name, ofnOverwritePrompt|ofnPathMustExist, dialogOptions{})
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}
