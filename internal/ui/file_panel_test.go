package ui

import "testing"

func TestPanelWidth(t *testing.T) {
	const def, minW = 280, 180
	for _, c := range []struct {
		total int
		frac  float32
		want  int
	}{
		{1000, 0, 280},    // default
		{500, 0, 200},     // default capped at 40%
		{0, 0.3, 0},       // nothing to share
		{1000, 0.3, 300},  // the user's fraction
		{2000, 0.3, 600},  // scales with the session
		{1000, 0.9, 500},  // at most half
		{1000, 0.05, 180}, // at least the minimum
		{300, 0.05, 150},  // unless that is more than half
	} {
		if got := panelWidth(c.total, c.frac, def, minW); got != c.want {
			t.Errorf("panelWidth(%d, %v) = %d, want %d", c.total, c.frac, got, c.want)
		}
	}
}
