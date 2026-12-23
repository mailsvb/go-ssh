package ui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/conn"
	"go-ssh/internal/native"
	"go-ssh/internal/remotefs"
)

const (
	panelRailW       = unit.Dp(18)
	panelRailWTouch  = unit.Dp(30)  // wide enough for a finger
	panelFullBelow   = unit.Dp(720) // on mobile the panel covers narrower sessions
	panelW           = unit.Dp(280) // default width, at most panelDefaultFrac
	panelDefaultFrac = 0.4
	panelMaxFrac     = 0.5          // the user may widen it up to this
	panelMinW        = unit.Dp(180) // and narrow it down to this
	panelGripW       = unit.Dp(6)   // drag area on the left edge

	panelEnterDelay   = 400 * time.Millisecond // after Enter, before re-listing
	panelPollEvery    = 2 * time.Second        // cwd check while open
	panelProbeTimeout = 20 * time.Second       // per probe
	panelSpinnerDelay = 150 * time.Millisecond // header spinner only for slower probes
	panelNoteFor      = 6 * time.Second        // transient footer notes
)

// filePanel is the side panel listing the shell's working directory. It is
// owned by the UI goroutine; probes run in the background and hand their
// results back through App.post.
type filePanel struct {
	app    *App
	cn     *conn.Conn
	ctx    context.Context
	cancel context.CancelFunc

	// off is set for a session without files, on a serial device. The panel
	// is never shown then.
	off bool

	open                       bool
	rail, closeBtn, refreshBtn widget.Clickable

	// Width set by dragging the left edge, as a fraction of the session
	// width; 0 until the user drags, which keeps the default width. It
	// outlives closing and reopening the panel.
	frac      float32
	resize    struct{} // tag of the drag area
	resizing  bool
	gripHover bool
	grabX     float32 // pointer x within the drag area at the press
	lastW     int     // width and session width of the last frame, pixels
	lastTotal int
	// full is set while the open panel covers the whole session, as on
	// phones where it would leave the terminal too narrow.
	full bool

	retryBtn, uploadBtn widget.Clickable
	// onEdit opens the editor for a remote file.
	onEdit func(path string)
	list   widget.List
	rows   []entryRow // per listed entry, by index

	// File transfers of this session.
	xfers *transfers

	// Transient note in the footer.
	noteText  string
	noteUntil time.Time

	// Files dragged in from other apps.
	dropHover   bool
	dropPt      image.Point // panel pixels
	pendingDrop []string    // dropped on the closed rail, waiting for the folder
	bodyTop     int         // y of the list area
	rowSpans    []rowSpan   // visible entries, panel pixels
	rowH        []int       // laid out height per entry

	// What is shown.
	dir, home string
	source    remotefs.Source
	entries   []remotefs.Entry
	listed    bool // entries belong to dir
	truncated bool
	err       string

	// Root shells in the terminal: listing and editing through sudo.
	su sudoPanel

	// What the probes learned.
	pid     int
	osc7Dir string
	broken  bool // the server cannot run the probe; stop polling

	// Probe scheduling.
	busy      bool
	busyMode  remotefs.Mode
	busySince time.Time
	queued    bool // full listing requested while a probe ran
	gen       int
	enterAt   time.Time
	nextPoll  time.Time
}

// entryRow holds the widgets of one listed entry.
type entryRow struct {
	hover    widget.Clickable
	download widget.Clickable
	edit     widget.Clickable

	// Dragging the file out of the window.
	pressAt  f32.Point
	pressed  bool
	dragging bool
}

// dragStartDist is how far the pointer moves before a press on a file row
// becomes a drag to another app.
const dragStartDist = unit.Dp(6)

