package ui

import (
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// Small vector icons, drawn at the origin into an s×s pixel square. The Go
// fonts carry no symbols for these, so they are paths.

func strokePath(gtx layout.Context, width float32, c color.NRGBA, build func(p *clip.Path)) {
	var p clip.Path
	p.Begin(gtx.Ops)
	build(&p)
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: p.End(), Width: width}.Op())
}

func fillPath(gtx layout.Context, c color.NRGBA, build func(p *clip.Path)) {
	var p clip.Path
	p.Begin(gtx.Ops)
	build(&p)
	paint.FillShape(gtx.Ops, c, clip.Outline{Path: p.End()}.Op())
}

func iconStroke(gtx layout.Context) float32 { return float32(max(1, gtx.Dp(1.5))) }

func rectI(x0, y0, x1, y1 float32) image.Rectangle {
	return image.Rect(int(x0+0.5), int(y0+0.5), int(x1+0.5), int(y1+0.5))
}

// sidebarIcon is a window outline whose right third is filled: "side panel".
func sidebarIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	w := iconStroke(gtx)
	r := rectI(w/2, f*0.15, f-w/2, f*0.85)
	rad := gtx.Dp(2)
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: clip.UniformRRect(r, rad).Path(gtx.Ops), Width: w}.Op())
	paint.FillShape(gtx.Ops, c, clip.Rect(rectI(f*0.62, f*0.15, f-w/2, f*0.85)).Op())
}

// chevronIcon points left (‹) or right (›).
func chevronIcon(gtx layout.Context, s int, c color.NRGBA, left bool) {
	f := float32(s)
	x0, x1 := f*0.62, f*0.38
	if !left {
		x0, x1 = x1, x0
	}
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(x0, f*0.2))
		p.LineTo(f32.Pt(x1, f*0.5))
		p.LineTo(f32.Pt(x0, f*0.8))
	})
}

func folderIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	rad := max(1, gtx.Dp(1.5))
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(rectI(f*0.04, f*0.14, f*0.46, f*0.4), rad).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(rectI(f*0.04, f*0.26, f*0.96, f*0.86), rad).Op(gtx.Ops))
}

// fileIcon is a page with a folded corner.
func fileIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	page := func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.2, f*0.06))
		p.LineTo(f32.Pt(f*0.58, f*0.06))
		p.LineTo(f32.Pt(f*0.82, f*0.3))
		p.LineTo(f32.Pt(f*0.82, f*0.94))
		p.LineTo(f32.Pt(f*0.2, f*0.94))
		p.Close()
	}
	fillPath(gtx, withAlpha(c, 0x30), page)
	strokePath(gtx, float32(max(1, gtx.Dp(1.2))), c, page)
	strokePath(gtx, float32(max(1, gtx.Dp(1.2))), c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.58, f*0.06))
		p.LineTo(f32.Pt(f*0.58, f*0.3))
		p.LineTo(f32.Pt(f*0.82, f*0.3))
	})
}

// linkBadge marks a symbolic link with a small arrow in the lower left.
func linkBadge(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	paint.FillShape(gtx.Ops, colSurface, clip.Ellipse(rectI(-f*0.06, f*0.46, f*0.5, f*1.02)).Op(gtx.Ops))
	w := float32(max(1, gtx.Dp(1.3)))
	strokePath(gtx, w, c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.08, f*0.9))
		p.LineTo(f32.Pt(f*0.38, f*0.6))
		p.MoveTo(f32.Pt(f*0.16, f*0.6))
		p.LineTo(f32.Pt(f*0.38, f*0.6))
		p.LineTo(f32.Pt(f*0.38, f*0.82))
	})
}

