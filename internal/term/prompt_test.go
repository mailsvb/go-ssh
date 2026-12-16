package term

import (
	"io"
	"testing"
)

// promptEnds lists the cells of the snapshot flagged as prompt ends.
func promptEnds(s *Snapshot) [][2]int {
	var out [][2]int
	for y := range s.Rows {
		for x := range s.Cols {
			if s.At(x, y).PromptEnd {
				out = append(out, [2]int{x, y})
			}
		}
	}
	return out
}

func checkPromptEnds(t *testing.T, name string, s *Snapshot, want ...[2]int) {
	t.Helper()
	got := promptEnds(s)
	if len(got) != len(want) {
		t.Errorf("%s: prompt ends %v, want %v", name, got, want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s: prompt ends %v, want %v", name, got, want)
			return
		}
	}
}

func TestPromptEndMarker(t *testing.T) {
	cases := []struct {
		name   string
		writes []string
		want   [][2]int
	}{
		{"BEL", []string{"$ \x1b]133;B\x07ls"}, [][2]int{{1, 0}}},
		{"ST", []string{"h:~# \x1b]133;B\x1b\\ls"}, [][2]int{{4, 0}}},
		{"split over writes", []string{"$ \x1b]13", "3;B", "\x1b\\ls"}, [][2]int{{1, 0}}},
		{"other markers ignored", []string{"\x1b]133;A\x07$ \x1b]133;C\x07\x1b]133;D;0\x07"}, nil},
		{"no prompt on the line", []string{"\x1b]133;B\x07ls"}, nil},
		{"typing and editing keep it", []string{"$ \x1b]133;B\x07lx", "\b \bs -l\b\b"}, [][2]int{{1, 0}}},
		{"redrawn prompt loses it", []string{"$ \x1b]133;B\x07", "\r\x1b[K> "}, nil},
		{"prompt fills the row", []string{"abcdef\x1b]133;B\x07ls"}, [][2]int{{5, 0}}},
		// zsh moves to the next row itself after a prompt that fills it.
		{"prompt ends at the row end", []string{"abcdef \r\x1b]133;B\x07ls"}, [][2]int{{5, 0}}},
		{"after the second row of a prompt", []string{"~/src\r\n> \x1b]133;B\x07"}, [][2]int{{1, 1}}},
	}
	for _, c := range cases {
		tm := New(io.Discard, 6, 3)
		for _, w := range c.writes {
			tm.Write([]byte(w))
		}
		var s Snapshot
		tm.Snapshot(&s, 0)
		checkPromptEnds(t, c.name, &s, c.want...)
		tm.Close()
	}
}

func TestPromptEndInHistory(t *testing.T) {
	tm := New(io.Discard, 10, 2)
	defer tm.Close()
	tm.Write([]byte("$ \x1b]133;B\x07ls\r\na\r\nb"))
	var s Snapshot
	tm.Snapshot(&s, 1)
	if s.At(0, 0).Char != '$' {
		t.Fatalf("row 0 starts with %q", s.At(0, 0).Char)
	}
	checkPromptEnds(t, "history", &s, [2]int{1, 0})
}

func TestSnapshotWraps(t *testing.T) {
	tm := New(io.Discard, 4, 3)
	defer tm.Close()
	tm.Write([]byte("abcdefgh\r\nxy"))
	var s Snapshot
	tm.Snapshot(&s, 0)
	for y, want := range []bool{true, false, false} {
		if s.Wraps(y) != want {
			t.Errorf("screen row %d wraps = %v", y, s.Wraps(y))
		}
	}
	if s.Wraps(-1) || s.Wraps(3) {
		t.Error("rows off the screen wrap")
	}

	// "abcd" and "efgh" scroll into the history and still wrap.
	tm.Write([]byte("\r\n\r\n"))
	tm.Snapshot(&s, 2)
	if s.At(0, 0).Char != 'a' || !s.Wraps(0) || s.Wraps(1) {
		t.Errorf("history: row 0 %q wraps %v, row 1 wraps %v", s.At(0, 0).Char, s.Wraps(0), s.Wraps(1))
	}

	// At another width the saved rows no longer end at the screen edge.
	tm.Resize(6, 3)
	tm.Snapshot(&s, 2)
	if s.At(0, 0).Char != 'a' || s.Wraps(0) {
		t.Errorf("after resize: row 0 %q wraps %v", s.At(0, 0).Char, s.Wraps(0))
	}
}
