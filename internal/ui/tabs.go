package ui

import (
	"image"
	"image/color"
	"slices"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"go-ssh/internal/config"
	"go-ssh/internal/osicon"
)

const (
	tabBarH     = unit.Dp(36)
	tabMaxW     = unit.Dp(220)
	tabMinW     = unit.Dp(72)
	tabCloseS   = unit.Dp(18)
	tabIconS    = unit.Dp(14)
	tabIconGap  = unit.Dp(7)
	noticeFor   = 6 * time.Second
	defaultPort = 22
)

// tabBar holds the window-level state of the tab bar; the per-tab buttons
// live on each terminalView.
type tabBar struct {
	add         widget.Clickable
	notice      string
	noticeErr   bool
	noticeUntil time.Time
}

// notify shows msg on the right of the tab bar for a few seconds.
func (t *tabBar) notify(msg string, isErr bool) {
	t.notice, t.noticeErr, t.noticeUntil = msg, isErr, time.Now().Add(noticeFor)
}

// tabLabel is the text of a tab: user@host, with the port only when it is
// not the default.
func tabLabel(user, host string, port int) string {
	if port == defaultPort {
		return user + "@" + host
	}
	return user + "@" + config.Address(host, port)
}

// nextActive returns the tab to show after tab removed was closed, given the
// shown tab active (-1: connect screen) and the number of tabs left.
func nextActive(active, removed, remaining int) int {
	switch {
	case remaining == 0, active < 0:
		return -1
	case removed < active:
		return active - 1
	case removed == active:
		return min(max(removed-1, 0), remaining-1)
	default:
		return active
	}
}

// layoutTabs handles the tab bar's clicks and draws it.
func (a *App) layoutTabs(gtx layout.Context) layout.Dimensions {
	for _, tv := range slices.Clone(a.sessions) {
		if tv.tabClose.Clicked(gtx) {
			a.closeSession(tv)
			continue
		}
		if tv.tabBtn.Clicked(gtx) {
			if i := slices.Index(a.sessions, tv); i >= 0 && i != a.active {
				a.activate(i)
			}
		}
	}
	if a.tabs.add.Clicked(gtx) && a.active != -1 {
		a.openNewTab()
	}
	if len(a.sessions) == 0 {
		// The last tab was just closed; the next frame shows the connect screen.
		return layout.Dimensions{}
	}

	h := gtx.Dp(tabBarH)
	width := gtx.Constraints.Max.X
	gtx.Constraints = layout.Exact(image.Pt(width, h))
	paint.FillShape(gtx.Ops, colSurface, clip.Rect{Max: image.Pt(width, h)}.Op())

	n := len(a.sessions)
	tabW := min(gtx.Dp(tabMaxW), max(gtx.Dp(tabMinW), (width-h)/n))

	children := make([]layout.FlexChild, 0, n+2)
	for i, tv := range a.sessions {
		a.tabMenuPress(gtx, tv, i*tabW)
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Exact(image.Pt(tabW, h))
			return a.layoutTab(gtx, tv, i == a.active)
		}))
	}
	children = append(children,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Exact(image.Pt(h, h))
			return a.layoutAddTab(gtx)
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			if mobile { // no room next to the tabs: a toast shows it
				return layout.Dimensions{Size: gtx.Constraints.Min}
			}
			return a.layoutNotice(gtx)
		}),
	)
	layout.Flex{}.Layout(gtx, children...)

	// Bottom border, interrupted below the shown tab so it joins its content.
	line := max(1, gtx.Dp(1))
	gapX, gapW := n*tabW, h // the "+" when the connect screen is shown
	if a.active >= 0 {
		gapX, gapW = a.active*tabW, tabW
	}
	paint.FillShape(gtx.Ops, colBorder, clip.Rect{Min: image.Pt(0, h-line), Max: image.Pt(gapX, h)}.Op())
	paint.FillShape(gtx.Ops, colBorder, clip.Rect{Min: image.Pt(gapX+gapW, h-line), Max: image.Pt(width, h)}.Op())
	return layout.Dimensions{Size: image.Pt(width, h)}
}

// tabFill paints the background, accent line and separator of a tab-shaped
// box of size sz.
func tabFill(gtx layout.Context, sz image.Point, active, hovered bool) {
	switch {
	case active:
		paint.FillShape(gtx.Ops, colBg, clip.Rect{Max: sz}.Op())
		paint.FillShape(gtx.Ops, colAccent, clip.Rect{Max: image.Pt(sz.X, gtx.Dp(2))}.Op())
	case hovered:
		paint.FillShape(gtx.Ops, colSurface2, clip.Rect{Max: sz}.Op())
	}
	line := max(1, gtx.Dp(1))
	paint.FillShape(gtx.Ops, colBorder, clip.Rect{Min: image.Pt(sz.X-line, 0), Max: sz}.Op())
}