// newFilePanel returns the panel for the session on cn. The login password
// ("" for key logins) is tried first when sudo asks for one. A session on a
// serial device has no cn, and its panel is off.
func newFilePanel(a *App, cn *conn.Conn) *filePanel {
	ctx, cancel := context.WithCancel(context.Background())
	p := &filePanel{app: a, cn: cn, ctx: ctx, cancel: cancel}
	p.list.Axis = layout.Vertical
	p.xfers = newTransfers(a, p)
	if cn == nil {
		p.off = true
		cancel()
		return p
	}
	l := cn.Login()
	p.su.init(cn.Root(), l.User, l.Password)
	return p
}

// stop cancels running probes and transfers; the panel stays inert
// afterwards.
func (p *filePanel) stop() {
	if p.ctx.Err() != nil {
		return
	}
	p.cancel()
	p.xfers.stop()
}

// lost makes the panel inert because the connection was lost. It keeps what
// it shows until renew replaces it.
func (p *filePanel) lost() {
	if p.ctx.Err() != nil {
		return
	}
	p.cancel()
	p.xfers.lost()
	p.busy, p.resizing, p.dropHover = false, false, false
}

// renew returns the panel for the connection that follows a lost one.
func (p *filePanel) renew(cn *conn.Conn) *filePanel {
	n := newFilePanel(p.app, cn)
	n.open, n.frac, n.full, n.onEdit = p.open, p.frac, p.full, p.onEdit
	n.lastW, n.lastTotal = p.lastW, p.lastTotal
	n.xfers.jobs = slices.Clone(p.xfers.jobs)
	if n.open {
		n.nextPoll = time.Now().Add(panelPollEvery)
		n.noteEnter(time.Now())
	}
	return n
}

// note shows msg in the footer for a few seconds.
func (p *filePanel) note(msg string) {
	p.noteText, p.noteUntil = msg, time.Now().Add(panelNoteFor)
	p.app.w.Invalidate()
}

// chooseUpload lets the user pick files to upload into the shown folder.
func (p *filePanel) chooseUpload() {
	dir := p.dir
	if dir == "" {
		return
	}
	go func() {
		paths, err := p.app.native.OpenFiles("Upload to " + dir)
		p.app.post(func() {
			switch {
			case errors.Is(err, native.ErrCancelled):
			case err != nil:
				p.note("Cannot open the file dialog: " + err.Error())
			case p.ctx.Err() == nil:
				p.xfers.uploadPaths(paths, dir)
			}
		})
	}()
}

// chooseDownload asks where to save the remote file src.
func (p *filePanel) chooseDownload(src string) {
	name := path.Base(src)
	go func() {
		dst, err := p.app.native.SaveFile("Download "+name, name)
		p.app.post(func() {
			switch {
			case errors.Is(err, native.ErrCancelled):
			case err != nil:
				p.note("Cannot open the file dialog: " + err.Error())
			case p.ctx.Err() == nil:
				p.xfers.download(src, dst, false, func(err error) {
					// On mobile the file is exported from the app's cache now.
					ferr := p.app.native.FinishSave(dst, err)
					if err == nil && ferr != nil && !errors.Is(ferr, native.ErrCancelled) {
						p.app.post(func() { p.note("Cannot export " + name + ": " + ferr.Error()) })
					}
				})
			}
		})
	}()
}

// width is the horizontal space the panel takes from a window of width total.
func (p *filePanel) width(gtx layout.Context, total int) int {
	p.lastTotal = total
	p.full = false
	if p.off {
		return 0
	}
	if !p.open {
		if mobile {
			return gtx.Dp(panelRailWTouch)
		}
		return gtx.Dp(panelRailW)
	}
	if mobile && total < gtx.Dp(panelFullBelow) {
		p.full, p.lastW = true, total
		return total
	}
	p.lastW = panelWidth(total, p.frac, gtx.Dp(panelW), gtx.Dp(panelMinW))
	return p.lastW
}

