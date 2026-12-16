// Package osicon holds the logos of operating system vendors as flat,
// single-colour icons. They share one grid and are scaled to look equally
// large; see the gen command, which makes them from the files in svg/.
package osicon

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"sync"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

//go:generate go run ./gen

// Grid is the side of the square the icon paths are drawn on.
const Grid = 2400

// fallback is drawn for a vendor without an icon: the Linux penguin.
const fallback = "linux"

// Has reports whether there is an icon for vendor itself.
func Has(vendor string) bool {
	_, ok := paths[vendor]
	return ok
}

// Draw fills the icon of vendor at the origin into a size×size pixel square.
// A vendor without an icon, such as one a newer version stored, gets the
// Linux penguin. An empty vendor draws nothing.
func Draw(gtx layout.Context, vendor string, size int, c color.NRGBA) {
	if vendor == "" || size <= 0 {
		return
	}
	if !Has(vendor) {
		vendor = fallback
	}
	f := float32(size) / Grid
	pt := func(p f32.Point) f32.Point { return p.Mul(f) }
	var p clip.Path
	p.Begin(gtx.Ops)
	for _, s := range outline(vendor) {
		switch s.op {
		case 'M':
			p.MoveTo(pt(s.p[0]))
		case 'L':
			p.LineTo(pt(s.p[0]))
		case 'C':
			p.CubeTo(pt(s.p[0]), pt(s.p[1]), pt(s.p[2]))
		case 'Z':
			p.Close()
		}
	}
	paint.FillShape(gtx.Ops, c, clip.Outline{Path: p.End()}.Op())
}

// seg is one path command: M and L use p[0], C all of p, Z none.
type seg struct {
	op byte
	p  [3]f32.Point
}

// outlines caches the parsed paths by vendor.
var outlines sync.Map

func outline(vendor string) []seg {
	if v, ok := outlines.Load(vendor); ok {
		return v.([]seg)
	}
	// The paths are generated and all parsed by the tests, so there is no
	// error to handle here; a broken one would be drawn up to its error.
	segs, _ := parse(paths[vendor])
	outlines.Store(vendor, segs)
	return segs
}

// parse reads a path as the gen command writes it.
func parse(d string) ([]seg, error) {
	var out []seg
	for len(d) > 0 {
		s := seg{op: d[0]}
		n := 0
		switch s.op {
		case 'M', 'L':
			n = 1
		case 'C':
			n = 3
		case 'Z':
		default:
			return out, fmt.Errorf("unknown command %q", s.op)
		}
		d = d[1:]
		end := strings.IndexAny(d, "MLCZ")
		if end < 0 {
			end = len(d)
		}
		nums := strings.Fields(d[:end])
		d = d[end:]
		if len(nums) != 2*n {
			return out, fmt.Errorf("%c with %d numbers", s.op, len(nums))
		}
		for i := range n {
			x, errX := strconv.Atoi(nums[2*i])
			y, errY := strconv.Atoi(nums[2*i+1])
			if errX != nil || errY != nil {
				return out, fmt.Errorf("%c with a bad number", s.op)
			}
			s.p[i] = f32.Pt(float32(x), float32(y))
		}
		out = append(out, s)
	}
	return out, nil
}
