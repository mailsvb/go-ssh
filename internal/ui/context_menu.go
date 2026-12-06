package ui

import (
	"bufio"
	"errors"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"go-ssh/internal/native"
)

const tabMenuW = unit.Dp(210)

// tabAction is an entry of a tab's context menu.
type tabAction int

const (
	actSetupKey tabAction = iota
	actSettingUpKey
	actDownloadHistory
	actCloseSession
)

// tabMenuItems lists the context menu entries for a session in key state st.
// "Setup SSH login" only shows once the check found key login possible.
func tabMenuItems(st keyState) []tabAction {
	var items []tabAction
	switch st {
	case keySupported:
		items = append(items, actSetupKey)
	case keySettingUp:
		items = append(items, actSettingUpKey)
	}
	return append(items, actDownloadHistory, actCloseSession)
}

func (act tabAction) label() string {
	switch act {
	case actSetupKey:
		return "Setup SSH login"
	case actSettingUpKey:
		return "Setting up SSH login…"
	case actDownloadHistory:
		return "Download history"
	default:
		return "Close session"
	}
}

// tabMenu is the context menu of a tab, opened with a right-click on it.
type tabMenu struct {
	open   bool
	at     image.Point // window pixels
	target *terminalView
	focus  bool // take the keyboard on the next frame, for Escape
	btns   []widget.Clickable
	bg     widget.Clickable // absorbs clicks on the menu's padding
}

func (m *tabMenu) show(at image.Point, tv *terminalView) {
	*m = tabMenu{open: true, at: at, target: tv, focus: true, btns: m.btns}
}

// tabMenuPress opens the menu for a right-click or a long press on tv's
// tab, whose left edge is at x0 in window pixels.
func (a *App) tabMenuPress(gtx layout.Context, tv *terminalView, x0 int) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &tv.tabMenuTag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch {
		case e.Kind == pointer.Press && e.Buttons.Contain(pointer.ButtonSecondary):
			a.tabMenu.show(image.Pt(x0+int(e.Position.X), int(e.Position.Y)), tv)
		case e.Kind == pointer.Press && e.Source == pointer.Touch:
			tv.tabTouchAt, tv.tabTouchPos = gtx.Now, e.Position
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(longPressTime)})
		case e.Kind == pointer.Drag && e.Source == pointer.Touch:
			d := e.Position.Sub(tv.tabTouchPos)
			if slop := float32(gtx.Dp(touchSlop)); d.X*d.X+d.Y*d.Y >= slop*slop {
				tv.tabTouchAt = time.Time{}
			}
		case e.Kind == pointer.Release || e.Kind == pointer.Cancel:
			tv.tabTouchAt = time.Time{}
		}
	}
	if !tv.tabTouchAt.IsZero() && gtx.Now.Sub(tv.tabTouchAt) >= longPressTime {
		tv.tabTouchAt = time.Time{}
		a.tabMenu.show(image.Pt(x0+int(tv.tabTouchPos.X), int(tv.tabTouchPos.Y)), tv)
	}
}

// closeTabMenu closes the menu and gives the keyboard back to the terminal.
func (a *App) closeTabMenu() {
	a.tabMenu.open = false
	a.tabMenu.target = nil
	if tv := a.current(); tv != nil {
		tv.focusTries = 0
	}
	a.w.Invalidate()
}

func (a *App) runTabAction(tv *terminalView, act tabAction) {
	switch act {
	case actSetupKey:
		a.setupKeyLogin(tv)
	case actDownloadHistory:
		a.downloadHistory(tv)
	case actCloseSession:
		a.closeSession(tv)
	}
}