// panelWidth is the open panel's width in a session total pixels wide:
// the default (defW, at most panelDefaultFrac of total) until the user set
// a fraction, then that fraction within [minW, panelMaxFrac of total].
func panelWidth(total int, frac float32, defW, minW int) int {
	if total <= 0 {
		return 0
	}
	if frac <= 0 {
		return max(0, min(defW, int(float32(total)*panelDefaultFrac)))
	}
	return clampPanelW(int(math.Round(float64(frac*float32(total)))), total, minW)
}

// clampPanelW limits a dragged width to [minW, panelMaxFrac of total].
func clampPanelW(w, total, minW int) int {
	hi := int(float32(total) * panelMaxFrac)
	return max(min(minW, hi), min(w, hi))
}

// updateResize follows drags of the panel's left edge. It reports whether
// the edge was pressed.
func (p *filePanel) updateResize(gtx layout.Context) (pressed bool) {
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &p.resize,
			Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Enter | pointer.Leave,
		})
		if !ok {
			return pressed
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Enter:
			p.gripHover = true
		case pointer.Leave:
			p.gripHover = false
		case pointer.Press:
			if e.Buttons == pointer.ButtonPrimary && p.open {
				p.resizing, p.grabX, pressed = true, e.Position.X, true
			}
		case pointer.Drag:
			// Positions are relative to the edge as it was last drawn, so
			// the new width follows from the last frame's width.
			if p.resizing && p.open && p.lastTotal > 0 {
				w := p.lastW - int(math.Round(float64(e.Position.X-p.grabX)))
				w = clampPanelW(w, p.lastTotal, gtx.Dp(panelMinW))
				p.frac = float32(w) / float32(p.lastTotal)
			}
		case pointer.Release, pointer.Cancel:
			p.resizing = false
		}
	}
}

// noteEnter is called when a command line was sent to the shell.
func (p *filePanel) noteEnter(now time.Time) {
	if p.open {
		p.enterAt = now.Add(panelEnterDelay)
	}
}

// noteOSC7 is called when the shell reports its directory itself.
func (p *filePanel) noteOSC7(dir string) {
	p.osc7Dir = dir
	if p.open && dir != p.dir {
		p.refresh(remotefs.ModeList)
	}
}

func (p *filePanel) refresh(mode remotefs.Mode) {
	if p.ctx.Err() != nil {
		return
	}
	if p.busy {
		if mode == remotefs.ModeList {
			p.queued = true
		}
		return
	}
	p.busy, p.busyMode, p.busySince = true, mode, time.Now()
	p.gen++
	gen := p.gen
	hint := remotefs.Hint{PID: p.pid, Dir: p.osc7Dir}
	viaSudo := p.useSudo()
	fast := viaSudo && !p.su.noFast
	ctx, cancel := context.WithTimeout(p.ctx, panelProbeTimeout)
	go func() {
		defer cancel()
		onDir := func(r remotefs.Result) {
			p.app.post(func() { p.onDir(gen, viaSudo, r) })
		}
		var res remotefs.Result
		var err error
		if fast {
			res, err = rootProbe(ctx, p.cn, hint, mode, onDir)
			if errors.Is(err, errNoFastPath) {
				p.app.post(func() { p.su.noFast = true })
				fast = false
			}
		}
		if !fast {
			ex := remotefs.Execer(p.cn)
			if viaSudo {
				ex = p.su.sudo
			}
			res, err = remotefs.Probe(ctx, ex, hint, mode, onDir)
		}
		p.app.post(func() { p.finish(gen, mode, viaSudo, res, err) })
	}()
	p.app.w.Invalidate()
}

// onDir shows a new directory right away, before its listing arrives.
func (p *filePanel) onDir(gen int, viaSudo bool, r remotefs.Result) {
	if gen != p.gen || p.busyMode != remotefs.ModeList || r.Dir == p.dir {
		return
	}
	if viaSudo != (r.Root && p.su.sudo.Ready()) {
		return // into or out of a root shell: finish lists again
	}
	p.dir, p.home, p.source = r.Dir, r.Home, r.Source
	p.entries, p.listed, p.truncated, p.err = nil, false, false, ""
	p.list.Position = layout.Position{}
}

