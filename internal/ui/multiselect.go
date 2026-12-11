package ui

import (
	"fmt"
	"strings"

	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// msItem is one entry of a multiSelect: a name with an optional tag, ticked
// through value. danger marks the item (and its tag) as risky.
type msItem struct {
	name, tag string
	danger    bool
	value     *widget.Bool
}

// multiSelect is a select field for several items: a field that sums up
// the ticked items and opens in place into a list of checkboxes. The list
// is part of the layout, so it pushes what follows down rather than
// floating over it, and is never cut off at the window's edge.
type multiSelect struct {
	open   bool
	toggle widget.Clickable
}

// update handles the field's clicks and Escape. It reports whether the
// field was clicked, so a form can close its other lists.
func (m *multiSelect) update(gtx layout.Context) bool {
	clicked := false
	for m.toggle.Clicked(gtx) {
		m.open = !m.open
		clicked = true
		if m.open {
			// A click does not focus the field; do so, for Escape.
			gtx.Execute(key.FocusCmd{Tag: &m.toggle})
		}
	}
	for {
		ev, ok := gtx.Event(key.Filter{Focus: &m.toggle, Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			m.open = false
		}
	}
	return clicked
}

// msSummary is the field's text: the ticked names and how many of the
// items they are, and whether a ticked item is marked danger.
func msSummary(items []msItem) (names string, count string, danger bool) {
	var on []string
	for _, it := range items {
		if it.value.Value {
			on = append(on, it.name)
			danger = danger || it.danger
		}
	}
	return strings.Join(on, ", "), fmt.Sprintf("%d of %d", len(on), len(items)), danger
}

func (m *multiSelect) layout(gtx layout.Context, th *material.Theme, items []msItem) layout.Dimensions {
	names, count, danger := msSummary(items)
	field := func(gtx layout.Context) layout.Dimensions {
		return m.toggle.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			border := colBorder
			if m.open || gtx.Focused(&m.toggle) {
				border = colAccent
			}
			if names == "" {
				border = withAlpha(colDanger, 0x80)
			}
			bg := colSurface2
			if m.toggle.Hovered() {
				bg = colSurface3
			}
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return surface(gtx, bg, border, 10, layout.Inset{Top: 11, Bottom: 11, Left: 12, Right: 12},
				func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							l := monoLabel(th, 13, colText, names)
							if names == "" {
								l = label(th, 13, colDanger, "None selected")
							}
							l.MaxLines = 1
							l.Truncator = "…"
							return l.Layout(gtx)
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							if !danger {
								return layout.Dimensions{}
							}
							return layout.Inset{Left: 8}.Layout(gtx, label(th, 11, colDanger, "legacy").Layout)
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Left: 8, Right: 8}.Layout(gtx, label(th, 11, colMuted, count).Layout)
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							arrow := "▾"
							if m.open {
								arrow = "▴"
							}
							return label(th, 14, colMuted, arrow).Layout(gtx)
						}),
					)
				})
		})
	}
	if !m.open {
		return field(gtx)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(field),
		vspace(4),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return surface(gtx, colSurface2, colBorder, 10, layout.UniformInset(6), func(gtx layout.Context) layout.Dimensions {
				rows := make([]layout.FlexChild, len(items))
				for i, it := range items {
					rows[i] = layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: 2, Bottom: 2, Left: 4, Right: 4}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return msRow(gtx, th, it)
						})
					})
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
			})
		}),
	)
}

// msRow is one checkbox of the open list, with the item's tag on the right.
func msRow(gtx layout.Context, th *material.Theme, it msItem) layout.Dimensions {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			cb := material.CheckBox(th, it.value, it.name)
			cb.Color, cb.IconColor, cb.TextSize = colText, colAccent, 13
			cb.Font = monoFont
			return withPointer(gtx, cb.Layout)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if it.tag == "" {
				return layout.Dimensions{}
			}
			c := colMuted
			if it.danger {
				c = colDanger
			}
			return layout.Inset{Left: 8}.Layout(gtx, label(th, 11, c, it.tag).Layout)
		}),
	)
}