// layoutTabMenu draws the open context menu over the whole window. A press
// anywhere else, or Escape, closes it. Call it after the window content.
func (a *App) layoutTabMenu(gtx layout.Context) {
	m := &a.tabMenu
	if !m.open {
		return
	}
	tv := m.target
	if slices.Index(a.sessions, tv) < 0 {
		a.closeTabMenu()
		return
	}
	for {
		ev, ok := gtx.Event(
			pointer.Filter{Target: m, Kinds: pointer.Press},
			key.Filter{Focus: m, Name: key.NameEscape},
		)
		if !ok {
			break
		}
		switch e := ev.(type) {
		case pointer.Event:
			a.closeTabMenu()
		case key.Event:
			if e.State == key.Press {
				a.closeTabMenu()
			}
		}
	}
	items := tabMenuItems(tv.keyLogin)
	if len(m.btns) < len(items) {
		m.btns = make([]widget.Clickable, len(items))
	}
	for i, act := range items {
		if m.btns[i].Clicked(gtx) && act != actSettingUpKey && m.open {
			a.closeTabMenu()
			a.runTabAction(tv, act)
		}
	}
	if !m.open {
		return
	}

	// Click catcher over the whole window, below the menu.
	win := gtx.Constraints.Max
	area := clip.Rect{Max: win}.Push(gtx.Ops)
	event.Op(gtx.Ops, m)
	area.Pop()
	if m.focus {
		m.focus = false
		gtx.Execute(key.FocusCmd{Tag: m})
	}

	rec := op.Record(gtx.Ops)
	mgtx := gtx
	w := min(gtx.Dp(tabMenuW), win.X)
	mgtx.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, win.Y)}
	dims := layout.UniformInset(6).Layout(mgtx, func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, len(items))
		for i, act := range items {
			children[i] = layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return a.layoutMenuItem(gtx, &m.btns[i], act)
			})
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
	menu := rec.Stop()

	// Below-right of the pointer, kept inside the window.
	x := max(0, min(m.at.X, win.X-dims.Size.X))
	y := max(0, min(m.at.Y+gtx.Dp(2), win.Y-dims.Size.Y))
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	shadow(gtx, dims.Size, 10)
	fillRRect(gtx, dims.Size, 10, colSurface2)
	strokeRRect(gtx, dims.Size, 10, 1, colBorder)
	m.bg.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: dims.Size}
	})
	menu.Add(gtx.Ops)
	off.Pop()
}

func (a *App) layoutMenuItem(gtx layout.Context, btn *widget.Clickable, act tabAction) layout.Dimensions {
	disabled := act == actSettingUpKey
	if disabled {
		gtx = gtx.Disabled()
	}
	return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		fg := colText
		switch {
		case disabled:
			fg = colMuted
		case act == actCloseSession:
			fg = colDanger
		}
		bg := withAlpha(colSurface2, 0)
		if !disabled {
			pointer.CursorPointer.Add(gtx.Ops)
			if btn.Hovered() {
				bg = colSurface3
			}
		}
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return surface(gtx, bg, withAlpha(colBorder, 0), 7, layout.Inset{Top: 8, Bottom: 8, Left: 10, Right: 10},
			func(gtx layout.Context) layout.Dimensions {
				l := label(a.th, 13, fg, act.label())
				l.MaxLines = 1
				return l.Layout(gtx)
			})
	})
}

// downloadHistory asks where to save tv's output as text and writes it.
func (a *App) downloadHistory(tv *terminalView) {
	name := historyFileName(tv.tabText, time.Now())
	go func() {
		dst, err := a.native.SaveFile("Download history of "+tv.tabText, name)
		if err == nil {
			err = a.native.FinishSave(dst, writeHistory(tv, dst))
		}
		a.post(func() {
			switch {
			case errors.Is(err, native.ErrCancelled):
			case err != nil:
				a.tabs.notify("Cannot save the history: "+err.Error(), true)
			default:
				a.tabs.notify("History of "+tv.tabText+" saved to "+filepath.Base(dst)+".", false)
			}
		})
	}()
}

func writeHistory(tv *terminalView, dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	err = tv.term.WriteText(w)
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// historyFileName proposes a file name for a session's history, e.g.
// "alice@host_2222 2026-12-03 1504.txt", without characters Windows or
// macOS refuse in names.
func historyFileName(tab string, now time.Time) string {
	clean := strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*[]`, r) {
			return '_'
		}
		return r
	}, tab)
	clean = strings.Trim(clean, "_. ")
	if clean == "" {
		clean = "session"
	}
	return clean + " " + now.Format("2006-01-02 1504") + ".txt"
}
