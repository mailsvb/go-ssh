package ui

import "testing"

func TestBarGeometry(t *testing.T) {
	// No history: the thumb fills the track.
	g := barGeometry(208, 4, 28, 0, 40, 0)
	if g.thumbTop != 4 || g.thumb != 200 || g.scrollFor(50, 0) != 0 {
		t.Fatalf("empty: %+v", g)
	}
	// 160 history lines + 40 rows: thumb is a fifth of the track.
	g = barGeometry(208, 4, 28, 160, 40, 0)
	if g.thumb != 40 || g.thumbTop != 4+160 {
		t.Fatalf("bottom: %+v", g)
	}
	if top := barGeometry(208, 4, 28, 160, 40, 160); top.thumbTop != 4 {
		t.Fatalf("top: %+v", top)
	}
	if mid := barGeometry(208, 4, 28, 160, 40, 80); mid.thumbTop != 4+80 {
		t.Fatalf("middle: %+v", mid)
	}
	// scrollFor inverts the thumb position and clamps outside the track.
	for _, sc := range []int{0, 1, 80, 159, 160} {
		at := barGeometry(208, 4, 28, 160, 40, sc)
		if got := g.scrollFor(float32(at.thumbTop), 160); got != sc {
			t.Errorf("scrollFor(thumb at scroll %d) = %d", sc, got)
		}
	}
	if g.scrollFor(-100, 160) != 160 || g.scrollFor(1000, 160) != 0 {
		t.Error("scrollFor does not clamp")
	}
	// Long history: the thumb keeps its minimum size.
	if long := barGeometry(208, 4, 28, 1_000_000, 40, 0); long.thumb != 28 {
		t.Fatalf("long: %+v", long)
	}
}