func (p *filePanel) finish(gen int, mode remotefs.Mode, viaSudo bool, res remotefs.Result, err error) {
	if gen != p.gen || p.ctx.Err() != nil {
		return
	}
	p.busy = false
	if res.PID > 0 {
		p.pid = res.PID
	}
	var dirErr *remotefs.DirError
	var sudoErr *conn.SudoError
	if err == nil || errors.As(err, &dirErr) {
		p.setRoot(res.Root)
	} else if viaSudo && errors.As(err, &sudoErr) {
		p.sudoFailed(err)
	}
	switch {
	case viaSudo != p.useSudo():
		// The terminal entered or left a root shell, or sudo was locked:
		// this result is from the wrong side, list again.
		p.queued = true
	case err != nil && !errors.As(err, &dirErr):
		p.err = describeProbeError(err)
		p.listed, p.entries = false, nil
		p.broken = !errors.Is(err, context.DeadlineExceeded)
	case mode == remotefs.ModeCWD:
		if res.Dir != p.dir {
			p.queued = true
		}
	default:
		p.broken = false
		if res.Dir != p.dir {
			p.list.Position = layout.Position{}
		}
		p.dir, p.home, p.source = res.Dir, res.Home, res.Source
		if err != nil {
			p.err = describeProbeError(err)
			p.listed, p.entries, p.truncated = false, nil, false
		} else {
			p.err = ""
			p.listed, p.entries, p.truncated = true, res.Entries, res.Truncated
		}
		p.takePendingDrop()
	}
	if p.queued {
		p.queued = false
		if p.open {
			p.refresh(remotefs.ModeList)
		}
	}
}

func describeProbeError(err error) string {
	var de *remotefs.DirError
	switch {
	case errors.As(err, &de):
		return "Cannot list this folder: " + de.Error() + "."
	case errors.Is(err, context.DeadlineExceeded):
		return "The server took too long to answer."
	}
	return "File listing is not available on this server: " + err.Error()
}

// update handles clicks and timers. It reports whether the panel was
// clicked, so the caller can hand keyboard focus back to the terminal.
func (p *filePanel) update(gtx layout.Context) (clicked bool) {
	if p.off {
		return false
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: p, Kinds: pointer.Press})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok && e.Kind == pointer.Press {
			clicked = true
		}
	}
	if p.updateSudo(gtx) {
		// The press was on the password form, which keeps the keyboard.
		defer func() { clicked = false }()
	}
	if p.updateResize(gtx) {
		clicked = true
	}
	if p.rail.Clicked(gtx) && !p.open {
		p.open = true
		p.nextPoll = gtx.Now.Add(panelPollEvery)
		p.refresh(remotefs.ModeList)
		clicked = true
	}
	if p.closeBtn.Clicked(gtx) {
		p.open, p.enterAt, p.queued = false, time.Time{}, false
		p.resizing, p.gripHover = false, false
		clicked = true
	}
	if p.refreshBtn.Clicked(gtx) || p.retryBtn.Clicked(gtx) {
		p.broken = false
		p.refresh(remotefs.ModeList)
		clicked = true
	}
	if p.uploadBtn.Clicked(gtx) {
		p.chooseUpload()
		clicked = true
	}
	if p.listed {
		for i := range min(len(p.rows), len(p.entries)) {
			if p.rows[i].download.Clicked(gtx) {
				p.chooseDownload(path.Join(p.dir, p.entries[i].Name))
				clicked = true
			}
			if p.rows[i].edit.Clicked(gtx) && p.onEdit != nil && p.entries[i].Editable() {
				p.onEdit(path.Join(p.dir, p.entries[i].Name))
				clicked = true
			}
			p.rowDrag(gtx, i)
		}
	}
	if p.xfers.update(gtx) {
		clicked = true
	}
	if !p.noteUntil.IsZero() {
		if gtx.Now.Before(p.noteUntil) {
			gtx.Execute(op.InvalidateCmd{At: p.noteUntil})
		} else {
			p.noteText, p.noteUntil = "", time.Time{}
		}
	}
	if !p.open {
		return clicked
	}
	if !p.enterAt.IsZero() && !gtx.Now.Before(p.enterAt) {
		p.enterAt = time.Time{}
		p.broken = false
		p.refresh(remotefs.ModeList)
	}
	if !gtx.Now.Before(p.nextPoll) {
		p.nextPoll = gtx.Now.Add(panelPollEvery)
		if !p.busy && !p.broken {
			p.refresh(remotefs.ModeCWD)
		}
	}
	next := p.nextPoll
	if !p.enterAt.IsZero() && p.enterAt.Before(next) {
		next = p.enterAt
	}
	gtx.Execute(op.InvalidateCmd{At: next})
	return clicked
}

