package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"io"
	"math"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/image/math/fixed"

	"go-ssh/internal/config"
	"go-ssh/internal/conn"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/term"
)

const (
	termFontSize  = unit.Sp(14)
	termPadding   = unit.Dp(8)
	cursorBlink   = 530 * time.Millisecond
	inputQueueCap = 1024

	doubleClickTime = 400 * time.Millisecond
)

// terminalView renders a remote shell and forwards keyboard input to it.
type terminalView struct {
	app   *App
	label string     // user@host:port, for messages and the window title
	cn    *conn.Conn // nil on a serial device
	// serial is the device and its settings; nil for an SSH session.
	serial *config.SerialConnection
	shell  shell
	term   *term.Terminal
	// input queues bytes for the shell; nil while there is none to take them.
	input atomic.Pointer[inputQueue]
	snap  term.Snapshot

	// Cell metrics in pixels, recomputed when the display scale changes.
	metricsScale float32
	adv          float32
	cellH        int
	cellAscent   int // top of the cell to the text baseline
	// Vertical nudge per non-ASCII cell text, see emojiShift.
	shifts map[string]int

	cols, rows        int
	started           bool
	startCols, startR int

	focused    bool
	focusTries int
	lastActive time.Time

	// IME state: uncommitted text and the composing range within it.
	doc       []rune
	compose   key.Range
	imeSynced string
	imeCaret  f32.Point
	imeInit   bool

	// Mouse selection and its "Copy selected" menu.
	sel           selection
	drag          selDrag
	selSpans      []colSpan // scratch for drawSelection
	selMask       []bool    // scratch for drawSelection
	menuAt        f32.Point // pointer position where the last piece ended
	copyBtn       widget.Clickable
	lastPress     time.Time // previous primary press, for double/triple-click
	lastPressCell cellPos
	clickCount    int  // 1, 2 or 3 for the press at lastPress
	rowAdded      bool // the last double-click added a range

	// Scrollback: how many history lines the view is moved up (0 follows
	// the live screen), the unused part of wheel scrolling in lines, and the
	// history length at the last frame.
	scroll    int
	scrollRem float32
	lastHist  int
	bar       scrollbar

	// Touch input: a finger drag scrolls the history, a long press selects
	// the row under the finger.
	touchDown  bool
	touchMoved bool
	touchAt    time.Time
	touchStart f32.Point
	touchLast  f32.Point

	// Keys the on-screen keyboard lacks; nil on desktops.
	keys *keyBar
	// panelFull is the file panel's full state as last seen.
	panelFull bool

	// Review window for multi-line pastes; nil when closed.
	review *pasteOverlay
	// Editor for a remote text file; nil when closed.
	editor *fileEditor

	// Side panel listing the shell's working directory.
	files *filePanel
	// Where the panel (or its rail) was drawn, in session pixels.
	panelRect image.Rectangle

	// Tab in the window's tab bar; tabMenuTag receives right-clicks on it.
	tabText    string
	os         string // vendor of the server's OS, for the icon; "" if unknown
	tabBtn     widget.Clickable
	tabClose   widget.Clickable
	tabMenuTag byte
	// A finger held on the tab since tabTouchAt opens its menu.
	tabTouchAt  time.Time
	tabTouchPos f32.Point

	// link is the state of the connection; typed remembers whether the user
	// ended the shell.
	link  link
	typed exitTracker

	// ctx is cancelled when the session is closed, not when its connection is
	// lost; it bounds background work such as the key login check.
	ctx    context.Context
	cancel context.CancelFunc
	// login is how the session logged in, for setting up key login.
	login loginInfo
	// keyLogin tracks whether key login could be set up for this session.
	keyLogin keyState
}

// shell is what the terminal talks to: an *sshclient.Shell or a
// *serial.Session.
type shell interface {
	io.Writer
	Resize(cols, rows int) error
	Done() <-chan struct{}
	Err() error
	Close() error
}

