package term

import (
	"io"
	"strings"
	"testing"
)

func TestWriteText(t *testing.T) {
	tm := New(io.Discard, 10, 3)
	defer tm.Close()
	// Small limits so part of the history goes to the file.
	tm.hist.spillHigh, tm.hist.spillLow = 64, 16
	var want strings.Builder
	for i := range 40 {
		line := strings.Repeat(string(rune('a'+i%26)), i%7)
		tm.Write([]byte("\x1b[3" + string(rune('1'+i%6)) + "m" + line + "\x1b[0m\r\n"))
		want.WriteString(line + "\n")
	}
	// A line longer than the screen wraps and is joined again; a wide
	// character keeps one copy.
	tm.Write([]byte("0123456789abcdef\r\n你好  \r\nlast"))
	want.WriteString("0123456789abcdef\n你好\nlast\n")
	if tm.hist.fileLines == 0 {
		t.Fatal("history did not spill; the test does not cover the file")
	}

	var out strings.Builder
	if err := tm.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if out.String() != want.String() {
		t.Fatalf("got\n%q\nwant\n%q", out.String(), want.String())
	}
}

func TestWriteTextDropsEmptyScreenRows(t *testing.T) {
	tm := New(io.Discard, 10, 5)
	tm.Write([]byte("$ ls\r\nfile\r\n$ "))
	var out strings.Builder
	if err := tm.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "$ ls\nfile\n$\n" {
		t.Fatalf("got %q", out.String())
	}
}
