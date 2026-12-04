package native

import (
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Dragging a remote file out of the window as a Windows "virtual file": the
// data object offers FileGroupDescriptorW (name and flags) and FileContents
// (an IStream). Explorer reads the stream itself and shows its own progress
// and replace dialogs. With IDataObjectAsyncCapability Explorer copies on
// its own thread, so DoDragDrop returns right after the drop.
//
// The COM objects are Go structs whose first field points at a vtable of
// syscall.NewCallback functions. They are kept in liveObjs until their
// reference count drops to zero, so the GC neither frees nor moves them
// while Windows holds pointers to them.

const (
	sFalse                = 1
	eNotImpl              = 0x80004001
	dvEFormatEtc          = 0x80040064
	oleEAdviseNotSupp     = 0x80040003
	stgEInvalidFunction   = 0x80030001
	stgEReadFault         = 0x8003001E
	dragDropSDrop         = 0x00040100
	dragDropSCancel       = 0x00040101
	dragDropSUseDefCursor = 0x00040102

	tymedIStream  = 4
	mkLButton     = 0x0001
	streamSeekSet = 0
	streamSeekCur = 1
	fdFileSize    = 0x00000040
	fdProgressUI  = 0x00004000
	fdUnicode     = 0x80000000
	gmemMoveable  = 0x0002
	gmemZeroInit  = 0x0040
	wmLButtonUp   = 0x0202
	fileDescSize  = 592 // FILEDESCRIPTORW
	fileNameMax   = 259
)

var (
	procRegisterClipboardFormat = user32.NewProc("RegisterClipboardFormatW")
	procGetCursorPos            = user32.NewProc("GetCursorPos")
	procSHCreateStdEnumFmtEtc   = shell32.NewProc("SHCreateStdEnumFmtEtc")

	iidIDataObject   = mustGUID("{0000010e-0000-0000-C000-000000000046}")
	iidIDropSource   = mustGUID("{00000121-0000-0000-C000-000000000046}")
	iidIStream       = mustGUID("{0000000c-0000-0000-C000-000000000046}")
	iidISeqStream    = mustGUID("{0c733a30-2a1c-11ce-ade5-00aa0044773d}")
	iidAsyncCapable  = mustGUID("{3D8B0590-F691-11d2-8EA9-006097DF5BD4}")
	cfFileDescriptor uint16
	cfFileContents   uint16
	cfOnce           sync.Once
)

func mustGUID(s string) windows.GUID {
	g, err := windows.GUIDFromString(s)
	if err != nil {
		panic(err)
	}
	return g
}

func registerFormats() {
	cfOnce.Do(func() {
		n, _ := windows.UTF16PtrFromString("FileGroupDescriptorW")
		r, _, _ := procRegisterClipboardFormat.Call(uintptr(unsafe.Pointer(n)))
		cfFileDescriptor = uint16(r)
		n, _ = windows.UTF16PtrFromString("FileContents")
		r, _, _ = procRegisterClipboardFormat.Call(uintptr(unsafe.Pointer(n)))
		cfFileContents = uint16(r)
	})
}

// liveObjs keeps COM objects reachable while Windows holds references.
var (
	liveMu   sync.Mutex
	liveObjs = map[uintptr]any{}
)

func keepAlive(p uintptr, o any) {
	liveMu.Lock()
	liveObjs[p] = o
	liveMu.Unlock()
}

func letGo(p uintptr) {
	liveMu.Lock()
	delete(liveObjs, p)
	liveMu.Unlock()
}

// ---- IDataObject (+ IDataObjectAsyncCapability) ----

type dataObjectVtbl struct {
	QueryInterface, AddRef, Release               uintptr
	GetData, GetDataHere, QueryGetData            uintptr
	GetCanonicalFormatEtc, SetData, EnumFormatEtc uintptr
	DAdvise, DUnadvise, EnumDAdvise               uintptr
}

type asyncVtbl struct {
	QueryInterface, AddRef, Release                         uintptr
	SetAsyncMode, GetAsyncMode, StartOperation, InOperation uintptr
	EndOperation                                            uintptr
}

type asyncIface struct {
	vtbl  *asyncVtbl
	owner *dataObject
}

type dataObject struct {
	vtbl  *dataObjectVtbl
	async asyncIface
	refs  atomic.Int32
	item  DragItem
	inOp  atomic.Bool
	ended atomic.Bool // Ended was reported
}

var dataObjVtbl = &dataObjectVtbl{
	QueryInterface:        syscall.NewCallback(doQueryInterface),
	AddRef:                syscall.NewCallback(doAddRef),
	Release:               syscall.NewCallback(doRelease),
	GetData:               syscall.NewCallback(doGetData),
	GetDataHere:           syscall.NewCallback(func(this, f, m uintptr) uintptr { return eNotImpl }),
	QueryGetData:          syscall.NewCallback(doQueryGetData),
	GetCanonicalFormatEtc: syscall.NewCallback(func(this, in, out uintptr) uintptr { return eNotImpl }),
	SetData:               syscall.NewCallback(doSetData),
	EnumFormatEtc:         syscall.NewCallback(doEnumFormatEtc),
	DAdvise:               syscall.NewCallback(func(this, f, a, s, c uintptr) uintptr { return oleEAdviseNotSupp }),
	DUnadvise:             syscall.NewCallback(func(this, c uintptr) uintptr { return oleEAdviseNotSupp }),
	EnumDAdvise:           syscall.NewCallback(func(this, e uintptr) uintptr { return oleEAdviseNotSupp }),
}

var asyncVtblInst = &asyncVtbl{
	QueryInterface: syscall.NewCallback(func(this, riid, ppv uintptr) uintptr {
		return doQueryInterface(uintptr(unsafe.Pointer(ptrAt[asyncIface](this).owner)), riid, ppv)
	}),
	AddRef: syscall.NewCallback(func(this uintptr) uintptr {
		return doAddRef(uintptr(unsafe.Pointer(ptrAt[asyncIface](this).owner)))
	}),
	Release: syscall.NewCallback(func(this uintptr) uintptr {
		return doRelease(uintptr(unsafe.Pointer(ptrAt[asyncIface](this).owner)))
	}),
	SetAsyncMode: syscall.NewCallback(func(this, on uintptr) uintptr { return sOK }),
	GetAsyncMode: syscall.NewCallback(func(this, p uintptr) uintptr {
		*ptrAt[int32](p) = 1
		return sOK
	}),
	StartOperation: syscall.NewCallback(func(this, bc uintptr) uintptr {
		ptrAt[asyncIface](this).owner.inOp.Store(true)
		return sOK
	}),
	InOperation: syscall.NewCallback(func(this, p uintptr) uintptr {
		v := int32(0)
		if ptrAt[asyncIface](this).owner.inOp.Load() {
			v = 1
		}
		*ptrAt[int32](p) = v
		return sOK
	}),
	EndOperation: syscall.NewCallback(func(this, hr, bc, effects uintptr) uintptr {
		o := ptrAt[asyncIface](this).owner
		o.inOp.Store(false)
		o.end(uint32(hr) == sOK)
		return sOK
	}),
}

func newDataObject(item DragItem) *dataObject {
	o := &dataObject{vtbl: dataObjVtbl, item: item}
	o.async = asyncIface{vtbl: asyncVtblInst, owner: o}
	o.refs.Store(1)
	keepAlive(uintptr(unsafe.Pointer(o)), o)
	return o
}

// end reports the outcome once.
func (o *dataObject) end(dropped bool) {
	if o.ended.CompareAndSwap(false, true) {
		o.item.Ended(dropped)
	}
}

func dobj(this uintptr) *dataObject { return ptrAt[dataObject](this) }

func doQueryInterface(this, riid, ppv uintptr) uintptr {
	o := dobj(this)
	switch guidAt(riid) {
	case iidIUnknown, iidIDataObject:
		*ptrAt[uintptr](ppv) = this
	case iidAsyncCapable:
		*ptrAt[uintptr](ppv) = uintptr(unsafe.Pointer(&o.async))
	default:
		*ptrAt[uintptr](ppv) = 0
		return eNoInterface
	}
	o.refs.Add(1)
	return sOK
}

func doAddRef(this uintptr) uintptr { return uintptr(dobj(this).refs.Add(1)) }

func doRelease(this uintptr) uintptr {
	n := dobj(this).refs.Add(-1)
	if n == 0 {
		letGo(this)
	}
	return uintptr(max(n, 0))
}

func (o *dataObject) wants(f *formatEtc) (descriptor, contents bool) {
	registerFormats()
	switch {
	case f.cfFormat == cfFileDescriptor && f.tymed&tymedHGlobal != 0:
		return true, false
	case f.cfFormat == cfFileContents && f.tymed&tymedIStream != 0 && (f.lindex == 0 || f.lindex == -1):
		return false, true
	}
	return false, false
}

func doQueryGetData(this, pf uintptr) uintptr {
	d, c := dobj(this).wants(ptrAt[formatEtc](pf))
	if d || c {
		return sOK
	}
	return dvEFormatEtc
}

func doGetData(this, pf, pm uintptr) uintptr {
	o := dobj(this)
	f := ptrAt[formatEtc](pf)
	m := ptrAt[stgMedium](pm)
	d, c := o.wants(f)
	switch {
	case d:
		h := o.descriptor()
		if h == 0 {
			return eFail
		}
		*m = stgMedium{tymed: tymedHGlobal, data: h}
		return sOK
	case c:
		if o.item.Open == nil {
			return eFail
		}
		r, err := o.item.Open()
		if err != nil {
			return eFail
		}
		s := newStream(r, o.item.Size)
		*m = stgMedium{tymed: tymedIStream, data: uintptr(unsafe.Pointer(s))}
		return sOK
	}
	return dvEFormatEtc
}

// descriptor builds a FILEGROUPDESCRIPTORW for the one file in an HGLOBAL.
func (o *dataObject) descriptor() uintptr {
	h, _, _ := procGlobalAlloc.Call(gmemMoveable|gmemZeroInit, 4+fileDescSize)
	if h == 0 {
		return 0
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return 0
	}
	buf := unsafe.Slice(ptrAt[byte](p), 4+fileDescSize)
	put32 := func(off int, v uint32) {
		buf[off], buf[off+1], buf[off+2], buf[off+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
	}
	put32(0, 1) // cItems
	fd := 4
	flags := uint32(fdProgressUI | fdUnicode)
	if o.item.Size >= 0 {
		flags |= fdFileSize
		put32(fd+64, uint32(uint64(o.item.Size)>>32)) // nFileSizeHigh
		put32(fd+68, uint32(o.item.Size))             // nFileSizeLow
	}
	put32(fd, flags)
	name := utf16.Encode([]rune(windowsName(o.item.Name)))
	if len(name) > fileNameMax {
		name = name[:fileNameMax]
	}
	for i, c := range name {
		buf[fd+72+2*i], buf[fd+72+2*i+1] = byte(c), byte(c>>8)
	}
	procGlobalUnlock.Call(h)
	return h
}

// windowsName replaces characters Windows does not allow in file names.
func windowsName(n string) string {
	n = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, n)
	n = strings.TrimRight(n, ". ")
	if n == "" {
		n = "download"
	}
	return n
}

func doSetData(this, pf, pm, release uintptr) uintptr {
	// Explorer reports things like "Performed DropEffect"; nothing to keep.
	if release != 0 && pm != 0 {
		procReleaseStgMedium.Call(pm)
	}
	return sOK
}

func doEnumFormatEtc(this, dir, ppenum uintptr) uintptr {
	if dir != 1 { // DATADIR_GET
		return eNotImpl
	}
	registerFormats()
	fmts := []formatEtc{
		{cfFormat: cfFileDescriptor, aspect: dvaspectContent, lindex: -1, tymed: tymedHGlobal},
		{cfFormat: cfFileContents, aspect: dvaspectContent, lindex: 0, tymed: tymedIStream},
	}
	r, _, _ := procSHCreateStdEnumFmtEtc.Call(uintptr(len(fmts)), uintptr(unsafe.Pointer(&fmts[0])), ppenum)
	return r
}

// ---- IStream over the download ----

type streamVtbl struct {
	QueryInterface, AddRef, Release       uintptr
	Read, Write                           uintptr
	Seek, SetSize, CopyTo, Commit, Revert uintptr
	LockRegion, UnlockRegion, Stat, Clone uintptr
}

type stream struct {
	vtbl *streamVtbl
	refs atomic.Int32
	r    io.ReadCloser
	size int64
	pos  atomic.Int64
	eof  atomic.Bool
}

var streamVtblInst = &streamVtbl{
	QueryInterface: syscall.NewCallback(stQueryInterface),
	AddRef:         syscall.NewCallback(func(this uintptr) uintptr { return uintptr(ptrAt[stream](this).refs.Add(1)) }),
	Release:        syscall.NewCallback(stRelease),
	Read:           syscall.NewCallback(stRead),
	Write:          syscall.NewCallback(func(this, pv, cb, pcb uintptr) uintptr { return stgEInvalidFunction }),
	Seek:           syscall.NewCallback(stSeek),
	SetSize:        syscall.NewCallback(func(this, n uintptr) uintptr { return stgEInvalidFunction }),
	CopyTo:         syscall.NewCallback(func(this, dst, cb, read, written uintptr) uintptr { return eNotImpl }),
	Commit:         syscall.NewCallback(func(this, flags uintptr) uintptr { return sOK }),
	Revert:         syscall.NewCallback(func(this uintptr) uintptr { return sOK }),
	LockRegion:     syscall.NewCallback(func(this, off, cb, t uintptr) uintptr { return stgEInvalidFunction }),
	UnlockRegion:   syscall.NewCallback(func(this, off, cb, t uintptr) uintptr { return stgEInvalidFunction }),
	Stat:           syscall.NewCallback(stStat),
	Clone:          syscall.NewCallback(func(this, pp uintptr) uintptr { return eNotImpl }),
}

func newStream(r io.ReadCloser, size int64) *stream {
	s := &stream{vtbl: streamVtblInst, r: r, size: size}
	s.refs.Store(1) // handed to the caller of GetData
	keepAlive(uintptr(unsafe.Pointer(s)), s)
	return s
}

func stQueryInterface(this, riid, ppv uintptr) uintptr {
	switch guidAt(riid) {
	case iidIUnknown, iidIStream, iidISeqStream:
		*ptrAt[uintptr](ppv) = this
		ptrAt[stream](this).refs.Add(1)
		return sOK
	}
	*ptrAt[uintptr](ppv) = 0
	return eNoInterface
}

func stRelease(this uintptr) uintptr {
	s := ptrAt[stream](this)
	n := s.refs.Add(-1)
	if n == 0 {
		s.r.Close() // cancels the download if it is not complete
		letGo(this)
	}
	return uintptr(max(n, 0))
}

// stRead fills the buffer with what the download has delivered so far,
// blocking only until the first bytes arrive.
func stRead(this, pv, cb, pcb uintptr) uintptr {
	s := ptrAt[stream](this)
	n := 0
	var err error
	if cb > 0 && !s.eof.Load() {
		buf := unsafe.Slice(ptrAt[byte](pv), int(cb))
		for n < len(buf) && err == nil {
			var k int
			k, err = s.r.Read(buf[n:])
			n += k
			if k > 0 && n >= 64<<10 {
				break // hand over what we have; Explorer asks again
			}
		}
	}
	s.pos.Add(int64(n))
	if pcb != 0 {
		*ptrAt[uint32](pcb) = uint32(n)
	}
	switch {
	case err == nil:
		return sOK
	case errors.Is(err, io.EOF):
		s.eof.Store(true)
		if n < int(cb) {
			return sFalse
		}
		return sOK
	}
	return stgEReadFault
}

func stSeek(this, move, origin, newPos uintptr) uintptr {
	s := ptrAt[stream](this)
	pos := s.pos.Load()
	switch {
	case origin == streamSeekCur && move == 0, origin == streamSeekSet && int64(move) == pos:
	default:
		return stgEInvalidFunction
	}
	if newPos != 0 {
		*ptrAt[uint64](newPos) = uint64(pos)
	}
	return sOK
}

// statStg is STATSTG.
type statStg struct {
	name           uintptr
	typ            uint32
	cbSize         uint64
	mtime          windows.Filetime
	ctime          windows.Filetime
	atime          windows.Filetime
	mode           uint32
	locksSupported uint32
	clsid          windows.GUID
	stateBits      uint32
	reserved       uint32
}

func stStat(this, p, flags uintptr) uintptr {
	s := ptrAt[stream](this)
	st := statStg{typ: 2} // STGTY_STREAM
	if s.size >= 0 {
		st.cbSize = uint64(s.size)
	}
	*ptrAt[statStg](p) = st
	return sOK
}

// ---- IDropSource ----

type dropSourceVtbl struct {
	QueryInterface, AddRef, Release uintptr
	QueryContinueDrag, GiveFeedback uintptr
}

type dropSource struct{ vtbl *dropSourceVtbl }

var theDropSource = dropSource{vtbl: &dropSourceVtbl{
	QueryInterface: syscall.NewCallback(func(this, riid, ppv uintptr) uintptr {
		if g := guidAt(riid); g == iidIUnknown || g == iidIDropSource {
			*ptrAt[uintptr](ppv) = this
			return sOK
		}
		*ptrAt[uintptr](ppv) = 0
		return eNoInterface
	}),
	AddRef:  syscall.NewCallback(func(this uintptr) uintptr { return 1 }),
	Release: syscall.NewCallback(func(this uintptr) uintptr { return 1 }),
	QueryContinueDrag: syscall.NewCallback(func(this, escape, keys uintptr) uintptr {
		switch {
		case escape != 0:
			return dragDropSCancel
		case keys&mkLButton == 0:
			return dragDropSDrop
		}
		return sOK
	}),
	GiveFeedback: syscall.NewCallback(func(this, effect uintptr) uintptr { return dragDropSUseDefCursor }),
}}

// beginDrag runs DoDragDrop on the window thread. It is modal there, but
// Gio's window keeps painting because DoDragDrop dispatches messages.
func (h *Host) beginDrag(item DragItem) bool {
	if item.Open == nil {
		return false
	}
	return onWindowThread(func() {
		registerFormats()
		o := newDataObject(item)
		var effect uint32
		r, _, _ := procDoDragDrop.Call(
			uintptr(unsafe.Pointer(o)),
			uintptr(unsafe.Pointer(&theDropSource)),
			dropEffectCopy,
			uintptr(unsafe.Pointer(&effect)),
		)
		// DoDragDrop captured the mouse, so Gio never saw the button go up.
		releaseMouse()
		if uint32(r) != dragDropSDrop {
			o.end(false)
		} else if !o.inOp.Load() {
			o.end(effect != dropEffectNone)
		}
		// Otherwise Explorer copies asynchronously and EndOperation ends it.
		doRelease(uintptr(unsafe.Pointer(o)))
	})
}

func releaseMouse() {
	winThread.Lock()
	hwnd := winThread.hwnd
	winThread.Unlock()
	var p struct{ X, Y int32 }
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	lp := uintptr(uint16(p.X)) | uintptr(uint16(p.Y))<<16
	procPostMessage.Call(hwnd, wmLButtonUp, 0, lp)
}
