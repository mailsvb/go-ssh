package ui

import (
	"image"
	"runtime"

	"gioui.org/io/key"
	"gioui.org/layout"
)

// mobile is true on phones and tablets: touch input, an on-screen keyboard
// without Ctrl, Esc or arrows, and system document pickers.
const mobile = runtime.GOOS == "android" || runtime.GOOS == "ios"

// centerOrScroll centers the card w on desktops. On mobile, where a card
// can be taller than the screen, the more so with the keyboard up, it
// scrolls in list instead.
func centerOrScroll(gtx layout.Context, list *layout.List, w layout.Widget) layout.Dimensions {
	if !mobile {
		return layout.Center.Layout(gtx, w)
	}
	list.Axis = layout.Vertical
	full := gtx.Constraints.Max
	return list.Layout(gtx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		gtx.Constraints.Min = image.Pt(full.X, 0)
		return layout.Inset{Top: 16, Bottom: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.N.Layout(gtx, w)
		})
	})
}

// hideKeyboard drops the keyboard focus and, on mobile, the on-screen
// keyboard with it, for prompts that take no text.
func hideKeyboard(gtx layout.Context) {
	gtx.Execute(key.FocusCmd{})
	gtx.Execute(key.SoftKeyboardCmd{Show: false})
}
