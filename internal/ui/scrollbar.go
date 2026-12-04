package ui

import (
	"image"
	"math"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
)

const (
	scrollbarWidth = unit.Dp(14) // hit area at the terminal's right edge
	scrollbarInset = unit.Dp(4)  // gap above and below the track
	scrollbarThin  = unit.Dp(6)  // drawn width
	scrollbarWide  = unit.Dp(9)  // drawn width while hovered or dragged
	scrollbarMin   = unit.Dp(28) // smallest thumb
)

// scrollbar is the history scrollbar of a terminal: always shown, dragged by
// its thumb, and a press on the track moves the thumb there.
type scrollbar struct {
	hovered  bool
	dragging bool
	grab     float32 // pointer offset from the thumb top while dragging
}

// barGeom is the vertical layout of the track and thumb, in pixels.
type barGeom struct {
	top, track      int // track start and length
	thumbTop, thumb int // thumb start and length
}

// barGeometry places the thumb for a view scrolled scroll lines up into hist
// history lines, with rows rows on screen. Without history the thumb fills
// the track.
func barGeometry(height, inset, minThumb, hist, rows, scroll int) barGeom {
	g := barGeom{top: inset, track: max(height-2*inset, 1)}
	if hist <= 0 {
		g.thumbTop, g.thumb = g.top, g.track
		return g
	}
	g.thumb = min(max(g.track*rows/(hist+rows), minThumb), g.track)
	scroll = min(max(scroll, 0), hist)
	g.thumbTop = g.top + (g.track-g.thumb)*(hist-scroll)/hist
	return g
}

// scrollFor returns the scroll that puts the thumb's top at y.
func (g barGeom) scrollFor(y float32, hist int) int {
	free := g.track - g.thumb
	if hist <= 0 || free <= 0 {
		return 0
	}
	frac := min(max((y-float32(g.top))/float32(free), 0), 1)
	return hist - int(math.Round(float64(frac)*float64(hist)))
}

func (tv *terminalView) barGeometry(gtx layout.Context, height int) barGeom {
	return barGeometry(height, gtx.Dp(scrollbarInset), gtx.Dp(scrollbarMin), tv.snap.HistoryLines, tv.snap.Rows, tv.scroll)
}

// updateScrollbar handles pointer input on the scrollbar of the given
// height. It uses the previous frame's snapshot for the history size.
func (tv *terminalView) updateScrollbar(gtx layout.Context, height int) {
	b := &tv.bar
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target:  b,
			Kinds:   pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Enter | pointer.Leave | pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -1 << 30, Max: 1 << 30},
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		g := tv.barGeometry(gtx, height)
		switch e.Kind {
		case pointer.Enter:
			b.hovered = true
		case pointer.Leave:
			b.hovered = false
		case pointer.Scroll:
			tv.handleScroll(e.Scroll.Y)
		case pointer.Press:
			tv.requestFocus(gtx)
			if !e.Buttons.Contain(pointer.ButtonPrimary) {
				break
			}
			b.dragging = true
			y := e.Position.Y
			if y >= float32(g.thumbTop) && y < float32(g.thumbTop+g.thumb) {
				b.grab = y - float32(g.thumbTop)
			} else {
				// Jump: centre the thumb on the pointer and keep dragging.
				b.grab = float32(g.thumb) / 2
				tv.setScroll(g.scrollFor(y-b.grab, tv.snap.HistoryLines))
			}
		case pointer.Drag:
			if b.dragging {
				tv.setScroll(g.scrollFor(e.Position.Y-b.grab, tv.snap.HistoryLines))
			}
		case pointer.Release, pointer.Cancel:
			b.dragging = false
		}
	}
}

// layoutScrollbar registers the scrollbar's input area and draws it in r,
// in terminal-area pixels. It must come after the terminal's input area so
// that it gets the pointer first.
func (tv *terminalView) layoutScrollbar(gtx layout.Context, r image.Rectangle) {
	b := &tv.bar
	area := clip.Rect(r).Push(gtx.Ops)
	event.Op(gtx.Ops, b)
	pointer.CursorDefault.Add(gtx.Ops)
	area.Pop()

	g := tv.barGeometry(gtx, r.Dy())
	w := gtx.Dp(scrollbarThin)
	if b.hovered || b.dragging {
		w = gtx.Dp(scrollbarWide)
	}
	x := r.Min.X + (r.Dx()-w)/2
	track := image.Rect(x, r.Min.Y+g.top, x+w, r.Min.Y+g.top+g.track)
	paint.FillShape(gtx.Ops, withAlpha(colText, 0x12), clip.UniformRRect(track, w/2).Op(gtx.Ops))

	thumbCol := withAlpha(colText, 0x50)
	switch {
	case b.dragging:
		thumbCol = colAccent
	case b.hovered:
		thumbCol = withAlpha(colText, 0x90)
	}
	if tv.snap.HistoryLines == 0 {
		thumbCol = withAlpha(colText, 0x28) // nothing to scroll yet
	}
	thumb := image.Rect(x, r.Min.Y+g.thumbTop, x+w, r.Min.Y+g.thumbTop+g.thumb)
	paint.FillShape(gtx.Ops, thumbCol, clip.UniformRRect(thumb, w/2).Op(gtx.Ops))
}
