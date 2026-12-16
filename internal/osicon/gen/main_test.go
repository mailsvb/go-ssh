package main

import (
	"bytes"
	"math"
	"os"
	"testing"
)

// The table must be what the SVG files give.
func TestUpToDate(t *testing.T) {
	want, err := generate("../svg")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../icons_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	// Git may check the file out with CRLF on Windows.
	if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		t.Error("icons_gen.go is out of date: run go generate in internal/osicon")
	}
}

func TestParsePath(t *testing.T) {
	for _, tc := range []struct{ d, want string }{
		{"M1 2L3 4z", "M1 2L3 4Z"},
		{"m1 2 3 4 5-6", "M1 2L4 6L9 0Z"},                 // implicit lines, closed at the end
		{"M1.5.5-2 3", "M2 1L-2 3Z"},                      // numbers without separators
		{"M1 1h2v2H1zl5 5", "M1 1L3 1L3 3L1 3ZM1 1L6 6Z"}, // goes on from the start point
		{"M0 0c1 1 2 2 3 3s1 2 3 3", "M0 0C1 1 2 2 3 3C4 4 4 5 6 6Z"},
		{"M0 0q3 0 3 3t3 3", "M0 0C2 0 3 1 3 3C3 5 4 6 6 6Z"},
		{"M0 0S1 2 3 3", "M0 0C0 0 1 2 3 3Z"},
		{"M0 0a0 5 0 013 4", "M0 0L3 4Z"}, // a flat arc is a line; flags touch
	} {
		segs, err := parsePath(tc.d)
		if err != nil {
			t.Errorf("%s: %v", tc.d, err)
		} else if got := encode(segs); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.d, got, tc.want)
		}
	}
	for _, d := range []string{"", "1 2", "M1", "M1 2L", "M1 2Z3 4", "M1 2x", "M0 0a1 1 0 2 0 1 1"} {
		if segs, err := parsePath(d); err == nil {
			t.Errorf("%q gave %s", d, encode(segs))
		}
	}
}

// Every flag combination must stay on a circle through both ends, and be
// the part of it that the flags ask for.
func TestArc(t *testing.T) {
	from, to := pt{10, 0}, pt{0, 10}
	for _, tc := range []struct {
		large, sweep bool
		ctr          pt
		area         float64
	}{
		{false, true, pt{0, 0}, 25*math.Pi - 50},
		{true, false, pt{0, 0}, 75*math.Pi + 50},
		{false, false, pt{10, 10}, 25*math.Pi - 50},
		{true, true, pt{10, 10}, 75*math.Pi + 50},
	} {
		segs := []seg{{op: 'M', p: [3]pt{from}}}
		for _, c := range arc(from, to, 10, 10, 0, tc.large, tc.sweep) {
			segs = append(segs, seg{op: 'C', p: c})
		}
		segs = append(segs, seg{op: 'Z'})
		es := edges(segs)
		for _, e := range es[:len(es)-1] {
			if r := math.Hypot(e[1].x-tc.ctr.x, e[1].y-tc.ctr.y); math.Abs(r-10) > 0.01 {
				t.Errorf("%+v: radius %v", tc, r)
				break
			}
		}
		if a := area(es, pt{-10, -10}, pt{20, 20}); math.Abs(a-tc.area) > 1 {
			t.Errorf("%+v: area %v", tc, a)
		}
	}
}
