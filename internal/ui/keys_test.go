package ui

import (
	"testing"

	"gioui.org/io/key"
)

func TestTranslateKey(t *testing.T) {
	press := func(n key.Name, m key.Modifiers) key.Event {
		return key.Event{Name: n, Modifiers: m, State: key.Press}
	}
	cases := []struct {
		name      string
		ev        key.Event
		appCursor bool
		goos      string
		want      string
		paste     bool
	}{
		{"enter", press(key.NameReturn, 0), false, "darwin", "\r", false},
		{"backspace", press(key.NameDeleteBackward, 0), false, "darwin", "\x7f", false},
		{"tab", press(key.NameTab, 0), false, "windows", "\t", false},
		{"backtab", press(key.NameTab, key.ModShift), false, "windows", "\x1b[Z", false},
		{"up normal", press(key.NameUpArrow, 0), false, "darwin", "\x1b[A", false},
		{"up app", press(key.NameUpArrow, 0), true, "darwin", "\x1bOA", false},
		{"ctrl right", press(key.NameRightArrow, key.ModCtrl), false, "windows", "\x1b[1;5C", false},
		{"delete", press(key.NameDeleteForward, 0), false, "darwin", "\x1b[3~", false},
		{"pgdn", press(key.NamePageDown, 0), false, "darwin", "\x1b[6~", false},
		{"f1", press(key.NameF1, 0), false, "darwin", "\x1bOP", false},
		{"f12", press(key.NameF12, 0), false, "darwin", "\x1b[24~", false},
		{"ctrl-c", press("C", key.ModCtrl), false, "darwin", "\x03", false},
		{"ctrl-shift-c", press("C", key.ModCtrl|key.ModShift), false, "darwin", "\x03", false},
		{"ctrl-[", press("[", key.ModCtrl), false, "windows", "\x1b", false},
		{"ctrl-space", press(key.NameSpace, key.ModCtrl), false, "windows", "\x00", false},
		{"plain letter via text", press("A", 0), false, "darwin", "", false},
		{"shift letter via text", press("A", key.ModShift), false, "windows", "", false},
		{"altgr via text", press("Q", key.ModCtrl|key.ModAlt), false, "windows", "", false},
		{"mac option via text", press("L", key.ModAlt), false, "darwin", "", false},
		{"win alt meta", press("B", key.ModAlt), false, "windows", "\x1bb", false},
		{"cmd shortcut ignored", press("C", key.ModCommand), false, "darwin", "", false},
		{"mac paste", press("V", key.ModCommand), false, "darwin", "", true},
		{"win paste", press("V", key.ModCtrl|key.ModShift), false, "windows", "", true},
		{"win ctrl-v literal", press("V", key.ModCtrl), false, "windows", "\x16", false},
		{"release ignored", key.Event{Name: key.NameReturn, State: key.Release}, false, "darwin", "", false},
	}
	for _, c := range cases {
		got := translateKey(c.ev, c.appCursor, c.goos)
		if string(got.Bytes) != c.want || got.Paste != c.paste {
			t.Errorf("%s: got %q paste=%v, want %q paste=%v", c.name, got.Bytes, got.Paste, c.want, c.paste)
		}
	}
}

func TestSanitizeText(t *testing.T) {
	if got := string(sanitizeText("a\x03ê\x7f€")); got != "aê€" {
		t.Fatal(got)
	}
}

func TestPasteBytes(t *testing.T) {
	cases := map[string]string{
		"ls":         "ls",
		"ls\n":       "ls",
		"ls -l\r\n":  "ls -l",
		"a\nb\n\n":   "a\rb",
		"a\r\nb\r\n": "a\rb",
		"\n":         "",
		"":           "",
	}
	for in, want := range cases {
		if got := string(pasteBytes(in)); got != want {
			t.Errorf("pasteBytes(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPasteReview(t *testing.T) {
	needs := map[string]bool{
		"ls":         false,
		"ls\n":       false,
		"ls\r\n\r\n": false,
		"a\nb":       true,
		"a\r\nb\r\n": true,
		"a\rb":       true,
	}
	for in, want := range needs {
		if got := pasteNeedsReview(in); got != want {
			t.Errorf("pasteNeedsReview(%q) = %v, want %v", in, got, want)
		}
	}
	send := map[string]string{
		"a\nb\n": "a\rb\r",
		"a\nb":   "a\rb\r",
		"one":    "one\r",
		"\n\n":   "",
	}
	for in, want := range send {
		if got := string(sendAllBytes(in)); got != want {
			t.Errorf("sendAllBytes(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReviewText(t *testing.T) {
	if got := reviewText("a\r\nb\rc\n\n"); got != "a\nb\nc" {
		t.Errorf("reviewText = %q", got)
	}
	for in, want := range map[string]int{"": 0, "a": 1, "a\nb": 2, "a\nb\n": 2} {
		if got := lineCount(in); got != want {
			t.Errorf("lineCount(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestWidestLine(t *testing.T) {
	for in, want := range map[string]int{
		"":                 0,
		"abc":              3,
		"ab\nabcdef\nabcd": 6,
		"\tx":              9,
		"日本":               4,
	} {
		if got := widestLine(in); got != want {
			t.Errorf("widestLine(%q) = %d, want %d", in, got, want)
		}
	}
}
