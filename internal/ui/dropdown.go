package ui

import (
	"image"
	"image/color"
	"slices"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/osicon"
)

// vendorIconS and vendorIconGap are the size of the icons in front of the
// items and their distance to the text.
const (
	vendorIconS   = unit.Dp(16)
	vendorIconGap = unit.Dp(9)
)

// dropdown is a minimal select field: a button that opens a floating list.
// With deletable set, every item has a delete button, which asks before
// the item is reported by deleted.
type dropdown struct {
	items []string
	// icons are the OS vendors whose icons stand in front of the items, by
	// index. An item without one leaves the space free, so the names line
	// up, unless no item has one.
	icons     []string
	current   int // -1 = none
	open      bool
	toggle    widget.Clickable
	scrim     widget.Clickable
	menuBg    widget.Clickable // absorbs clicks on the menu's padding
	options   []widget.Clickable
	list      widget.List
	picked    int
	hasPick   bool
	initDone  bool
	deletable bool
	dels      []widget.Clickable
	// confirm is the item asking "Delete?", -1 for none.
	confirm   int
	yes, no   widget.Clickable
	delIdx    int
	hasDelete bool
}

// deleted reports an item whose deletion was confirmed since the last call.
func (d *dropdown) deleted(gtx layout.Context) (int, bool) {
	d.update(gtx)
	if d.hasDelete {
		d.hasDelete = false
		return d.delIdx, true
	}
	return 0, false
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
		d.confirm = -1
		d.list.Axis = layout.Vertical
	}
	if d.toggle.Clicked(gtx) {
		d.open = !d.open
		d.confirm = -1
	}
	if d.scrim.Clicked(gtx) {
		d.open = false
		d.confirm = -1
	}
	for i := range d.options {
		if d.options[i].Clicked(gtx) {
			d.current, d.picked, d.hasPick = i, i, true
			d.open = false
			d.confirm = -1
		}
	}
	for i := range d.dels {
		if d.dels[i].Clicked(gtx) {
			d.confirm = i
		}
	}
	if d.no.Clicked(gtx) {
		d.confirm = -1
	}
	if d.yes.Clicked(gtx) && d.confirm >= 0 && d.confirm < len(d.items) {
		i := d.confirm
		d.delIdx, d.hasDelete = i, true
		d.confirm = -1
		switch {
		case d.current == i:
			d.current = -1
		case d.current > i:
			d.current--
		}
		if len(d.items) <= 1 {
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
		d.dels = make([]widget.Clickable, len(d.items))
		d.confirm = -1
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
		return fieldBox(gtx, bg, border, 12,
			func(gtx layout.Context) layout.Dimensions {
				txt, c := placeholder, withAlpha(colMuted, 0xc0)
				if d.current >= 0 {
					txt, c = d.items[d.current], colText
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if d.vendor(d.current) == "" {
							return layout.Dimensions{}
						}
						return d.layoutIcon(gtx, d.current)
					}),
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
				return d.layoutItem(gtx, th, i)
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

// vendor returns the vendor whose icon item i has, or "".
func (d *dropdown) vendor(i int) string {
	if i < 0 || i >= len(d.icons) {
		return ""
	}
	return d.icons[i]
}

// layoutIcon draws the icon of item i and the gap after it. It takes no
// room if no item has an icon.
func (d *dropdown) layoutIcon(gtx layout.Context, i int) layout.Dimensions {
	if !slices.ContainsFunc(d.icons, func(v string) bool { return v != "" }) {
		return layout.Dimensions{}
	}
	s := gtx.Dp(vendorIconS)
	osicon.Draw(gtx, d.vendor(i), s, colText)
	return layout.Dimensions{Size: image.Pt(s+gtx.Dp(vendorIconGap), s)}
}

// layoutItem draws one row of the open menu: the item, and its delete
// button or the question whether to delete it.
func (d *dropdown) layoutItem(gtx layout.Context, th *material.Theme, i int) layout.Dimensions {
	if d.confirm == i {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return surface(gtx, colDangerBg, withAlpha(colDanger, 0x50), 8, layout.Inset{Top: 4, Bottom: 4, Left: 10, Right: 4},
			func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						l := label(th, 13, colDanger, "Delete "+d.items[i]+"?")
						l.MaxLines = 1
						l.Truncator = "…"
						return l.Layout(gtx)
					}),
					hspace(6),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return smallButton(gtx, th, &d.yes, btnDanger, "Delete")
					}),
					hspace(4),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return smallButton(gtx, th, &d.no, btnGhost, "Keep")
					}),
				)
			})
	}
	bg := colSurface2
	if d.options[i].Hovered() || i == d.current {
		bg = colSurface3
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return surface(gtx, bg, withAlpha(colBorder, 0), 8, layout.Inset{},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return d.options[i].Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						pointer.CursorPointer.Add(gtx.Ops)
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						l := monoLabel(th, 14, colText, d.items[i])
						l.MaxLines = 1
						l.Truncator = "…"
						return layout.Inset{Top: 8, Bottom: 8, Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
								layout.Rigid(func(gtx layout.Context) layout.Dimensions { return d.layoutIcon(gtx, i) }),
								layout.Flexed(1, l.Layout),
							)
						})
					})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if !d.deletable {
						return layout.Dimensions{}
					}
					return layout.Inset{Right: 4}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return iconButton(gtx, &d.dels[i], trashIcon)
					})
				}),
			)
		})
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