// layout draws the rail (closed) or the panel (open) into the exact
// constraints it is given.
func (p *filePanel) layout(gtx layout.Context, th *material.Theme) layout.Dimensions {
	size := gtx.Constraints.Max
	if size.X <= 0 || size.Y <= 0 {
		return layout.Dimensions{}
	}
	area := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, p)
	defer area.Pop()
	if !p.open {
		return p.layoutRail(gtx)
	}
	paint.FillShape(gtx.Ops, colSurface, clip.Rect{Max: size}.Op())
	paint.FillShape(gtx.Ops, colBorder, clip.Rect{Max: image.Pt(max(1, gtx.Dp(1)), size.Y)}.Op())
	defer p.layoutDropHint(gtx, th)
	p.rowSpans = p.rowSpans[:0]
	dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := p.layoutHeader(gtx, th)
			p.bodyTop = d.Size.Y + max(1, gtx.Dp(1))
			return d
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			sz := image.Pt(gtx.Constraints.Max.X, max(1, gtx.Dp(1)))
			paint.FillShape(gtx.Ops, colBorder, clip.Rect{Max: sz}.Op())
			return layout.Dimensions{Size: sz}
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return p.layoutSudo(gtx, th) }),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return p.layoutBody(gtx, th) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return p.xfers.layout(gtx, th) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return p.layoutFooter(gtx, th) }),
	)
	if !p.full {
		p.layoutGrip(gtx, size)
	}
	return dims
}

// layoutGrip adds the drag area on the left edge, above the content, and
// highlights the edge while it is hovered or dragged.
func (p *filePanel) layoutGrip(gtx layout.Context, size image.Point) {
	if p.resizing || p.gripHover {
		paint.FillShape(gtx.Ops, colAccent, clip.Rect{Max: image.Pt(max(1, gtx.Dp(2)), size.Y)}.Op())
	}
	area := clip.Rect{Max: image.Pt(gtx.Dp(panelGripW), size.Y)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &p.resize)
	pointer.CursorColResize.Add(gtx.Ops)
	area.Pop()
}

func (p *filePanel) layoutRail(gtx layout.Context) layout.Dimensions {
	return p.rail.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		sz := gtx.Constraints.Max
		bg, fg := colSurface, colMuted
		if p.rail.Hovered() {
			bg, fg = colSurface3, colText
		}
		if p.dropHover {
			bg, fg = withAlpha(colAccent, 0x50), colText
		}
		paint.FillShape(gtx.Ops, bg, clip.Rect{Max: sz}.Op())
		paint.FillShape(gtx.Ops, colBorder, clip.Rect{Max: image.Pt(max(1, gtx.Dp(1)), sz.Y)}.Op())
		pointer.CursorPointer.Add(gtx.Ops)

		s := gtx.Dp(12)
		x := (sz.X - s + gtx.Dp(1)) / 2
		y := sz.Y/2 - s - gtx.Dp(3)
		off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
		sidebarIcon(gtx, s, fg)
		off.Pop()
		off = op.Offset(image.Pt(x, sz.Y/2+gtx.Dp(3))).Push(gtx.Ops)
		chevronIcon(gtx, s, fg, true)
		off.Pop()
		return layout.Dimensions{Size: sz}
	})
}

