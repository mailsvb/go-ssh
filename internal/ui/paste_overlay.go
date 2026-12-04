package ui

import (
	"fmt"
	"image"
	"runtime"
	"strings"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"
)

var iconPaste, _ = widget.NewIcon(icons.ContentContentPaste)

// pasteOverlay lets the user review and edit a multi-line paste before it
// is sent to the shell.
type pasteOverlay struct {
	codeEditor
	send     widget.Clickable
	cancel   widget.Clickable
	block    widget.Clickable
	focusSet bool
}

func newPasteOverlay(text string) *pasteOverlay {
	o := &pasteOverlay{}
	o.editor.SingleLine = false
	o.editor.Submit = false
	o.editor.SetText(reviewText(text))
	return o
}

// reviewText normalises line breaks to "\n" and drops trailing ones.
func reviewText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimRight(s, "\n")
}

// lineCount counts the lines that will be sent.
func lineCount(s string) int {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// widestLine returns the width of the longest line in monospace cells.
// Tabs count as 8 cells and East Asian wide runes as 2; overestimating only
// adds a little scroll room.
func widestLine(s string) int {
	widest, cur := 0, 0
	for _, r := range s {
		switch {
		case r == '\n':
			widest, cur = max(widest, cur), 0
		case r == '\t':
			cur += 8
		case r >= 0x1100:
			cur += 2
		default:
			cur++
		}
	}
	return max(widest, cur)
}

// layout draws the overlay over the whole area. When the user decides, it
// returns done; send then says whether the (possibly edited) text should be
// sent.
func (o *pasteOverlay) layout(gtx layout.Context, th *material.Theme, target string) (text string, send, done bool) {
	for {
		ev, ok := gtx.Event(
			key.Filter{Name: key.NameEscape},
			key.Filter{Name: key.NameReturn, Required: key.ModShortcut},
			key.Filter{Name: key.NameEnter, Required: key.ModShortcut},
		)
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		if e.Name == key.NameEscape {
			return "", false, true
		}
		return o.editor.Text(), true, true
	}
	if o.cancel.Clicked(gtx) {
		return "", false, true
	}
	if o.send.Clicked(gtx) {
		return o.editor.Text(), true, true
	}
	if !o.focusSet {
		o.focusSet = true
		gtx.Execute(key.FocusCmd{Tag: &o.editor})
	}

	size := gtx.Constraints.Max
	// Scrim that swallows clicks to the terminal below.
	paint.FillShape(gtx.Ops, colScrim, clip.Rect{Max: size}.Op())
	o.block.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: size}
	})

	layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		// Take most of the window: a small margin all around, capped on
		// very large screens.
		margin := gtx.Dp(32)
		width := max(min(gtx.Dp(1400), size.X-2*margin), 1)
		height := max(min(gtx.Dp(1000), size.Y-2*margin), 1)
		gtx.Constraints = layout.Exact(image.Pt(width, height))
		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(28).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return o.content(gtx, th, target)
		})
		call := m.Stop()
		shadow(gtx, dims.Size, 20)
		fillRRect(gtx, dims.Size, 20, colSurface)
		strokeRRect(gtx, dims.Size, 20, 1, colBorder)
		call.Add(gtx.Ops)
		return dims
	})
	return "", false, false
}

func (o *pasteOverlay) content(gtx layout.Context, th *material.Theme, target string) layout.Dimensions {
	txt := o.editor.Text()
	n := lineCount(txt)
	lines := fmt.Sprintf("%d lines", n)
	if n == 1 {
		lines = "1 line"
	}
	shortcut := "Ctrl+↵"
	if runtime.GOOS == "darwin" {
		shortcut = "⌘↵"
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return badgeIcon(gtx, iconPaste, colAccent)
				}),
				hspace(16),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							l := label(th, 22, colText, "Review paste")
							l.Font.Weight = font.Bold
							return l.Layout(gtx)
						}),
						vspace(2),
						layout.Rigid(monoLabel(th, 14, colMuted, target).Layout),
					)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return chip(gtx, th, lines, colAccent)
				}),
			)
		}),
		vspace(16),
		layout.Rigid(label(th, 14, colMuted,
			"These lines will be sent to the shell and run one after another. Edit them if needed.").Layout),
		vspace(18),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			border := colBorder
			if gtx.Focused(&o.editor) {
				border = colAccent
			}
			gtx.Constraints.Min = gtx.Constraints.Max
			return surface(gtx, colBg, border, 12, layout.Inset{Top: 12, Bottom: 6, Left: 12, Right: 12},
				func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min = gtx.Constraints.Max
					return o.codeEditor.layout(gtx, th, txt, "Nothing to send")
				})
		}),
		vspace(22),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(label(th, 13, colMuted, shortcut+" send  ·  Esc cancel").Layout),
				layout.Flexed(1, layout.Spacer{}.Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return button(gtx, th, &o.cancel, btnGhost, "Cancel")
				}),
				hspace(10),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if n == 0 {
						gtx = gtx.Disabled()
					}
					return button(gtx, th, &o.send, btnPrimary, "Send")
				}),
			)
		}),
	)
}
