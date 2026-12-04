package ui

import (
	"image"
	"image/color"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// dropdown is a minimal select field: a button that opens a floating list.
type dropdown struct {
	items    []string
	current  int // -1 = none
	open     bool
	toggle   widget.Clickable
	scrim    widget.Clickable
	menuBg   widget.Clickable // absorbs clicks on the menu's padding
	options  []widget.Clickable
	list     widget.List
	picked   int
	hasPick  bool
	initDone bool
}

// selected reports an item chosen since the last call.
func (d *dropdown) selected(gtx layout.Context) (int, bool) {
	d.update(gtx)
	if d.hasPick {
		d.hasPick = false
		return d.picked, true
	}
	return 0, false
}

func (d *dropdown) update(gtx layout.Context) {
	if !d.initDone {
		d.initDone = true
		d.current = -1
		d.list.Axis = layout.Vertical
	}
	if d.toggle.Clicked(gtx) {
		d.open = !d.open
	}
	if d.scrim.Clicked(gtx) {
		d.open = false
	}
	for i := range d.options {
		if d.options[i].Clicked(gtx) {
			d.current, d.picked, d.hasPick = i, i, true
			d.open = false
		}
	}
	for {
		ev, ok := gtx.Event(key.Filter{Focus: &d.toggle, Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			d.open = false
		}
	}
}

func (d *dropdown) layout(gtx layout.Context, th *material.Theme, placeholder string) layout.Dimensions {
	d.update(gtx)
	if len(d.options) != len(d.items) {
		d.options = make([]widget.Clickable, len(d.items))
	}
	if d.current >= len(d.items) {
		d.current = -1
	}

	dims := d.toggle.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		pointer.CursorPointer.Add(gtx.Ops)
		border := colBorder
		if d.open || gtx.Focused(&d.toggle) {
			border = colAccent
		}
		bg := colSurface2
		if d.toggle.Hovered() {
			bg = colSurface3
		}
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return surface(gtx, bg, border, 10, layout.Inset{Top: 11, Bottom: 11, Left: 12, Right: 12},
			func(gtx layout.Context) layout.Dimensions {
				txt, c := placeholder, withAlpha(colMuted, 0xc0)
				if d.current >= 0 {
					txt, c = d.items[d.current], colText
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						l := monoLabel(th, 14, c, txt)
						l.MaxLines = 1
						l.Truncator = "…"
						return l.Layout(gtx)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						arrow := "▾"
						if d.open {
							arrow = "▴"
						}
						return label(th, 14, colMuted, arrow).Layout(gtx)
					}),
				)
			})
	})

	if d.open && len(d.items) > 0 {
		// Float the menu above everything else, below the field.
		width := dims.Size.X
		m := op.Record(gtx.Ops)
		off := op.Offset(image.Pt(0, dims.Size.Y+gtx.Dp(6))).Push(gtx.Ops)
		mgtx := gtx
		mgtx.Constraints = layout.Exact(image.Pt(width, 0))
		mgtx.Constraints.Max.Y = gtx.Dp(260)
		mm := op.Record(gtx.Ops)
		md := layout.UniformInset(6).Layout(mgtx, func(gtx layout.Context) layout.Dimensions {
			return material.List(th, &d.list).Layout(gtx, len(d.items), func(gtx layout.Context, i int) layout.Dimensions {
				return d.options[i].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					pointer.CursorPointer.Add(gtx.Ops)
					bg := colSurface2
					if d.options[i].Hovered() || i == d.current {
						bg = colSurface3
					}
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return surface(gtx, bg, withAlpha(colBorder, 0), 8, layout.Inset{Top: 9, Bottom: 9, Left: 10, Right: 10},
						monoLabel(th, 14, colText, d.items[i]).Layout)
				})
			})
		})
		menu := mm.Stop()
		shadow(gtx, md.Size, 12)
		fillRRect(gtx, md.Size, 12, colSurface2)
		strokeRRect(gtx, md.Size, 12, 1, colBorder)
		d.menuBg.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: md.Size}
		})
		menu.Add(gtx.Ops)
		off.Pop()
		op.Defer(gtx.Ops, m.Stop())
	}
	return dims
}

// layoutScrim covers the whole window with an invisible click catcher that
// closes the menu. Call it after the rest of the screen and before the
// deferred menu is drawn, i.e. at window level.
func (d *dropdown) layoutScrim(gtx layout.Context) {
	if !d.open {
		return
	}
	d.scrim.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})
}

// paintBg fills the whole constraint area.
func paintBg(gtx layout.Context, c color.NRGBA) {
	paint.FillShape(gtx.Ops, c, clip.Rect{Max: gtx.Constraints.Max}.Op())
}