// iconButton is a small square, hover-highlighted button.
func iconButton(gtx layout.Context, c *widget.Clickable, draw func(gtx layout.Context, s int, col color.NRGBA)) layout.Dimensions {
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		sz := image.Pt(gtx.Dp(26), gtx.Dp(26))
		fg := colMuted
		if c.Hovered() {
			fillRRect(gtx, sz, 6, colSurface3)
			fg = colText
		}
		pointer.CursorPointer.Add(gtx.Ops)
		s := gtx.Dp(14)
		off := op.Offset(image.Pt((sz.X-s)/2, (sz.Y-s)/2)).Push(gtx.Ops)
		draw(gtx, s, fg)
		off.Pop()
		return layout.Dimensions{Size: sz}
	})
}

func (p *filePanel) headerSpinner(gtx layout.Context) bool {
	if !p.busy || p.busyMode != remotefs.ModeList || !p.listed {
		return false
	}
	at := p.busySince.Add(panelSpinnerDelay)
	if gtx.Now.Before(at) {
		gtx.Execute(op.InvalidateCmd{At: at})
		return false
	}
	return true
}

func (p *filePanel) layoutHeader(gtx layout.Context, th *material.Theme) layout.Dimensions {
	name, parent := splitDisplayPath(p.dir, p.home)
	return layout.Inset{Top: 10, Bottom: 10, Left: 14, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(icon(gtx.Dp(16), func(gtx layout.Context, s int) { folderIcon(gtx, s, colAccent) })),
			hspace(10),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						l := label(th, 14, colText, orDefault(name, "Files"))
						l.Font.Weight = font.SemiBold
						l.MaxLines = 1
						return l.Layout(gtx)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if parent == "" {
							return layout.Dimensions{}
						}
						l := monoLabel(th, 11, colMuted, parent)
						l.MaxLines = 1
						return l.Layout(gtx)
					}),
				)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if !p.useSudo() {
					return layout.Dimensions{}
				}
				return layout.Inset{Left: 6, Right: 2}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return rootChip(gtx, th)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if !p.headerSpinner(gtx) {
					return layout.Dimensions{}
				}
				return layout.Inset{Left: 6, Right: 4}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return spinner(gtx, gtx.Dp(14), colAccent)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if p.dir == "" {
					return layout.Dimensions{}
				}
				return iconButton(gtx, &p.uploadBtn, func(gtx layout.Context, s int, c color.NRGBA) {
					arrowIcon(gtx, s, c, true)
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return iconButton(gtx, &p.refreshBtn, refreshIcon)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return iconButton(gtx, &p.closeBtn, func(gtx layout.Context, s int, c color.NRGBA) {
					chevronIcon(gtx, s, c, false)
				})
			}),
		)
	})
}

