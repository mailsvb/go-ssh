package ui

import (
	"bytes"
	"runtime"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

const (
	longPressTime = 450 * time.Millisecond
	touchSlop     = unit.Dp(8)
)

// termInputHint asks Android keyboards not to hold back typed letters as
// suggestions: with the password variant they send every key right away.
// iOS keyboards ignore hints.
var termInputHint = func() key.InputHint {
	if runtime.GOOS == "android" {
		return key.HintPassword
	}
	return key.HintAny
}()

// imeBytes turns text committed by the input method into bytes for the
// shell. On mobile a line break is Return: the iOS keyboard types it as
// text rather than as a key.
func imeBytes(txt string) []byte {
	if !mobile {
		return sanitizeText(txt)
	}
	parts := strings.Split(txt, "\n")
	out := make([]byte, 0, len(txt))
	for i, part := range parts {
		if i > 0 {
			out = append(out, '\r')
		}
		out = append(out, sanitizeText(part)...)
	}
	return out
}

// typeBytes sends typed input to the shell, following the live screen.
func (tv *terminalView) typeBytes(gtx layout.Context, b []byte) {
	if len(b) == 0 {
		return
	}
	if tv.link.state != linkUp {
		if bytes.IndexByte(b, '\r') >= 0 {
			tv.retryNow()
		}
		return
	}
	tv.clearSelection()
	tv.setScroll(0)
	tv.sendTyped(b)
	tv.lastActive = gtx.Now
	if bytes.IndexByte(b, '\r') >= 0 {
		tv.files.noteEnter(gtx.Now)
	}
}

// takeCtrl reports whether the key bar's Ctrl is latched, and releases it.
func (tv *terminalView) takeCtrl() bool {
	if tv.keys == nil || !tv.keys.ctrl {
		return false
	}
	tv.keys.ctrl = false
	return true
}

// pressBarKey acts on a key of the key bar.
func (tv *terminalView) pressBarKey(gtx layout.Context, k *barKey) {
	if tv.modal() {
		return
	}
	switch k.kind {
	case barKeyCtrl:
		tv.keys.ctrl = !tv.keys.ctrl
	case barKeyPaste:
		tv.keys.ctrl = false
		tv.clearSelection()
		gtx.Execute(clipboard.ReadCmd{Tag: tv})
	case barKeyText:
		b := []byte(k.text)
		if tv.takeCtrl() {
			b = ctrlBytes(k.text)
		}
		tv.typeBytes(gtx, b)
	case barKeyName:
		e := key.Event{Name: k.name, State: key.Press}
		if tv.takeCtrl() {
			e.Modifiers = key.ModCtrl
		}
		tv.typeBytes(gtx, translateKey(e, tv.snap.AppCursor, runtime.GOOS).Bytes)
	}
}

// handleTouch implements touch input on the terminal: a tap brings up the
// keyboard, a drag scrolls the history and a long press selects the row
// under the finger, which offers to copy it.
func (tv *terminalView) handleTouch(gtx layout.Context, e pointer.Event) {
	switch e.Kind {
	case pointer.Press:
		tv.requestFocus(gtx)
		tv.clearSelection()
		tv.touchDown, tv.touchMoved = true, false
		tv.touchAt, tv.touchStart, tv.touchLast = gtx.Now, e.Position, e.Position
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(longPressTime)})
	case pointer.Drag:
		if !tv.touchDown {
			return
		}
		if !tv.touchMoved {
			d := e.Position.Sub(tv.touchStart)
			slop := float32(gtx.Dp(touchSlop))
			if d.X*d.X+d.Y*d.Y < slop*slop {
				return
			}
			tv.touchMoved = true
		}
		tv.handleScroll(tv.touchLast.Y - e.Position.Y)
		tv.touchLast = e.Position
	case pointer.Release, pointer.Cancel:
		tv.touchDown = false
	}
}

// checkLongPress selects the row under a finger held still long enough.
func (tv *terminalView) checkLongPress(gtx layout.Context) {
	if !tv.touchDown || tv.touchMoved || gtx.Now.Sub(tv.touchAt) < longPressTime || tv.modal() {
		return
	}
	tv.touchDown = false
	tv.selectRowAt(gtx, tv.touchStart)
}

// selectRowAt selects the text of the row at p, without the blanks around it.
func (tv *terminalView) selectRowAt(gtx layout.Context, p f32.Point) {
	c := tv.cellAt(gtx, p)
	tv.clearSelection()
	if r, ok := rowTextRange(&tv.snap, c.Y); ok {
		tv.sel.add(r.shift(tv.snap.Top()), selectionText(&tv.snap, r))
		tv.menuAt = p
	}
}
