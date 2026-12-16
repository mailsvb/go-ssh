package ui

import (
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

const (
	// Auto-scroll speeds in lines per second: at the edge of the text, what
	// each row of distance beyond it adds, and the limit.
	autoScrollBase = 12
	autoScrollGain = 12
	autoScrollMax  = 120
	// autoScrollStep limits the time one frame accounts for, so that a
	// stalled frame does not make the view jump.
	autoScrollStep = 100 * time.Millisecond

	// dragSlop is how far the pointer moves up or down within a cell before
	// a press counts as a drag. Leaving the cell always counts.
	dragSlop = unit.Dp(4)
)

// selDrag is the pointer state of a selection drag.
type selDrag struct {
	press f32.Point // where the button went down
	pos   f32.Point // where the pointer is, possibly outside the window
	at    time.Time // last auto-scroll step; zero while not scrolling
	rem   float32   // part of a line scrolled so far, negative for up
}

// edgeOverrun returns how far y is outside the text between top and bottom:
// negative above it, positive below it, 0 inside. ok is false inside.
func edgeOverrun(y, top, bottom float32) (over float32, ok bool) {
	switch {
	case y < top:
		return y - top, true
	case y >= bottom:
		return y - bottom, true
	}
	return 0, false
}

// autoScrollSpeed returns the lines per second to scroll for a pointer dist
// pixels outside the text.
func autoScrollSpeed(dist float32, cellH int) float32 {
	return min(autoScrollBase+autoScrollGain*max(dist, 0)/float32(max(cellH, 1)), autoScrollMax)
}

// dragTo notes the pointer position of a selection drag.
func (tv *terminalView) dragTo(gtx layout.Context, p f32.Point) {
	tv.drag.pos = p
	dy := p.Y - tv.drag.press.Y
	slop := float32(gtx.Dp(dragSlop))
	// The distance matters on the first and last row, where positions
	// outside the text map to the pressed cell.
	if tv.cellAt(gtx, p) != tv.lastPressCell || dy > slop || dy < -slop {
		tv.sel.moved = true
	}
}

// autoScroll moves the view while a selection is dragged above or below the
// text, and reports whether it did. It asks for the next frame itself, as
// the pointer may be held still.
func (tv *terminalView) autoScroll(gtx layout.Context) bool {
	d := &tv.drag
	pad := float32(gtx.Dp(termPadding))
	over, out := edgeOverrun(d.pos.Y, pad, pad+float32(tv.rows*tv.cellH))
	up := out && d.pos.Y < pad
	atEnd := (up && tv.scroll >= tv.snap.HistoryLines) || (!up && tv.scroll <= 0)
	if !tv.sel.dragging || !tv.sel.moved || !out || atEnd || tv.snap.AltScreen {
		d.at, d.rem = time.Time{}, 0
		return false
	}
	speed := autoScrollSpeed(max(over, -over), tv.cellH)
	if !d.at.IsZero() {
		step := speed * float32(min(gtx.Now.Sub(d.at), autoScrollStep).Seconds())
		if up {
			step = -step
		}
		d.rem += step
	}
	d.at = gtx.Now
	lines := int(d.rem)
	d.rem -= float32(lines)
	old := tv.scroll
	if lines != 0 {
		tv.setScroll(tv.scroll - lines)
	}
	wait := time.Duration((1 - max(d.rem, -d.rem)) / speed * float32(time.Second))
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(wait)})
	return tv.scroll != old
}