// refreshIcon is a circular arrow.
func refreshIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	ctr := f32.Pt(f/2, f/2)
	r := f * 0.32
	start := float32(-math.Pi / 4)
	from := ctr.Add(f32.Pt(r*cos(start), r*sin(start)))
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		p.MoveTo(from)
		p.ArcTo(ctr, ctr, -1.6*math.Pi)
	})
	// Arrow head at the start of the arc, pointing along it.
	h := f * 0.2
	fillPath(gtx, c, func(p *clip.Path) {
		p.MoveTo(from.Add(f32.Pt(-h*0.1, -h*0.9)))
		p.LineTo(from.Add(f32.Pt(h*0.75, h*0.15)))
		p.LineTo(from.Add(f32.Pt(-h*0.55, h*0.45)))
		p.Close()
	})
}

// spinner draws a rotating arc and keeps the frames coming while visible.
func spinner(gtx layout.Context, s int, c color.NRGBA) layout.Dimensions {
	f := float32(s)
	w := float32(max(2, gtx.Dp(2)))
	ctr := f32.Pt(f/2, f/2)
	r := f/2 - w
	period := 900 * time.Millisecond
	phase := float32(gtx.Now.UnixNano()%int64(period)) / float32(period)
	a := phase * 2 * math.Pi
	paint.FillShape(gtx.Ops, withAlpha(c, 0x30), clip.Stroke{
		Path:  clip.Ellipse(rectI(ctr.X-r, ctr.Y-r, ctr.X+r, ctr.Y+r)).Path(gtx.Ops),
		Width: w,
	}.Op())
	strokePath(gtx, w, c, func(p *clip.Path) {
		p.MoveTo(ctr.Add(f32.Pt(r*cos(a), r*sin(a))))
		p.ArcTo(ctr, ctr, 0.6*math.Pi)
	})
	gtx.Execute(op.InvalidateCmd{})
	return layout.Dimensions{Size: image.Pt(s, s)}
}

func cos(a float32) float32 { return float32(math.Cos(float64(a))) }
func sin(a float32) float32 { return float32(math.Sin(float64(a))) }

// icon lays out draw in an s×s box.
func icon(s int, draw func(gtx layout.Context, s int)) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		draw(gtx, s)
		return layout.Dimensions{Size: image.Pt(s, s)}
	}
}

// plusIcon is a "+".
func plusIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.5, f*0.15))
		p.LineTo(f32.Pt(f*0.5, f*0.85))
		p.MoveTo(f32.Pt(f*0.15, f*0.5))
		p.LineTo(f32.Pt(f*0.85, f*0.5))
	})
}

// keyIcon is a key lying on its side: a round bow on the left, the shaft
// with two teeth to the right.
func keyIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	w := iconStroke(gtx)
	ctr := f32.Pt(f*0.28, f*0.5)
	r := f * 0.19
	strokePath(gtx, w, c, func(p *clip.Path) {
		p.MoveTo(ctr.Add(f32.Pt(r, 0)))
		p.ArcTo(ctr, ctr, 2*math.Pi)
		p.Close()
		p.MoveTo(f32.Pt(f*0.47, f*0.5))
		p.LineTo(f32.Pt(f*0.94, f*0.5))
		p.LineTo(f32.Pt(f*0.94, f*0.7))
		p.MoveTo(f32.Pt(f*0.76, f*0.5))
		p.LineTo(f32.Pt(f*0.76, f*0.66))
	})
}

// pencilIcon is a pencil pointing to the lower left: "edit".
func pencilIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.66, f*0.14))
		p.LineTo(f32.Pt(f*0.86, f*0.34))
		p.LineTo(f32.Pt(f*0.34, f*0.86))
		p.LineTo(f32.Pt(f*0.12, f*0.88))
		p.LineTo(f32.Pt(f*0.14, f*0.66))
		p.Close()
		p.MoveTo(f32.Pt(f*0.56, f*0.24))
		p.LineTo(f32.Pt(f*0.76, f*0.44))
	})
}

// closeIcon is a "×".
func closeIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.22, f*0.22))
		p.LineTo(f32.Pt(f*0.78, f*0.78))
		p.MoveTo(f32.Pt(f*0.78, f*0.22))
		p.LineTo(f32.Pt(f*0.22, f*0.78))
	})
}