func newTerminalView(a *App, cn *conn.Conn, label string, login loginInfo) *terminalView {
	ctx, cancel := context.WithCancel(context.Background())
	tv := &terminalView{
		ctx:     ctx,
		cancel:  cancel,
		app:     a,
		label:   label,
		cn:      cn,
		login:   login,
		compose: key.Range{Start: -1, End: -1},
	}
	tv.openInput()
	tv.files = newFilePanel(a, cn)
	if mobile {
		tv.keys = newKeyBar()
	}
	tv.files.onEdit = tv.openEditor
	// Emulator replies (e.g. cursor position reports) go back to the host.
	tv.term = term.New(writerFunc(func(p []byte) (int, error) {
		tv.send(bytes.Clone(p))
		return len(p), nil
	}), 80, 24)
	tv.term.OnCWD = func(dir string) { a.post(func() { tv.files.noteOSC7(dir) }) }
	return tv
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// inputQueue holds input for one shell.
type inputQueue chan []byte

// openInput starts a new queue, so that nothing meant for the last shell
// reaches the next one.
func (tv *terminalView) openInput() inputQueue {
	q := make(inputQueue, inputQueueCap)
	tv.input.Store(&q)
	return q
}

// send queues bytes for the remote shell without blocking the UI. Without a
// shell they are dropped.
func (tv *terminalView) send(p []byte) {
	q := tv.input.Load()
	if len(p) == 0 || q == nil {
		return
	}
	select {
	case *q <- p:
	default: // remote is not reading; drop rather than freeze the UI
	}
}

// start opens the shell in the background.
func (tv *terminalView) start(cols, rows int) {
	tv.started = true
	tv.startCols, tv.startR = cols, rows
	cn, q := tv.cn, *tv.input.Load()
	go func() {
		out := writerFunc(func(p []byte) (int, error) {
			tv.term.Write(p)
			tv.app.w.Invalidate()
			return len(p), nil
		})
		sh, err := cn.Shell(cols, rows, out)
		if err != nil {
			cn.Close()
			tv.app.post(func() { tv.app.endSession(tv, "Could not start shell: "+err.Error(), true) })
			return
		}
		tv.runShell(cn, sh, q, cols, rows, func() {})
	}()
}

// feedShell passes the input in q on to sh until sh ends.
func feedShell(sh shell, q inputQueue) {
	for {
		select {
		case p := <-q:
			if _, err := sh.Write(p); err != nil {
				return
			}
		case <-sh.Done():
			return
		}
	}
}

// runShell feeds sh, which was opened on cn with the given size, from q until
// it ends, and then closes cn. up runs on the UI goroutine first.
func (tv *terminalView) runShell(cn *conn.Conn, sh *sshclient.Shell, q inputQueue, cols, rows int, up func()) {
	go feedShell(sh, q)
	tv.app.post(func() {
		if tv.ctx.Err() != nil {
			cn.Close() // the tab was closed meanwhile
			return
		}
		up()
		tv.shell = sh
		tv.link.upSince = time.Now()
		if tv.cols != cols || tv.rows != rows {
			sh.Resize(tv.cols, tv.rows)
		}
		// Not earlier: a server may allow a single session only, and
		// that one is for the shell.
		tv.startOSCheck()
	})
	<-sh.Done()
	e := waitEnd(cn, sh.Err())
	cn.Close()
	tv.app.post(func() { tv.shellEnded(e) })
}

// close tears the session down.
func (tv *terminalView) close() {
	tv.cancel()
	tv.files.stop()
	tv.term.Close()
	if tv.shell != nil {
		tv.shell.Close()
	}
	if tv.cn != nil {
		tv.cn.Close()
	}
}

func (tv *terminalView) measure(gtx layout.Context, th *material.Theme) {
	if tv.metricsScale == gtx.Metric.PxPerSp && tv.adv > 0 {
		return
	}
	tv.metricsScale = gtx.Metric.PxPerSp
	clear(tv.shifts)
	m := op.Record(gtx.Ops)
	mgtx := gtx
	mgtx.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
	const n = 100
	dims := widget.Label{MaxLines: 1}.Layout(mgtx, th.Shaper, monoFont, termFontSize, strings.Repeat("M", n), op.CallOp{})
	m.Stop()
	tv.adv = float32(dims.Size.X) / n
	tv.cellH = dims.Size.Y
	tv.cellAscent = dims.Size.Y - dims.Baseline // Baseline counts from the bottom
	if tv.adv < 1 {
		tv.adv = 1
	}
	if tv.cellH < 1 {
		tv.cellH = 1
	}
}

func (tv *terminalView) colX(col int) int { return int(math.Round(float64(float32(col) * tv.adv))) }

func (tv *terminalView) layout(gtx layout.Context, th *material.Theme) layout.Dimensions {
	tv.measure(gtx, th)
	tv.handleEvents(gtx)

	size := gtx.Constraints.Max
	// Without a connection the files panel only shows what it had.
	fgtx := gtx
	if tv.link.state != linkUp {
		fgtx = gtx.Disabled()
	}
	if tv.files.update(fgtx) && !tv.files.full {
		tv.requestFocus(gtx)
	}
	// The side panel (or its rail) takes the right edge; the terminal gets
	// the rest and wraps its text anew, like on a window resize.
	sideW := tv.files.width(gtx, size.X)
	termSize := image.Pt(size.X-sideW, size.Y)
	if tv.files.full != tv.panelFull {
		// The keyboard would cover the file list; it comes back with the
		// terminal.
		tv.panelFull = tv.files.full
		if tv.panelFull {
			gtx.Execute(key.FocusCmd{})
			gtx.Execute(key.SoftKeyboardCmd{Show: false})
		} else {
			tv.focusTries = 0
		}
	}
	barH := 0
	if tv.keys != nil {
		for _, k := range tv.keys.update(gtx) {
			tv.pressBarKey(gtx, k)
		}
		barH = gtx.Dp(keyBarH)
		termSize.Y = max(termSize.Y-barH, 0)
	}
	pal := tv.term.Palette
	paint.FillShape(gtx.Ops, pal.BG, clip.Rect{Max: termSize}.Op())

	// Input area covering the terminal.
	area := clip.Rect{Max: termSize}.Push(gtx.Ops)
	event.Op(gtx.Ops, tv)
	pointer.CursorText.Add(gtx.Ops)
	key.InputHintOp{Tag: tv, Hint: termInputHint}.Add(gtx.Ops)
	area.Pop()
	// The history scrollbar takes the right edge of the terminal area.
	barW := gtx.Dp(scrollbarWidth)
	barRect := image.Rect(termSize.X-barW, 0, termSize.X, termSize.Y)
	tv.updateScrollbar(gtx, barRect.Dy())
	// The terminal is the only input target on this screen: take focus as
	// soon as the handler exists, retrying for a few frames if needed.
	tv.focused = gtx.Focused(tv)
	if !tv.focused && tv.focusTries < 10 && !tv.modal() && !tv.app.tabMenu.open && !tv.files.full {
		tv.focusTries++
		tv.requestFocus(gtx)
		gtx.Execute(op.InvalidateCmd{})
	}

	pad := gtx.Dp(termPadding)
	cols := max(int(float32(termSize.X-2*pad-barW)/tv.adv), 10)
	rows := max((termSize.Y-2*pad)/tv.cellH, 4)
	// A panel covering the session leaves no room: keep the last size
	// rather than reflow the shell to a sliver.
	covered := termSize.X <= 2*pad+barW || termSize.Y <= 2*pad
	if !covered && (cols != tv.cols || rows != tv.rows) {
		tv.cols, tv.rows = cols, rows
		tv.clearSelection()
		// The text wraps anew; a view into the history stays at its text.
		tv.scroll, tv.lastHist = tv.term.Resize(cols, rows, tv.scroll)
		if tv.shell != nil {
			tv.shell.Resize(cols, rows)
		}
	}
	if !tv.started {
		tv.start(cols, rows)
	}

	tv.updateView(gtx)
	tv.checkLongPress(gtx)
	off := op.Offset(image.Pt(pad, pad)).Push(gtx.Ops)
	tv.drawCells(gtx, th)
	tv.drawCursor(gtx, th)
	tv.drawSelection(gtx)
	off.Pop()
	tv.layoutScrollbar(gtx, barRect)
	if tv.keys != nil && termSize.X > 0 {
		koff := op.Offset(image.Pt(0, termSize.Y)).Push(gtx.Ops)
		kgtx := gtx
		kgtx.Constraints = layout.Exact(image.Pt(termSize.X, barH))
		tv.keys.layout(kgtx, th)
		koff.Pop()
	}

	poff := op.Offset(image.Pt(termSize.X, 0)).Push(gtx.Ops)
	pgtx := fgtx
	pgtx.Constraints = layout.Exact(image.Pt(sideW, size.Y))
	tv.files.layout(pgtx, th)
	poff.Pop()
	tv.panelRect = image.Rect(termSize.X, 0, size.X, size.Y)

	// Laid out after the input area, so the menu sits on top and gets its
	// clicks instead of the terminal.
	tv.layoutCopyMenu(gtx, th, termSize)
	tv.layoutLink(gtx, th, size)
	if tv.review != nil {
		rgtx := gtx
		rgtx.Constraints = layout.Exact(size)
		if txt, send, done := tv.review.layout(rgtx, th, tv.label); done {
			tv.review = nil
			if send && strings.TrimSpace(txt) != "" && tv.link.state != linkUp {
				tv.app.tabs.notify("Not sent: "+tv.label+" is not connected.", true)
				tv.review = newPasteOverlay(txt)
			} else if send && strings.TrimSpace(txt) != "" {
				tv.setScroll(0)
				tv.sendTyped(sendAllBytes(txt))
				tv.files.noteEnter(gtx.Now)
			}
			tv.lastActive = gtx.Now
			tv.requestFocus(gtx)
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	if tv.editor != nil {
		egtx := gtx
		egtx.Constraints = layout.Exact(size)
		if tv.editor.layout(egtx, th) {
			tv.editor.close()
			tv.editor = nil
			tv.lastActive = gtx.Now
			tv.requestFocus(gtx)
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	return layout.Dimensions{Size: size}
}

// updateView takes the snapshot to draw. While a selection is dragged it
// scrolls at the edges and keeps the selection's end under the pointer.
func (tv *terminalView) updateView(gtx layout.Context) {
	tv.term.Snapshot(&tv.snap, tv.scroll)
	if d := tv.snap.HistoryLines - tv.lastHist; d > 0 && tv.scroll > 0 {
		// Keep the lines being read in place while output arrives.
		tv.scroll += d
		tv.term.Snapshot(&tv.snap, tv.scroll)
	}
	tv.lastHist, tv.scroll = tv.snap.HistoryLines, tv.snap.Scroll
	if tv.autoScroll(gtx) {
		tv.term.Snapshot(&tv.snap, tv.scroll)
		tv.lastHist, tv.scroll = tv.snap.HistoryLines, tv.snap.Scroll
	}
	if tv.sel.dragging && tv.sel.moved {
		tv.sel.head = tv.lineCellAt(gtx, tv.drag.pos)
	}
}

// modal reports whether an overlay covers the terminal.
func (tv *terminalView) modal() bool { return tv.review != nil || tv.editor != nil }

// openEditor shows the editor for the remote file p.
func (tv *terminalView) openEditor(p string) {
	if tv.modal() {
		return
	}
	tv.clearSelection()
	open, asRoot := tv.files.editorFS()
	tv.editor = newFileEditor(tv.app, open, asRoot, tv.ctx, p)
	tv.app.w.Invalidate()
}

// setScroll moves the view to n lines above the live screen.
func (tv *terminalView) setScroll(n int) {
	n = min(max(n, 0), tv.snap.HistoryLines)
	if tv.snap.AltScreen {
		n = 0
	}
	if n != tv.scroll {
		tv.scroll = n
		tv.sel.moved = true // the text moves under a held pointer
	}
	if n == 0 {
		tv.scrollRem = 0
	}
}

// scrollKey handles Shift+PageUp/PageDown/Home/End, which move through the
// history instead of going to the host. It reports whether e was used.
func (tv *terminalView) scrollKey(e key.Event) bool {
	if tv.snap.AltScreen || e.Modifiers != key.ModShift {
		return false
	}
	page := max(tv.rows-1, 1)
	switch e.Name {
	case key.NamePageUp:
		tv.setScroll(tv.scroll + page)
	case key.NamePageDown:
		tv.setScroll(tv.scroll - page)
	case key.NameHome:
		tv.setScroll(tv.snap.HistoryLines)
	case key.NameEnd:
		tv.setScroll(0)
	default:
		return false
	}
	return true
}

// handleScroll moves the view by a wheel or trackpad scroll of dy pixels;
// positive dy scrolls towards the newest output.
func (tv *terminalView) handleScroll(dy float32) {
	if tv.snap.AltScreen || tv.cellH <= 0 {
		return
	}
	tv.scrollRem += dy / float32(tv.cellH)
	lines := int(tv.scrollRem)
	if lines == 0 {
		// Less than a row so far: keep it for the next step. setScroll
		// would drop it at the bottom of the history, so a finger moving
		// a few pixels per event would never scroll.
		return
	}
	tv.scrollRem -= float32(lines)
	tv.setScroll(tv.scroll - lines)
}

// drawSelection tints the selected cells.
func (tv *terminalView) drawSelection(gtx layout.Context) {
	if !tv.sel.visible() {
		return
	}
	c := withAlpha(colAccent, 0x55)
	cols := tv.snap.Cols
	if cap(tv.selMask) < cols {
		tv.selMask = make([]bool, cols)
	}
	mask := tv.selMask[:cols]
	for y := 0; y < tv.snap.Rows; y++ {
		tv.selSpans = tv.sel.rowSpans(tv.snap.Top()+y, cols, tv.selSpans)
		if len(tv.selSpans) == 0 {
			continue
		}
		// Merge overlapping ranges so they are not tinted twice.
		clear(mask)
		for _, sp := range tv.selSpans {
			for x := max(sp.x0, 0); x <= min(sp.x1, cols-1); x++ {
				mask[x] = true
			}
		}
		top := y * tv.cellH
		for x := 0; x < cols; {
			if !mask[x] {
				x++
				continue
			}
			end := x
			for end < cols && mask[end] {
				end++
			}
			paint.FillShape(gtx.Ops, c, clip.Rect{
				Min: image.Pt(tv.colX(x), top),
				Max: image.Pt(tv.colX(end), top+tv.cellH),
			}.Op())
			x = end
		}
	}
}

// layoutCopyMenu shows the floating "Copy selected" button next to the point
// where the selection ended, and copies the text when it is clicked.
func (tv *terminalView) layoutCopyMenu(gtx layout.Context, th *material.Theme, size image.Point) {
	if tv.copyBtn.Clicked(gtx) && tv.sel.active() {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(tv.sel.text()))})
		tv.clearSelection()
		tv.requestFocus(gtx)
	}
	if !tv.sel.active() || tv.sel.dragging {
		return
	}
	m := op.Record(gtx.Ops)
	mgtx := gtx
	mgtx.Constraints = layout.Constraints{Max: size}
	dims := tv.copyBtn.Layout(mgtx, func(gtx layout.Context) layout.Dimensions {
		bg := colSurface2
		if tv.copyBtn.Hovered() {
			bg = colSurface3
		}
		return surface(gtx, bg, colBorder, 8, layout.Inset{Top: 7, Bottom: 7, Left: 12, Right: 12},
			func(gtx layout.Context) layout.Dimensions {
				l := label(th, 13, colText, "Copy selected")
				l.MaxLines = 1
				return l.Layout(gtx)
			})
	})
	call := m.Stop()

	// Below-right of the release point; flip when it would leave the view.
	gap := gtx.Dp(8)
	px, py := int(tv.menuAt.X), int(tv.menuAt.Y)
	x, y := px+gap, py+gap
	if x+dims.Size.X > size.X {
		x = px - gap - dims.Size.X
	}
	if y+dims.Size.Y > size.Y {
		y = py - gap - dims.Size.Y
	}
	x = max(0, min(x, size.X-dims.Size.X))
	y = max(0, min(y, size.Y-dims.Size.Y))
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	shadow(gtx, dims.Size, 8)
	call.Add(gtx.Ops)
	off.Pop()
}

// cellAt maps a position in view pixels to the screen cell under it.
func (tv *terminalView) cellAt(gtx layout.Context, p f32.Point) cellPos {
	pad := float32(gtx.Dp(termPadding))
	x := int(math.Floor(float64((p.X - pad) / tv.adv)))
	y := int(math.Floor(float64((p.Y - pad) / float32(tv.cellH))))
	return cellPos{
		X: min(max(x, 0), max(tv.cols-1, 0)),
		Y: min(max(y, 0), max(tv.rows-1, 0)),
	}
}

// lineCellAt is cellAt with the row as an absolute line.
func (tv *terminalView) lineCellAt(gtx layout.Context, p f32.Point) cellPos {
	c := tv.cellAt(gtx, p)
	c.Y += tv.snap.Top()
	return c
}

func (tv *terminalView) clearSelection() {
	tv.sel = selection{}
}

// addsToSelection reports whether the modifiers ask to extend the current
// selection: Ctrl everywhere, Cmd on macOS as well.
func addsToSelection(m key.Modifiers, goos string) bool {
	return m.Contain(key.ModCtrl) || (goos == "darwin" && m.Contain(key.ModCommand))
}

// handlePointer implements selection with the primary button (drag for a
// range, double-click for a word, triple-click for the line after the
// prompt, Ctrl/Cmd to add) and paste with the secondary button.
func (tv *terminalView) handlePointer(gtx layout.Context, e pointer.Event) {
	if e.Source == pointer.Touch {
		tv.handleTouch(gtx, e)
		return
	}
	switch e.Kind {
	case pointer.Press:
		tv.requestFocus(gtx)
		switch {
		case e.Buttons.Contain(pointer.ButtonSecondary):
			if tv.modal() {
				return
			}
			tv.clearSelection()
			gtx.Execute(clipboard.ReadCmd{Tag: tv})
		case e.Buttons.Contain(pointer.ButtonPrimary):
			p := tv.cellAt(gtx, e.Position)
			add := addsToSelection(e.Modifiers, runtime.GOOS)
			n := 1
			if !tv.lastPress.IsZero() && gtx.Now.Sub(tv.lastPress) < doubleClickTime && p == tv.lastPressCell {
				n = tv.clickCount%3 + 1 // a fourth click starts over
			}
			tv.lastPress, tv.lastPressCell, tv.clickCount = gtx.Now, p, n
			if !add {
				tv.clearSelection()
			}
			if n > 1 {
				// Double-click: the word up to the whitespace around it.
				// Triple-click: the whole line after the prompt; it
				// replaces the double-click's range.
				if n == 3 && add && tv.rowAdded {
					tv.sel.dropLast()
				}
				tv.sel.dragging = false
				tv.rowAdded = false
				r, ok := wordRange(&tv.snap, p)
				if n == 3 {
					r, ok = lineRange(&tv.snap, p.Y)
				}
				if ok {
					tv.rowAdded = tv.sel.add(r.shift(tv.snap.Top()), selectionText(&tv.snap, r))
					tv.menuAt = e.Position
				}
				return
			}
			p.Y += tv.snap.Top()
			tv.sel.dragging, tv.sel.moved = true, false
			tv.sel.anchor, tv.sel.head = p, p
			tv.drag = selDrag{press: e.Position, pos: e.Position}
		}
	case pointer.Drag:
		if tv.sel.dragging {
			tv.dragTo(gtx, e.Position)
		}
	case pointer.Release:
		if !tv.sel.dragging {
			return
		}
		tv.dragTo(gtx, e.Position)
		tv.sel.dragging = false
		tv.sel.head = tv.lineCellAt(gtx, e.Position)
		if !tv.sel.moved || tv.sel.anchor == tv.sel.head {
			// Plain click: keeps an existing selection only with Ctrl/Cmd,
			// since the press without it already cleared everything.
			return
		}
		r := newRange(tv.sel.anchor, tv.sel.head)
		tv.sel.add(r, tv.textOf(r))
		tv.menuAt = e.Position
	case pointer.Cancel:
		tv.sel.dragging = false
	}
}

// textOf returns the text of r, in absolute lines: as drawn when all of it
// is in view, otherwise from the history and the current screen.
func (tv *terminalView) textOf(r selRange) string {
	if top := tv.snap.Top(); r.start.Y >= top && r.end.Y < top+tv.snap.Rows {
		return selectionText(&tv.snap, r.shift(-top))
	}
	return linesText(tv.term, r)
}

type runStyle struct {
	fg, bg                  color.NRGBA
	bold, italic, underline bool
}

func (tv *terminalView) drawCells(gtx layout.Context, th *material.Theme) {
	s := &tv.snap
	pal := tv.term.Palette
	var sb strings.Builder
	for y := 0; y < s.Rows; y++ {
		top := y * tv.cellH
		for x := 0; x < s.Cols; {
			c := s.At(x, y)
			if c.Cont {
				// Second column of a wide character: its lead cell
				// paints it.
				x++
				continue
			}
			st := runStyle{c.FG, c.BG, c.Bold, c.Italic, c.Underline}
			end := x + 1
			if c.Wide {
				end = min(x+2, s.Cols)
			}
			// Plain ASCII cells with the same style are drawn as one run;
			// anything else gets its own label so it stays on its cells.
			single := c.Char >= 0x80 || c.Comb != "" || c.Wide
			if !single {
				for end < s.Cols {
					n := s.At(end, y)
					if n.Char >= 0x80 || n.Comb != "" || n.Wide || n.Cont || (runStyle{n.FG, n.BG, n.Bold, n.Italic, n.Underline}) != st {
						break
					}
					end++
				}
			}
			x0, x1 := tv.colX(x), tv.colX(end)
			if st.bg != pal.BG {
				paint.FillShape(gtx.Ops, st.bg, clip.Rect{Min: image.Pt(x0, top), Max: image.Pt(x1, top+tv.cellH)}.Op())
			}
			var txt string
			if single {
				txt = c.Text()
			} else {
				sb.Reset()
				for i := x; i < end; i++ {
					sb.WriteRune(s.At(i, y).Char)
				}
				txt = sb.String()
			}
			if strings.TrimLeft(txt, " ") != "" {
				tv.drawText(gtx, th, image.Pt(x0, top), txt, st, single)
			}
			if st.underline {
				h := max(1, gtx.Dp(1))
				ul := top + tv.cellAscent + gtx.Dp(2)
				paint.FillShape(gtx.Ops, st.fg, clip.Rect{Min: image.Pt(x0, ul), Max: image.Pt(x1, ul+h)}.Op())
			}
			x = end
		}
	}
}

// drawText draws txt with its baseline on the cell baseline. Glyphs from
// fallback fonts (emoji, CJK) can have taller line metrics than Go Mono, so
// the label is aligned by baseline, and with clipRow it is clipped to the
// row so it cannot paint over the rows above and below.
func (tv *terminalView) drawText(gtx layout.Context, th *material.Theme, at image.Point, txt string, st runStyle, clipRow bool) {
	f := monoFont
	if st.bold {
		f.Weight = font.Bold
	}
	if st.italic {
		f.Style = font.Italic
	}
	cm := op.Record(gtx.Ops)
	paint.ColorOp{Color: st.fg}.Add(gtx.Ops)
	material := cm.Stop()
	lgtx := gtx
	lgtx.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
	m := op.Record(gtx.Ops)
	dims := widget.Label{MaxLines: 1}.Layout(lgtx, th.Shaper, f, termFontSize, txt, material)
	call := m.Stop()
	if clipRow {
		defer clip.Rect{Min: image.Pt(at.X-tv.cellH, at.Y), Max: image.Pt(at.X+1<<20, at.Y+tv.cellH)}.Push(gtx.Ops).Pop()
	}
	dy := tv.cellAscent - (dims.Size.Y - dims.Baseline)
	if clipRow {
		dy += tv.emojiShift(gtx, th, f, txt)
	}
	off := op.Offset(image.Pt(at.X, at.Y+dy)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	off.Pop()
}

// emojiShift returns how far to move txt down so that a color emoji sits
// in the middle of the row. Gio places bitmap glyphs (Apple Color Emoji) as
// a full em box resting on the baseline, ignoring the font's own offset, so
// they look raised next to text. Outline glyphs keep the baseline (0).
func (tv *terminalView) emojiShift(gtx layout.Context, th *material.Theme, f font.Font, txt string) int {
	if dy, ok := tv.shifts[txt]; ok {
		return dy
	}
	em := fixed.I(gtx.Sp(termFontSize))
	th.Shaper.LayoutString(text.Parameters{Font: f, PxPerEm: em, MaxWidth: 1 << 20, MaxLines: 1}, txt)
	dy := 0
	for {
		g, ok := th.Shaper.NextGlyph()
		if !ok {
			break
		}
		h := g.Bounds.Max.Y - g.Bounds.Min.Y
		if dy == 0 && g.Bounds.Max.Y <= 0 && h >= em*9/10 {
			top := tv.cellAscent + g.Bounds.Min.Y.Round()
			dy = (tv.cellH-h.Round())/2 - top
		}
	}
	if tv.shifts == nil {
		tv.shifts = make(map[string]int)
	}
	tv.shifts[txt] = dy
	return dy
}

func (tv *terminalView) drawCursor(gtx layout.Context, th *material.Theme) {
	s := &tv.snap
	if !s.CursorVisible || s.Cols == 0 {
		return
	}
	pal := tv.term.Palette
	c := s.At(s.CursorX, s.CursorY)
	w := 1
	if c.Wide {
		w = min(2, s.Cols-s.CursorX)
	}
	x0, x1 := tv.colX(s.CursorX), tv.colX(s.CursorX+w)
	top := s.CursorY * tv.cellH
	rect := image.Rect(x0, top, x1, top+tv.cellH)
	if !tv.focused {
		paint.FillShape(gtx.Ops, pal.Cursor, clip.Stroke{
			Path:  clip.Rect(rect).Path(),
			Width: float32(max(1, gtx.Dp(1))),
		}.Op())
		return
	}
	// Blink, but stay solid right after activity.
	since := gtx.Now.Sub(tv.lastActive)
	phase := int(since / cursorBlink)
	gtx.Execute(op.InvalidateCmd{At: tv.lastActive.Add(time.Duration(phase+1) * cursorBlink)})
	if phase%2 == 1 {
		return
	}
	paint.FillShape(gtx.Ops, pal.Cursor, clip.Rect(rect).Op())
	if c.Char != ' ' || c.Comb != "" {
		tv.drawText(gtx, th, rect.Min, c.Text(), runStyle{fg: pal.BG, bold: c.Bold, italic: c.Italic}, true)
	}
}

func (tv *terminalView) handleEvents(gtx layout.Context) {
	allMods := key.ModCtrl | key.ModShift | key.ModAlt | key.ModCommand | key.ModSuper
	for {
		ev, ok := gtx.Event(
			key.FocusFilter{Target: tv},
			transfer.TargetFilter{Target: tv, Type: "application/text"},
			key.Filter{Focus: tv, Name: key.NameTab, Optional: key.ModShift},
			key.Filter{Focus: tv, Name: "", Optional: allMods},
			pointer.Filter{
				Target:  tv,
				Kinds:   pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Scroll,
				ScrollY: pointer.ScrollRange{Min: -1 << 30, Max: 1 << 30},
			},
		)
		if !ok {
			break
		}
		switch e := ev.(type) {
		case key.FocusEvent:
			tv.focused = e.Focus
			tv.lastActive = gtx.Now
		case pointer.Event:
			if e.Kind == pointer.Scroll {
				tv.handleScroll(e.Scroll.Y)
				continue
			}
			tv.handlePointer(gtx, e)
		case key.Event:
			if e.State == key.Press && tv.scrollKey(e) {
				continue
			}
			if e.State == key.Press && tv.takeCtrl() {
				e.Modifiers |= key.ModCtrl
			}
			act := translateKey(e, tv.snap.AppCursor, runtime.GOOS)
			if act.Paste && !tv.modal() {
				tv.clearSelection()
				gtx.Execute(clipboard.ReadCmd{Tag: tv})
			}
			tv.typeBytes(gtx, act.Bytes)
		case key.EditEvent:
			tv.applyEdit(e)
		case key.CompositionEvent:
			tv.compose = key.Range(e)
		case key.SnippetEvent, key.SelectionEvent:
			// Our snippet is always the whole uncommitted buffer.
		case transfer.DataEvent:
			r := e.Open()
			data, _ := io.ReadAll(io.LimitReader(r, 1<<20))
			r.Close()
			switch txt := string(data); {
			case tv.modal():
				// Requested before an overlay opened: the overlay wins.
			case pasteNeedsReview(txt):
				tv.clearSelection()
				tv.review = newPasteOverlay(txt)
			default:
				tv.setScroll(0)
				tv.sendTyped(pasteBytes(txt)) // never ends with Return
			}
			tv.lastActive = gtx.Now
		}
	}
	tv.flushIME(gtx)
}

func (tv *terminalView) requestFocus(gtx layout.Context) {
	gtx.Execute(key.FocusCmd{Tag: tv})
	gtx.Execute(key.SoftKeyboardCmd{Show: true})
}

// applyEdit applies an IME edit to the uncommitted buffer.
func (tv *terminalView) applyEdit(e key.EditEvent) {
	start := min(max(e.Range.Start, 0), len(tv.doc))
	end := min(max(e.Range.End, start), len(tv.doc))
	if e.Range.Start > e.Range.End {
		start, end = min(max(e.Range.End, 0), len(tv.doc)), min(max(e.Range.Start, 0), len(tv.doc))
	}
	repl := []rune(e.Text)
	doc := make([]rune, 0, len(tv.doc)-(end-start)+len(repl))
	doc = append(doc, tv.doc[:start]...)
	doc = append(doc, repl...)
	doc = append(doc, tv.doc[end:]...)
	tv.doc = doc
}

// flushIME sends committed text to the host and keeps the platform input
// method informed about the uncommitted buffer.
func (tv *terminalView) flushIME(gtx layout.Context) {
	composing := tv.compose.Start >= 0 && tv.compose.Start != tv.compose.End
	if !composing && len(tv.doc) > 0 {
		txt := string(tv.doc)
		tv.doc = tv.doc[:0]
		b := imeBytes(txt)
		if tv.takeCtrl() {
			b = ctrlBytes(string(b))
		}
		tv.typeBytes(gtx, b)
	}
	n := len(tv.doc)
	caret := f32.Pt(float32(tv.colX(tv.snap.CursorX)), float32((tv.snap.CursorY+1)*tv.cellH))
	pad := float32(gtx.Dp(termPadding))
	caret = caret.Add(f32.Pt(pad, pad))
	if tv.imeInit && tv.imeSynced == string(tv.doc) && tv.imeCaret == caret {
		return
	}
	tv.imeInit, tv.imeSynced, tv.imeCaret = true, string(tv.doc), caret
	gtx.Execute(key.SnippetCmd{Tag: tv, Snippet: key.Snippet{Range: key.Range{Start: 0, End: n}, Text: string(tv.doc)}})
	gtx.Execute(key.SelectionCmd{Tag: tv, Range: key.Range{Start: n, End: n}, Caret: key.Caret{
		Pos: caret, Ascent: float32(tv.cellAscent), Descent: float32(tv.cellH - tv.cellAscent),
	}})
}
