package ui

import (
	"image"
	"path"
	"sync"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget/material"

	"go-ssh/internal/remotefs"
)

// dropZone is the window area that takes dropped files: the Files panel
// (or its rail) of the shown session while no modal is open. The UI
// goroutine publishes it every frame; native drop callbacks read it.
type dropZone struct {
	mu   sync.Mutex
	rect image.Rectangle
}

func (z *dropZone) set(r image.Rectangle) {
	z.mu.Lock()
	z.rect = r
	z.mu.Unlock()
}

func (z *dropZone) get() image.Rectangle {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.rect
}

// The native drag callbacks run on the platform's UI thread, where calling
// into Gio (App.post invalidates the window) can deadlock. They hand their
// work to a goroutine instead, through a channel that keeps the order.

const dragQueueLen = 64

func (a *App) startDragQueue() {
	a.dragQ = make(chan func(), dragQueueLen)
	go func() {
		for f := range a.dragQ {
			a.post(f)
		}
	}()
}

// queueDrag hands f to the UI goroutine. Hover updates may be dropped when
// the queue is full; drops and exits are always delivered.
func (a *App) queueDrag(f func(), mustDeliver bool) {
	if mustDeliver {
		a.dragQ <- f
		return
	}
	select {
	case a.dragQ <- f:
	default:
	}
}

// DragOver implements native.DropHandler.
func (a *App) DragOver(x, y int) bool {
	r := a.drop.get()
	pt := image.Pt(x, y)
	in := pt.In(r)
	a.queueDrag(func() {
		if tv := a.current(); tv != nil {
			tv.files.dragOver(pt.Sub(r.Min), in)
		}
	}, false)
	return in
}

// DragExit implements native.DropHandler.
func (a *App) DragExit() {
	a.queueDrag(func() {
		for _, tv := range a.sessions {
			tv.files.dragOver(image.Point{}, false)
		}
	}, true)
}

// Drop implements native.DropHandler.
func (a *App) Drop(x, y int, paths []string) bool {
	r := a.drop.get()
	pt := image.Pt(x, y)
	if !pt.In(r) {
		return false
	}
	a.queueDrag(func() {
		if tv := a.current(); tv != nil {
			tv.files.drop(pt.Sub(r.Min), paths)
		}
	}, true)
	return true
}

// rowSpan is the vertical extent of a listed entry, in panel pixels.
type rowSpan struct {
	i      int
	y0, y1 int
}

// dragOver updates the drop highlight for a point in panel pixels.
func (p *filePanel) dragOver(pt image.Point, in bool) {
	if p.dropHover != in || p.dropPt != pt {
		p.dropHover, p.dropPt = in, pt
		p.app.w.Invalidate()
	}
}

// dropRow returns the index of the folder entry under pt, or -1.
func (p *filePanel) dropRow(pt image.Point) int {
	if !p.open || !p.listed {
		return -1
	}
	for _, r := range p.rowSpans {
		if pt.Y >= r.y0 && pt.Y < r.y1 && r.i < len(p.entries) && p.entries[r.i].Kind.IsDir() {
			return r.i
		}
	}
	return -1
}

// drop uploads paths into the folder under pt, or the shown folder.
func (p *filePanel) drop(pt image.Point, paths []string) {
	p.dropHover = false
	if !p.open || p.dir == "" {
		// Dropped on the rail: open the panel and upload once the shell's
		// current folder is known.
		p.pendingDrop = append(p.pendingDrop, paths...)
		if !p.open {
			p.open = true
			p.nextPoll = time.Now().Add(panelPollEvery)
		}
		p.refresh(remotefs.ModeList)
		return
	}
	dir := p.dir
	if i := p.dropRow(pt); i >= 0 {
		dir = path.Join(p.dir, p.entries[i].Name)
	}
	p.xfers.uploadPaths(paths, dir)
}

// takePendingDrop uploads files dropped on the closed rail, after a fresh
// listing told the current folder.
func (p *filePanel) takePendingDrop() {
	if len(p.pendingDrop) == 0 || p.dir == "" {
		return
	}
	paths := p.pendingDrop
	p.pendingDrop = nil
	p.xfers.uploadPaths(paths, p.dir)
}

// layoutDropHint draws the drop highlight over the open panel.
func (p *filePanel) layoutDropHint(gtx layout.Context, th *material.Theme) {
	if !p.dropHover {
		return
	}
	size := gtx.Constraints.Max
	target := p.dir
	if i := p.dropRow(p.dropPt); i >= 0 {
		target = path.Join(p.dir, p.entries[i].Name)
		for _, r := range p.rowSpans {
			if r.i == i {
				rr := image.Rect(gtx.Dp(4), r.y0, size.X-gtx.Dp(4), r.y1)
				off := op.Offset(rr.Min).Push(gtx.Ops)
				fillRRect(gtx, rr.Size(), 6, withAlpha(colAccent, 0x30))
				strokeRRect(gtx, rr.Size(), 6, 1, colAccent)
				off.Pop()
			}
		}
	} else {
		paint.FillShape(gtx.Ops, withAlpha(colAccent, 0x14), clip.Rect{Max: size}.Op())
	}
	strokeRRect(gtx, size, 0, 2, colAccent)

	name, _ := splitDisplayPath(target, p.home)
	if name == "" {
		name = "this folder"
	}
	m := op.Record(gtx.Ops)
	pgtx := gtx
	pgtx.Constraints = layout.Constraints{Max: image.Pt(max(0, size.X-gtx.Dp(40)), size.Y)}
	dims := layout.Inset{Top: 8, Bottom: 8, Left: 12, Right: 12}.Layout(pgtx, func(gtx layout.Context) layout.Dimensions {
		l := label(th, 13, colOnAccent, "Upload to "+printable(name))
		l.MaxLines = 1
		l.Truncator = "…"
		return l.Layout(gtx)
	})
	call := m.Stop()
	at := image.Pt((size.X-dims.Size.X)/2, size.Y-dims.Size.Y-gtx.Dp(16))
	off := op.Offset(at).Push(gtx.Ops)
	shadow(gtx, dims.Size, 10)
	fillRRect(gtx, dims.Size, 10, colAccent)
	call.Add(gtx.Ops)
	off.Pop()
}