func (p *filePanel) layoutBody(gtx layout.Context, th *material.Theme) layout.Dimensions {
	switch {
	case p.err != "":
		return layout.Inset{Top: 16, Left: 16, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(label(th, 13, colDanger, p.err).Layout),
				vspace(12),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return button(gtx, th, &p.retryBtn, btnGhost, "Retry")
				}),
			)
		})
	case !p.listed:
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return spinner(gtx, gtx.Dp(24), colAccent) }),
				vspace(10),
				layout.Rigid(label(th, 13, colMuted, "Listing …").Layout),
			)
		})
	case len(p.entries) == 0:
		return layout.Inset{Top: 16, Left: 16, Right: 16}.Layout(gtx, label(th, 13, colMuted, "Empty folder").Layout)
	}
	gtx.Constraints.Min = gtx.Constraints.Max
	return layout.Inset{Top: 4, Bottom: 4}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		if len(p.rows) < len(p.entries) {
			p.rows = append(p.rows, make([]entryRow, len(p.entries)-len(p.rows))...)
		}
		if len(p.rowH) < len(p.entries) {
			p.rowH = append(p.rowH, make([]int, len(p.entries)-len(p.rowH))...)
		}
		dims := material.List(th, &p.list).Layout(gtx, len(p.entries), func(gtx layout.Context, i int) layout.Dimensions {
			d := p.layoutEntry(gtx, th, p.entries[i], &p.rows[i])
			p.rowH[i] = d.Size.Y
			return d
		})
		// Remember where the visible rows are, for drops onto folders.
		top := p.bodyTop + gtx.Dp(4)
		y := top - p.list.Position.Offset
		for i := p.list.Position.First; i < min(len(p.entries), p.list.Position.First+p.list.Position.Count); i++ {
			y0, y1 := max(y, top), min(y+p.rowH[i], top+dims.Size.Y)
			if y1 > y0 {
				p.rowSpans = append(p.rowSpans, rowSpan{i: i, y0: y0, y1: y1})
			}
			y += p.rowH[i]
		}
		return dims
	})
}

func (p *filePanel) layoutEntry(gtx layout.Context, th *material.Theme, e remotefs.Entry, row *entryRow) layout.Dimensions {
	fg := colText
	if e.Hidden() {
		fg = colMuted
	}
	canDownload := !e.Kind.IsDir() && e.Kind != remotefs.KindOther
	// The row's own area (around the hover clickable) receives the presses
	// and drags that start a drag to another app.
	m := op.Record(gtx.Ops)
	dims := row.hover.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		hovered := row.hover.Hovered() || row.download.Hovered() || row.edit.Hovered()
		m := op.Record(gtx.Ops)
		dims := layout.Inset{Top: 1, Bottom: 1, Left: 14, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(icon(gtx.Dp(16), func(gtx layout.Context, s int) { entryIcon(gtx, s, e) })),
				hspace(10),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					l := label(th, 13, fg, printable(e.Name))
					l.MaxLines = 1
					l.Truncator = "…"
					l.WrapPolicy = text.WrapGraphemes
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					// Always shown, so writable files stand out.
					if !e.Editable() {
						return layout.Dimensions{}
					}
					return iconButton(gtx, &row.edit, pencilIcon)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					// Same height whether or not the button shows.
					// Touch screens have no hover: always shown there.
					if !(hovered || mobile) || !canDownload {
						return layout.Dimensions{Size: image.Pt(gtx.Dp(26), gtx.Dp(26))}
					}
					return iconButton(gtx, &row.download, func(gtx layout.Context, s int, c color.NRGBA) {
						arrowIcon(gtx, s, c, false)
					})
				}),
			)
		})
		call := m.Stop()
		if hovered {
			paint.FillShape(gtx.Ops, colSurface2, clip.Rect{Max: dims.Size}.Op())
		}
		call.Add(gtx.Ops)
		return dims
	})
	call := m.Stop()
	area := clip.Rect{Max: dims.Size}.Push(gtx.Ops)
	if canDownload {
		event.Op(gtx.Ops, row)
	}
	call.Add(gtx.Ops)
	area.Pop()
	return dims
}

// rowDrag turns a press and move on file row i into a native drag: the
// file is downloaded to wherever it is dropped.
func (p *filePanel) rowDrag(gtx layout.Context, i int) {
	row := &p.rows[i]
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: row,
			Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel,
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Press:
			if e.Buttons == pointer.ButtonPrimary {
				row.pressed, row.pressAt = true, e.Position
			}
		case pointer.Drag:
			if !row.pressed || row.dragging {
				continue
			}
			d := e.Position.Sub(row.pressAt)
			lim := float32(gtx.Dp(dragStartDist))
			if d.X*d.X+d.Y*d.Y < lim*lim {
				continue
			}
			row.pressed = false
			if i < len(p.entries) && p.listed {
				row.dragging = p.dragOut(i)
			}
		case pointer.Release, pointer.Cancel:
			row.pressed = false
		}
	}
}