// trashIcon is a bin with a lid: "delete".
func trashIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.14, f*0.26))
		p.LineTo(f32.Pt(f*0.86, f*0.26))
		p.MoveTo(f32.Pt(f*0.38, f*0.26))
		p.LineTo(f32.Pt(f*0.38, f*0.12))
		p.LineTo(f32.Pt(f*0.62, f*0.12))
		p.LineTo(f32.Pt(f*0.62, f*0.26))
		p.MoveTo(f32.Pt(f*0.24, f*0.26))
		p.LineTo(f32.Pt(f*0.30, f*0.88))
		p.LineTo(f32.Pt(f*0.70, f*0.88))
		p.LineTo(f32.Pt(f*0.76, f*0.26))
		p.MoveTo(f32.Pt(f*0.44, f*0.42))
		p.LineTo(f32.Pt(f*0.44, f*0.72))
		p.MoveTo(f32.Pt(f*0.56, f*0.42))
		p.LineTo(f32.Pt(f*0.56, f*0.72))
	})
}

// gearIcon is a cog wheel with eight teeth and a hole: "settings".
func gearIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	ctr := f32.Pt(f*0.5, f*0.5)
	at := func(r, a float32) f32.Point { return ctr.Add(f32.Pt(r*cos(a), r*sin(a))) }
	const teeth = 8
	step := 2 * math.Pi / float32(teeth)
	ro, ri, hole := f*0.47, f*0.33, f*0.14
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		for i := range teeth {
			a := float32(i) * step
			if i == 0 {
				p.MoveTo(at(ri, a-step*0.3))
			} else {
				p.LineTo(at(ri, a-step*0.3))
			}
			p.LineTo(at(ro, a-step*0.17))
			p.LineTo(at(ro, a+step*0.17))
			p.LineTo(at(ri, a+step*0.3))
		}
		p.Close()
		p.MoveTo(ctr.Add(f32.Pt(hole, 0)))
		p.ArcTo(ctr, ctr, 2*math.Pi)
		p.Close()
	})
}

// plugIcon is a power plug with its cord: "connect something".
func plugIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.35, f*0.08))
		p.LineTo(f32.Pt(f*0.35, f*0.32))
		p.MoveTo(f32.Pt(f*0.65, f*0.08))
		p.LineTo(f32.Pt(f*0.65, f*0.32))
		p.MoveTo(f32.Pt(f*0.2, f*0.32))
		p.LineTo(f32.Pt(f*0.8, f*0.32))
		p.LineTo(f32.Pt(f*0.8, f*0.48))
		p.QuadTo(f32.Pt(f*0.8, f*0.7), f32.Pt(f*0.5, f*0.7))
		p.QuadTo(f32.Pt(f*0.2, f*0.7), f32.Pt(f*0.2, f*0.48))
		p.Close()
		p.MoveTo(f32.Pt(f*0.5, f*0.7))
		p.LineTo(f32.Pt(f*0.5, f*0.93))
	})
}

// shieldIcon is a shield with a check mark: "security".
func shieldIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	strokePath(gtx, iconStroke(gtx), c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.5, f*0.08))
		p.LineTo(f32.Pt(f*0.86, f*0.22))
		p.LineTo(f32.Pt(f*0.86, f*0.48))
		p.QuadTo(f32.Pt(f*0.86, f*0.78), f32.Pt(f*0.5, f*0.93))
		p.QuadTo(f32.Pt(f*0.14, f*0.78), f32.Pt(f*0.14, f*0.48))
		p.LineTo(f32.Pt(f*0.14, f*0.22))
		p.Close()
		p.MoveTo(f32.Pt(f*0.33, f*0.5))
		p.LineTo(f32.Pt(f*0.46, f*0.63))
		p.LineTo(f32.Pt(f*0.68, f*0.37))
	})
}
