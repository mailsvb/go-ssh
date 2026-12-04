package native

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A COM IDropTarget written as a Go struct with a hand-made vtable. The
// object lives in a package variable, so the GC neither frees nor moves it.

const (
	sOK          = 0
	eNoInterface = 0x80004002
	eFail        = 0x80004005

	cfHDrop          = 15
	dvaspectContent  = 1
	tymedHGlobal     = 1
	dropEffectNone   = 0
	dropEffectCopy   = 1
	dragQueryFileAll = 0xFFFFFFFF
)

var (
	iidIUnknown    = windows.GUID{Data1: 0x00000000, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIDropTarget = windows.GUID{Data1: 0x00000122, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

type formatEtc struct {
	cfFormat uint16
	ptd      uintptr
	aspect   uint32
	lindex   int32
	tymed    uint32
}

type stgMedium struct {
	tymed         uint32
	data          uintptr // HGLOBAL / IStream* …
	unkForRelease uintptr
}

type dropTargetVtbl struct {
	QueryInterface, AddRef, Release      uintptr
	DragEnter, DragOver, DragLeave, Drop uintptr
}

type dropTarget struct {
	vtbl     *dropTargetVtbl
	host     *Host
	hwnd     uintptr
	hasFiles bool
}

var (
	theDropTarget dropTarget
	dropVtbl      = &dropTargetVtbl{
		QueryInterface: syscall.NewCallback(dtQueryInterface),
		AddRef:         syscall.NewCallback(func(this uintptr) uintptr { return 1 }),
		Release:        syscall.NewCallback(func(this uintptr) uintptr { return 1 }),
		DragEnter:      syscall.NewCallback(dtDragEnter),
		DragOver:       syscall.NewCallback(dtDragOver),
		DragLeave:      syscall.NewCallback(dtDragLeave),
		Drop:           syscall.NewCallback(dtDrop),
	}
)

func registerDropTarget(h *Host, hwnd uintptr) {
	theDropTarget = dropTarget{vtbl: dropVtbl, host: h, hwnd: hwnd}
	procRegisterDragDrop.Call(hwnd, uintptr(unsafe.Pointer(&theDropTarget)))
}

func dt(this uintptr) *dropTarget { return ptrAt[dropTarget](this) }

// ptrAt turns an address handed over by COM into a typed pointer.
func ptrAt[T any](p uintptr) *T { return *(**T)(unsafe.Pointer(&p)) }

func guidAt(p uintptr) windows.GUID { return *ptrAt[windows.GUID](p) }

func dtQueryInterface(this, riid, ppv uintptr) uintptr {
	if g := guidAt(riid); g == iidIUnknown || g == iidIDropTarget {
		*ptrAt[uintptr](ppv) = this
		return sOK
	}
	*ptrAt[uintptr](ppv) = 0
	return eNoInterface
}

func setEffect(p uintptr, e uint32) {
	if p != 0 {
		*ptrAt[uint32](p) = e
	}
}

func (t *dropTarget) over(pt, effect uintptr) uintptr {
	d := t.host.dropHandler()
	if !t.hasFiles || d == nil {
		setEffect(effect, dropEffectNone)
		return sOK
	}
	x, y := clientPoint(t.hwnd, pt)
	if d.DragOver(x, y) {
		setEffect(effect, dropEffectCopy)
	} else {
		setEffect(effect, dropEffectNone)
	}
	return sOK
}

func dtDragEnter(this, dataObj, keyState, pt, effect uintptr) uintptr {
	t := dt(this)
	t.hasFiles = comCall(dataObj, 5, uintptr(unsafe.Pointer(hdropFormat()))) == sOK // QueryGetData
	return t.over(pt, effect)
}

func dtDragOver(this, keyState, pt, effect uintptr) uintptr {
	return dt(this).over(pt, effect)
}

func dtDragLeave(this uintptr) uintptr {
	t := dt(this)
	t.hasFiles = false
	if d := t.host.dropHandler(); d != nil {
		d.DragExit()
	}
	return sOK
}

func dtDrop(this, dataObj, keyState, pt, effect uintptr) uintptr {
	t := dt(this)
	d := t.host.dropHandler()
	setEffect(effect, dropEffectNone)
	defer func() {
		t.hasFiles = false
		if d != nil {
			d.DragExit()
		}
	}()
	if d == nil || !t.hasFiles {
		return sOK
	}
	paths := hdropPaths(dataObj)
	x, y := clientPoint(t.hwnd, pt)
	if len(paths) > 0 && d.Drop(x, y, paths) {
		setEffect(effect, dropEffectCopy)
	}
	return sOK
}

func hdropFormat() *formatEtc {
	return &formatEtc{cfFormat: cfHDrop, aspect: dvaspectContent, lindex: -1, tymed: tymedHGlobal}
}

// hdropPaths reads the CF_HDROP file list of an IDataObject.
func hdropPaths(dataObj uintptr) []string {
	var stg stgMedium
	if comCall(dataObj, 3, uintptr(unsafe.Pointer(hdropFormat())), uintptr(unsafe.Pointer(&stg))) != sOK { // GetData
		return nil
	}
	defer procReleaseStgMedium.Call(uintptr(unsafe.Pointer(&stg)))
	n, _, _ := procDragQueryFileW.Call(stg.data, dragQueryFileAll, 0, 0)
	paths := make([]string, 0, n)
	for i := uintptr(0); i < n; i++ {
		l, _, _ := procDragQueryFileW.Call(stg.data, i, 0, 0)
		buf := make([]uint16, l+1)
		procDragQueryFileW.Call(stg.data, i, uintptr(unsafe.Pointer(&buf[0])), l+1)
		paths = append(paths, windows.UTF16ToString(buf))
	}
	return paths
}

// comCall calls method number idx of the COM object obj.
func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	vtbl := *ptrAt[uintptr](obj)
	fn := *ptrAt[uintptr](vtbl + uintptr(idx)*unsafe.Sizeof(uintptr(0)))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}
