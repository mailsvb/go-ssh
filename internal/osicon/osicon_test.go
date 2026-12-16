package osicon

import (
	"image/color"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"

	"go-ssh/internal/osinfo"
)

func TestEveryVendorHasAnIcon(t *testing.T) {
	// These two did not allow icon sets to pass on their logos, so they are
	// drawn with the fallback.
	without := map[string]bool{"amazon": true, "oracle": true}
	known := map[string]bool{}
	for _, v := range osinfo.Vendors() {
		known[v] = true
		if Has(v) == without[v] {
			t.Errorf("%s: icon = %v", v, Has(v))
		}
	}
	for v := range paths {
		if !known[v] {
			t.Errorf("%s has an icon but is never detected", v)
		}
	}
	if !Has(fallback) || fallback != osinfo.Generic {
		t.Errorf("fallback %q", fallback)
	}
}

func TestPaths(t *testing.T) {
	for v, d := range paths {
		segs, err := parse(d)
		if err != nil {
			t.Errorf("%s: %v", v, err)
			continue
		}
		if segs[0].op != 'M' || segs[len(segs)-1].op != 'Z' {
			t.Errorf("%s: not a closed outline", v)
		}
		var lo, hi float32 = Grid, 0
		for i, s := range segs {
			// clip.Outline needs every outline closed.
			if s.op == 'M' && i > 0 && segs[i-1].op != 'Z' {
				t.Errorf("%s: open outline before command %d", v, i)
			}
			if s.op != 'M' && s.op != 'L' { // curve controls may lie outside
				if s.op == 'C' {
					s.p[0] = s.p[2]
				} else {
					continue
				}
			}
			lo = min(lo, s.p[0].X, s.p[0].Y)
			hi = max(hi, s.p[0].X, s.p[0].Y)
		}
		if lo < 0 || hi > Grid {
			t.Errorf("%s: reaches from %v to %v", v, lo, hi)
		}
		if hi-lo < Grid*0.8 {
			t.Errorf("%s: too small, from %v to %v", v, lo, hi)
		}
	}
	for _, d := range []string{"X1 2", "M1", "C1 2 3 4", "Mx y", "Z1 2"} {
		if _, err := parse(d); err == nil {
			t.Errorf("parse(%q) gave no error", d)
		}
	}
}

func TestDraw(t *testing.T) {
	var ops op.Ops
	gtx := layout.Context{Ops: &ops}
	for _, v := range append(osinfo.Vendors(), "", "newer") {
		Draw(gtx, v, 16, color.NRGBA{A: 255})
	}
}
