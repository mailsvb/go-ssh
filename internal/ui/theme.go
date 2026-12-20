package ui

import (
	"image"
	"image/color"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// Palette of the app chrome (dark, calm, high contrast where it matters).
var (
	colBg        = hex(0x0f1117)
	colSurface   = hex(0x171a23)
	colSurface2  = hex(0x1f2330)
	colSurface3  = hex(0x272c3b)
	colBorder    = hex(0x2c3242)
	colText      = hex(0xe6e9f2)
	colMuted     = hex(0x8b93a7)
	colAccent    = hex(0x7aa2f7)
	colAccentHi  = hex(0x9bb8ff)
	colOnAccent  = hex(0x0b0e16)
	colDanger    = hex(0xf7768e)
	colDangerBg  = hex(0x3a1d27)
	colSuccess   = hex(0x9ece6a)
	colScrim     = color.NRGBA{A: 0xb8}
	monoFont     = font.Font{Typeface: monoTypeface}
	monoFontBold = font.Font{Typeface: monoTypeface, Weight: font.Bold}
)

// monoTypeface is Go Mono followed by the platforms' emoji fonts. Font
// fallback only looks at monospace substitutes and the rune's script, so
// emoji (script "Common") would otherwise render as boxes.
const monoTypeface = "Go Mono, Apple Color Emoji, Segoe UI Emoji, Segoe UI Symbol, Noto Color Emoji"

func hex(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

func withAlpha(c color.NRGBA, a uint8) color.NRGBA { c.A = a; return c }

func newTheme() *material.Theme {
	th := material.NewTheme()
	th.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	th.Palette = material.Palette{
		Bg:         colBg,
		Fg:         colText,
		ContrastBg: colAccent,
		ContrastFg: colOnAccent,
	}
	th.TextSize = 14
	return th
}

// fill paints a rounded rectangle of size sz.
func fillRRect(gtx layout.Context, sz image.Point, radius unit.Dp, c color.NRGBA) {
	r := clampRadius(gtx.Dp(radius), sz)
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(image.Rectangle{Max: sz}, r).Op(gtx.Ops))
}

func clampRadius(r int, sz image.Point) int {
	return max(0, min(r, sz.X/2, sz.Y/2))
}

// strokeRRect draws a rounded border.
func strokeRRect(gtx layout.Context, sz image.Point, radius unit.Dp, width unit.Dp, c color.NRGBA) {
	r := clampRadius(gtx.Dp(radius), sz)
	paint.FillShape(gtx.Ops, c, clip.Stroke{
		Path:  clip.UniformRRect(image.Rectangle{Max: sz}, r).Path(gtx.Ops),
		Width: float32(gtx.Dp(width)),
	}.Op())
}

// surface lays out w on a rounded background with an optional border.
func surface(gtx layout.Context, bg, border color.NRGBA, radius unit.Dp, inset layout.Inset, w layout.Widget) layout.Dimensions {
	m := op.Record(gtx.Ops)
	dims := inset.Layout(gtx, w)
	call := m.Stop()
	fillRRect(gtx, dims.Size, radius, bg)
	if border.A > 0 {
		strokeRRect(gtx, dims.Size, radius, 1, border)
	}
	call.Add(gtx.Ops)
	return dims
}

// shadow paints a soft drop shadow for a card of size sz.
func shadow(gtx layout.Context, sz image.Point, radius unit.Dp) {
	for i := 6; i >= 1; i-- {
		off := gtx.Dp(unit.Dp(i * 3))
		r := image.Rectangle{Min: image.Pt(-off, -off+off/2), Max: sz.Add(image.Pt(off, off+off/2))}
		paint.FillShape(gtx.Ops, color.NRGBA{A: uint8(10)},
			clip.UniformRRect(r, gtx.Dp(radius)+off).Op(gtx.Ops))
	}
}

func label(th *material.Theme, size unit.Sp, c color.NRGBA, txt string) material.LabelStyle {
	l := material.Label(th, size, txt)
	l.Color = c
	return l
}

func monoLabel(th *material.Theme, size unit.Sp, c color.NRGBA, txt string) material.LabelStyle {
	l := label(th, size, c, txt)
	l.Font = monoFont
	return l
}

type buttonKind int

const (
	btnPrimary buttonKind = iota
	btnGhost
	btnDanger
)

// button renders a modern flat button.
func button(gtx layout.Context, th *material.Theme, c *widget.Clickable, kind buttonKind, txt string) layout.Dimensions {
	return sizedButton(gtx, th, c, kind, txt, 14, layout.Inset{Top: 11, Bottom: 11, Left: 18, Right: 18})
}

// smallButton is a compact button, for use inside a list row.
func smallButton(gtx layout.Context, th *material.Theme, c *widget.Clickable, kind buttonKind, txt string) layout.Dimensions {
	return sizedButton(gtx, th, c, kind, txt, 12, layout.Inset{Top: 5, Bottom: 5, Left: 10, Right: 10})
}

func sizedButton(gtx layout.Context, th *material.Theme, c *widget.Clickable, kind buttonKind, txt string,
	size unit.Sp, inset layout.Inset) layout.Dimensions {
	bg, fg, border := colAccent, colOnAccent, color.NRGBA{}
	switch kind {
	case btnGhost:
		bg, fg, border = colSurface2, colText, colBorder
	case btnDanger:
		bg, fg, border = colDangerBg, colDanger, withAlpha(colDanger, 0x80)
	}
	if gtx.Enabled() && c.Hovered() {
		switch kind {
		case btnPrimary:
			bg = colAccentHi
		default:
			bg = colSurface3
		}
	}
	if !gtx.Enabled() {
		bg, fg, border = colSurface2, colMuted, color.NRGBA{}
	}
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		if gtx.Enabled() {
			pointer.CursorPointer.Add(gtx.Ops)
		}
		return surface(gtx, bg, border, 10, inset,
			func(gtx layout.Context) layout.Dimensions {
				l := label(th, size, fg, txt)
				l.Font.Weight = font.SemiBold
				l.Alignment = text.Middle
				return l.Layout(gtx)
			})
	})
}

// withPointer lays out w and shows the hand cursor over its area.
func withPointer(gtx layout.Context, w layout.Widget) layout.Dimensions {
	m := op.Record(gtx.Ops)
	dims := w(gtx)
	call := m.Stop()
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	pointer.CursorPointer.Add(gtx.Ops)
	call.Add(gtx.Ops)
	return dims
}

// fullWidth stretches w to the maximum width.
func fullWidth(gtx layout.Context, w layout.Widget) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return w(gtx)
}

func vspace(dp unit.Dp) layout.FlexChild {
	return layout.Rigid(layout.Spacer{Height: dp}.Layout)
}

func hspace(dp unit.Dp) layout.FlexChild {
	return layout.Rigid(layout.Spacer{Width: dp}.Layout)
}

// paintBg fills the whole constraint area.
func paintBg(gtx layout.Context, c color.NRGBA) {
	paint.FillShape(gtx.Ops, c, clip.Rect{Max: gtx.Constraints.Max}.Op())
}
