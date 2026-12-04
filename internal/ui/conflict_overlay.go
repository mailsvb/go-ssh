package ui

import (
	"context"
	"image"
	"strconv"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

type conflictChoice int

const (
	conflictSkip conflictChoice = iota
	conflictReplace
	conflictKeepBoth
)

// conflictReq asks what to do with a transfer whose target exists.
type conflictReq struct {
	name   string
	where  string // target folder
	upload bool
	isDir  bool // the existing item is a folder: it cannot be replaced
	more   int  // further files of the same batch still to come
	ctx    context.Context
	reply  func(choice conflictChoice, all bool) // called on the UI goroutine
}

// conflictOverlay is the modal for one conflictReq.
type conflictOverlay struct {
	req                 *conflictReq
	replace, keep, skip widget.Clickable
	block               widget.Clickable
	all                 widget.Bool
	answered            bool
}

// askConflict queues a question; requests are shown one at a time.
func (a *App) askConflict(r *conflictReq) {
	a.conflicts = append(a.conflicts, &conflictOverlay{req: r})
	a.w.Invalidate()
}

// layoutConflicts shows the first open question, dropping those whose
// transfer was cancelled meanwhile.
func (a *App) layoutConflicts(gtx layout.Context) {
	for len(a.conflicts) > 0 && a.conflicts[0].req.ctx.Err() != nil {
		a.conflicts = a.conflicts[1:]
	}
	if len(a.conflicts) == 0 {
		return
	}
	o := a.conflicts[0]
	if choice, done := o.layout(gtx, a.th); done {
		o.req.reply(choice, o.all.Value && o.req.more > 0)
		a.conflicts = a.conflicts[1:]
		if tv := a.current(); tv != nil {
			tv.focusTries = 0
		}
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (o *conflictOverlay) layout(gtx layout.Context, th *material.Theme) (conflictChoice, bool) {
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape}, key.Filter{Name: key.NameReturn})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			if e.Name == key.NameEscape {
				return conflictSkip, true
			}
			if o.req.isDir {
				return conflictKeepBoth, true
			}
			return conflictReplace, true
		}
	}
	switch {
	case o.skip.Clicked(gtx):
		return conflictSkip, true
	case o.keep.Clicked(gtx):
		return conflictKeepBoth, true
	case !o.req.isDir && o.replace.Clicked(gtx):
		return conflictReplace, true
	}
	gtx.Execute(key.FocusCmd{Tag: o})

	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, colScrim, clip.Rect{Max: size}.Op())
	o.block.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: size} })
	area := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, o)
	area.Pop()

	layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		w := max(min(gtx.Dp(460), size.X-gtx.Dp(32)), 1)
		gtx.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, size.Y)}
		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(24).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return o.content(gtx, th)
		})
		call := m.Stop()
		shadow(gtx, dims.Size, 16)
		fillRRect(gtx, dims.Size, 16, colSurface)
		strokeRRect(gtx, dims.Size, 16, 1, colBorder)
		call.Add(gtx.Ops)
		return dims
	})
	return 0, false
}

func (o *conflictOverlay) content(gtx layout.Context, th *material.Theme) layout.Dimensions {
	r := o.req
	what := "A file"
	if r.isDir {
		what = "A folder"
	}
	place := "on the server"
	if !r.upload {
		place = "on this computer"
	}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(th, 17, colText, what+" with this name already exists")
			l.Font.Weight = font.SemiBold
			return l.Layout(gtx)
		}),
		vspace(12),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return surface(gtx, colSurface2, colBorder, 8, layout.UniformInset(10), func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						l := monoLabel(th, 13, colText, printable(r.name))
						l.WrapPolicy = text.WrapGraphemes
						return l.Layout(gtx)
					}),
					vspace(4),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						l := label(th, 12, colMuted, "in "+printable(r.where)+" "+place)
						l.WrapPolicy = text.WrapGraphemes
						return l.Layout(gtx)
					}),
				)
			})
		}),
	}
	if r.isDir {
		children = append(children, vspace(10),
			layout.Rigid(label(th, 12, colMuted, "A folder cannot be replaced by a file.").Layout))
	}
	if r.more > 0 {
		n := strconv.Itoa(r.more)
		txt := "Do this for the next " + n + " conflicts too"
		if r.more == 1 {
			txt = "Do this for the next conflict too"
		}
		children = append(children, vspace(14), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			cb := material.CheckBox(th, &o.all, txt)
			cb.Color, cb.IconColor, cb.TextSize = colText, colAccent, 13
			return cb.Layout(gtx)
		}))
	}
	children = append(children, vspace(20), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		btns := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &o.skip, btnGhost, "Skip")
			}),
			hspace(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				kind := btnGhost
				if r.isDir {
					kind = btnPrimary
				}
				return button(gtx, th, &o.keep, kind, "Keep both")
			}),
		}
		if !r.isDir {
			btns = append(btns, hspace(8), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &o.replace, btnPrimary, "Replace")
			}))
		}
		return layout.Flex{Spacing: layout.SpaceStart}.Layout(gtx,
			append([]layout.FlexChild{layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(gtx.Constraints.Min.X, 0)}
			})}, btns...)...)
	}))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}