func (a *App) layoutTab(gtx layout.Context, tv *terminalView, active bool) layout.Dimensions {
	sz := gtx.Constraints.Max
	hovered := tv.tabBtn.Hovered() || tv.tabClose.Hovered()
	closeS := gtx.Dp(tabCloseS)
	pad := gtx.Dp(12)

	// Right-clicks anywhere on the tab, its close button included, open the
	// context menu; the buttons inside only take the primary button.
	defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &tv.tabMenuTag)

	tv.tabBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		tabFill(gtx, sz, active, hovered)
		pointer.CursorPointer.Add(gtx.Ops)
		fg := colMuted
		if active || hovered {
			fg = colText
		}
		textX := pad
		if tv.os != "" || tv.serial != nil || tv.link.state != linkUp {
			s := gtx.Dp(tabIconS)
			off := op.Offset(image.Pt(pad, (sz.Y-s)/2)).Push(gtx.Ops)
			switch tv.link.state {
			case linkUp:
				if tv.serial != nil {
					serialIcon(gtx, s, fg)
				} else {
					osicon.Draw(gtx, tv.os, s, fg)
				}
			case linkDialing:
				spinner(gtx, s, colAccent)
			case linkWaiting:
				plugIcon(gtx, s, colAccent) // a spinner would redraw all night
			case linkStopped:
				plugIcon(gtx, s, colDanger)
			}
			off.Pop()
			textX += s + gtx.Dp(tabIconGap)
		}
		// Leave room for the close button on the right.
		textW := max(0, sz.X-textX-pad-closeS-gtx.Dp(4))
		l := label(a.th, 13, fg, tv.tabText)
		l.MaxLines = 1
		l.Truncator = "…"
		m := op.Record(gtx.Ops)
		lgtx := gtx
		lgtx.Constraints = layout.Constraints{Max: image.Pt(textW, sz.Y)}
		dims := l.Layout(lgtx)
		call := m.Stop()
		off := op.Offset(image.Pt(textX, (sz.Y-dims.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		off.Pop()
		return layout.Dimensions{Size: sz}
	})

	// The close button sits on top of the tab, so it gets its own clicks.
	off := op.Offset(image.Pt(sz.X-pad-closeS+gtx.Dp(4), (sz.Y-closeS)/2)).Push(gtx.Ops)
	cgtx := gtx
	cgtx.Constraints = layout.Exact(image.Pt(closeS, closeS))
	tv.tabClose.Layout(cgtx, func(gtx layout.Context) layout.Dimensions {
		box := image.Pt(closeS, closeS)
		if active || hovered {
			fg := colMuted
			if tv.tabClose.Hovered() {
				fillRRect(gtx, box, 4, colSurface3)
				fg = colText
			}
			pointer.CursorPointer.Add(gtx.Ops)
			s := gtx.Dp(10)
			ioff := op.Offset(image.Pt((closeS-s)/2, (closeS-s)/2)).Push(gtx.Ops)
			closeIcon(gtx, s, fg)
			ioff.Pop()
		}
		return layout.Dimensions{Size: box}
	})
	off.Pop()
	return layout.Dimensions{Size: sz}
}

// layoutAddTab draws the "+" that opens the connect screen; it looks like
// the shown tab while the connect screen is shown.
func (a *App) layoutAddTab(gtx layout.Context) layout.Dimensions {
	sz := gtx.Constraints.Max
	active := a.active == -1
	return a.tabs.add.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		hovered := a.tabs.add.Hovered()
		tabFill(gtx, sz, active, hovered)
		pointer.CursorPointer.Add(gtx.Ops)
		fg := colMuted
		if active {
			fg = colAccent
		} else if hovered {
			fg = colText
		}
		s := gtx.Dp(14)
		off := op.Offset(image.Pt((sz.X-s)/2, (sz.Y-s)/2)).Push(gtx.Ops)
		plusIcon(gtx, s, fg)
		off.Pop()
		return layout.Dimensions{Size: sz}
	})
}

// liveNotice returns the session message to show and its colour, or ""
// once it has expired.
func (a *App) liveNotice(gtx layout.Context) (string, color.NRGBA) {
	t := &a.tabs
	if t.notice == "" {
		return "", colMuted
	}
	if !gtx.Now.Before(t.noticeUntil) {
		t.notice = ""
		return "", colMuted
	}
	gtx.Execute(op.InvalidateCmd{At: t.noticeUntil})
	if t.noticeErr {
		return t.notice, colDanger
	}
	return t.notice, colMuted
}

// layoutToast shows the session message on phones, below the tab bar at
// top, across the width. It takes no input, so taps reach what is below.
func (a *App) layoutToast(gtx layout.Context, top int) {
	msg, c := a.liveNotice(gtx)
	if msg == "" {
		return
	}
	if c == colMuted {
		c = colText
	}
	m := gtx.Dp(8)
	off := op.Offset(image.Pt(m, top+m)).Push(gtx.Ops)
	tgtx := gtx
	tgtx.Constraints = layout.Constraints{Max: image.Pt(max(0, gtx.Constraints.Max.X-2*m), gtx.Constraints.Max.Y)}
	rec := op.Record(gtx.Ops)
	dims := layout.Inset{Top: 8, Bottom: 8, Left: 12, Right: 12}.Layout(tgtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		l := label(a.th, 13, c, msg)
		l.MaxLines = 3
		l.Truncator = "…"
		return l.Layout(gtx)
	})
	body := rec.Stop()
	shadow(gtx, dims.Size, 10)
	fillRRect(gtx, dims.Size, 10, colSurface2)
	strokeRRect(gtx, dims.Size, 10, 1, colBorder)
	body.Add(gtx.Ops)
	off.Pop()
}

// layoutNotice shows the latest session message right-aligned until it
// expires.
func (a *App) layoutNotice(gtx layout.Context) layout.Dimensions {
	msg, c := a.liveNotice(gtx)
	if msg == "" {
		return layout.Dimensions{Size: gtx.Constraints.Min}
	}
	return layout.Inset{Left: 12, Right: 14}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.E.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			l := label(a.th, 12, c, msg)
			l.MaxLines = 1
			l.Truncator = "…"
			return l.Layout(gtx)
		})
	})
}
