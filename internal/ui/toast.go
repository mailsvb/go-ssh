package ui

import (
	"image"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
)

// toastFor is how long an error stays on the connect screen.
const toastFor = 12 * time.Second

// errorToast is the error shown for a while at the top of the connect
// screen. It may offer to open the settings that help with it.
type errorToast struct {
	msg   string
	until time.Time
	// action is the text of the button that opens section; "" for none.
	action  string
	section settingsSection

	bg, act, close widget.Clickable // bg keeps clicks off what is below
}

// showError reports msg: in the tab bar while a session is shown, else on
// the connect screen.
func (a *App) showError(msg string) { a.showErrorFix(msg, "", settingsList) }

// showErrorFix is showError with a button that opens a settings section.
func (a *App) showErrorFix(msg, action string, section settingsSection) {
	if a.current() != nil {
		a.tabs.notify(msg, true)
		return
	}
	t := &a.toast
	t.msg, t.action, t.section, t.until = msg, action, section, time.Now().Add(toastFor)
}

// clearError takes the error off the connect screen.
func (a *App) clearError() { a.toast.msg = "" }

// layoutError shows the error below top, centered. Call it after the
// connect screen, which it covers.
func (a *App) layoutError(gtx layout.Context, top int) {
	t := &a.toast
	if t.close.Clicked(gtx) {
		t.msg = ""
	}
	if t.act.Clicked(gtx) && t.msg != "" {
		t.msg = ""
		a.openSettings(t.section)
		gtx.Execute(op.InvalidateCmd{})
	}
	if t.msg == "" {
		return
	}
	if !gtx.Now.Before(t.until) {
		t.msg = ""
		return
	}
	gtx.Execute(op.InvalidateCmd{At: t.until})

	m := gtx.Dp(12)
	width := max(0, min(gtx.Dp(460), gtx.Constraints.Max.X-2*m))
	defer op.Offset(image.Pt((gtx.Constraints.Max.X-width)/2, top+m)).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, gtx.Constraints.Max.Y)}
	body, size := recorded(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 8, Bottom: 8, Left: 12, Right: 8}.Layout(gtx, a.errorContent)
	})
	shadow(gtx, size, 10)
	fillRRect(gtx, size, 10, colDangerBg)
	strokeRRect(gtx, size, 10, 1, withAlpha(colDanger, 0x80))
	t.bg.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: size} })
	body.Add(gtx.Ops)
}

func (a *App) errorContent(gtx layout.Context) layout.Dimensions {
	t := &a.toast
	return layout.Flex{}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 4, Bottom: 4}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				children := []layout.FlexChild{layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := label(a.th, 13, colDanger, t.msg)
					l.MaxLines = 10
					l.Truncator = "…"
					return l.Layout(gtx)
				})}
				if t.action != "" && a.store != nil {
					children = append(children, vspace(8), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = 0
						return smallButton(gtx, a.th, &t.act, btnGhost, t.action)
					}))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
			})
		}),
		hspace(8),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return iconButton(gtx, &t.close, closeIcon)
		}),
	)
}