// dragOut starts a native drag of entry i.
func (p *filePanel) dragOut(i int) bool {
	e := p.entries[i]
	row := &p.rows[i]
	src := path.Join(p.dir, e.Name)
	return p.app.native.BeginDrag(native.DragItem{
		Name: e.Name,
		Size: -1,
		Write: func(dst string) error {
			done := make(chan error, 1)
			p.app.post(func() {
				if p.ctx.Err() != nil {
					done <- context.Canceled
					return
				}
				p.xfers.download(src, dst, true, func(err error) { done <- err })
			})
			return <-done
		},
		Open: func() (io.ReadCloser, error) {
			pr, pw := io.Pipe()
			p.app.post(func() {
				if p.ctx.Err() != nil {
					pw.CloseWithError(context.Canceled)
					return
				}
				// A nil error closes the pipe with io.EOF for the reader.
				p.xfers.stream(src, e.Name, pw, func(err error) { pw.CloseWithError(err) })
			})
			return pr, nil
		},
		Ended: func(bool) {
			go p.app.post(func() { row.dragging = false })
		},
	})
}

func entryIcon(gtx layout.Context, s int, e remotefs.Entry) {
	var c color.NRGBA
	switch {
	case e.Kind.IsDir():
		c = colAccent
		folderIcon(gtx, s, c)
	case e.Kind == remotefs.KindExec:
		c = colSuccess
		fileIcon(gtx, s, c)
	default:
		c = colMuted
		fileIcon(gtx, s, c)
	}
	if e.Hidden() {
		// Dimmed by drawing a translucent panel colour over the icon.
		paint.FillShape(gtx.Ops, withAlpha(colSurface, 0x70), clip.Rect{Max: image.Pt(s, s)}.Op())
	}
	if e.Kind.IsLink() {
		linkBadge(gtx, s, colText)
	}
}

func (p *filePanel) layoutFooter(gtx layout.Context, th *material.Theme) layout.Dimensions {
	var notes []string
	if p.noteText != "" {
		notes = append(notes, p.noteText)
	}
	if p.listed && p.truncated {
		notes = append(notes, "Showing the first "+strconv.Itoa(len(p.entries))+" entries.")
	}
	if p.su.root && !p.useSudo() && !p.su.ask && p.su.err == "" {
		notes = append(notes, "The terminal is in a root shell; files are listed without root rights.")
	}
	if p.source == remotefs.SourceHome && p.dir != "" {
		notes = append(notes, "Shell directory not detected — showing home.")
	}
	if len(notes) == 0 {
		return layout.Dimensions{}
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			sz := image.Pt(gtx.Constraints.Max.X, max(1, gtx.Dp(1)))
			paint.FillShape(gtx.Ops, colBorder, clip.Rect{Max: sz}.Op())
			return layout.Dimensions{Size: sz}
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 8, Bottom: 8, Left: 14, Right: 14}.Layout(gtx,
				label(th, 11, colMuted, strings.Join(notes, "\n")).Layout)
		}),
	)
}

// splitDisplayPath turns dir into a title (last element) and its parent,
// writing the home directory as "~".
func splitDisplayPath(dir, home string) (name, parent string) {
	if dir == "" {
		return "", ""
	}
	d := dir
	if home != "" && home != "/" {
		if d == home {
			return "~", ""
		}
		if rest, ok := strings.CutPrefix(d, strings.TrimSuffix(home, "/")+"/"); ok {
			d = "~/" + rest
		}
	}
	if d == "/" {
		return "/", ""
	}
	d = strings.TrimSuffix(d, "/")
	parent, name = path.Split(d)
	if parent != "/" {
		parent = strings.TrimSuffix(parent, "/")
	}
	return name, parent
}

// printable replaces control characters (e.g. newlines in file names) the
// way ls -q does.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
