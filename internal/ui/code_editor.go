package ui

import (
	"image"
	"math"
	"strings"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

const codeFontSize = unit.Sp(14)

// codeEditor is a multi-line monospace editor that does not wrap lines.
// Gio's multi-line editor always wraps at its width, so it is laid out as
// wide as the longest line and shifted by xoff inside a clipped viewport.
type codeEditor struct {
	editor widget.Editor

	xoff       int
	xscroll    struct{} // tag for horizontal wheel / trackpad scrolling
	hbar       widget.Scrollbar
	advScale   float32 // PxPerSp the advance was measured at
	adv        float32 // advance of one monospace cell in pixels
	caretLine  int
	caretCol   int
	caretKnown bool
}

// measure caches the advance of one monospace cell at the editor's size.
func (o *codeEditor) measure(gtx layout.Context, th *material.Theme) {
	if o.advScale == gtx.Metric.PxPerSp && o.adv > 0 {
		return
	}
	o.advScale = gtx.Metric.PxPerSp
	m := op.Record(gtx.Ops)
	mgtx := gtx
	mgtx.Constraints = layout.Constraints{Max: image.Pt(1<<20, 1<<20)}
	const n = 100
	dims := widget.Label{MaxLines: 1}.Layout(mgtx, th.Shaper, monoFont, codeFontSize, strings.Repeat("M", n), op.CallOp{})
	m.Stop()
	o.adv = max(float32(dims.Size.X)/n, 1)
}

// layout lays out the editor without wrapping: as wide as its longest
// line, clipped to the available width and scrolled horizontally with the
// trackpad / Shift+wheel, the scrollbar below it, or by following the caret.
// txt is the editor's current text; hint shows when it is empty.
func (o *codeEditor) layout(gtx layout.Context, th *material.Theme, txt, hint string) layout.Dimensions {
	o.measure(gtx, th)
	size := gtx.Constraints.Max
	bar := material.Scrollbar(th, &o.hbar)
	bar.Indicator.Color = withAlpha(colMuted, 0x90)
	bar.Indicator.HoverColor = withAlpha(colText, 0xc0)
	barH := gtx.Dp(bar.Width()) + gtx.Dp(4)

	viewW := max(size.X, 1)
	viewH := max(size.Y-barH, 1)
	contentW := max(viewW, int(float32(widestLine(txt)+2)*o.adv))
	maxOff := contentW - viewW

	// Horizontal wheel / trackpad scrolling.
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target:  &o.xscroll,
			Kinds:   pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -o.xoff, Max: maxOff - o.xoff},
		})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			o.xoff += int(math.Round(float64(e.Scroll.X)))
		}
	}
	o.xoff = min(max(o.xoff, 0), maxOff)

	// Viewport: clip, register the horizontal scroll handler, then the
	// editor shifted left by xoff. The editor's own area is nested inside,
	// so it takes vertical scrolling and leaves horizontal to us.
	vp := clip.Rect{Max: image.Pt(viewW, viewH)}.Push(gtx.Ops)
	event.Op(gtx.Ops, &o.xscroll)
	off := op.Offset(image.Pt(-o.xoff, 0)).Push(gtx.Ops)
	egtx := gtx
	egtx.Constraints = layout.Exact(image.Pt(contentW, viewH))
	e := material.Editor(th, &o.editor, hint)
	e.Font = monoFont
	e.TextSize = codeFontSize
	e.Color = colText
	e.HintColor = withAlpha(colMuted, 0x90)
	e.SelectionColor = withAlpha(colAccent, 0x60)
	e.Layout(egtx)
	off.Pop()
	vp.Pop()

	// Keep the caret in view when it moved (typing, arrows, selecting).
	line, col := o.editor.CaretPos()
	if !o.caretKnown || line != o.caretLine || col != o.caretCol {
		o.caretKnown, o.caretLine, o.caretCol = true, line, col
		cx := int(o.editor.CaretCoords().X)
		pad := int(2 * o.adv)
		want := o.xoff
		if cx < o.xoff+pad {
			want = cx - pad
		} else if cx > o.xoff+viewW-pad {
			want = cx - viewW + pad
		}
		want = min(max(want, 0), maxOff)
		if want != o.xoff {
			o.xoff = want
			gtx.Execute(op.InvalidateCmd{})
		}
	}

	// Scrollbar under the viewport, only drawn when there is overflow.
	if maxOff > 0 {
		start := float32(o.xoff) / float32(contentW)
		end := float32(o.xoff+viewW) / float32(contentW)
		boff := op.Offset(image.Pt(0, viewH+gtx.Dp(4))).Push(gtx.Ops)
		bgtx := gtx
		bgtx.Constraints = layout.Exact(image.Pt(viewW, gtx.Dp(bar.Width())))
		bar.Layout(bgtx, layout.Horizontal, start, end)
		boff.Pop()
		// Drags and clicks on the bar, as a fraction of the content width;
		// applied on the next frame.
		if d := o.hbar.ScrollDistance(); d != 0 {
			o.xoff = min(max(o.xoff+int(math.Round(float64(d*float32(contentW)))), 0), maxOff)
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	return layout.Dimensions{Size: size}
}
