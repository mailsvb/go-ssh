package conn

import (
	"bytes"
	"strings"
	"testing"
)

// feed writes s to the tap in pieces of n bytes.
func feed(t *shellTap, s string, n int) {
	for len(s) > 0 {
		k := min(n, len(s))
		t.Write([]byte(s[:k]))
		s = s[k:]
	}
}

func marks(c *command, exit string) (start, end string) {
	m := "\x1b]" + markerOSC + ";" + c.id + ";"
	return m + "S\a", m + exit + "\a"
}

func TestTap(t *testing.T) {
	for _, n := range []int{1, 2, 3, 7, 1000} {
		var out bytes.Buffer
		tap := &shellTap{out: &out}
		feed(tap, "hi\r\n$ "+promptOn, n)
		if !tap.prompting {
			t.Fatal("prompt not seen")
		}
		c := newCommand("ls -l\nid", 80, 24)
		start, end := marks(c, "3")
		tap.begin(c)
		// The echo has the marker as text, not as a sequence.
		feed(tap, " "+commandLine(c.id, c.text, "bash")+promptOff+"\r\n", n)
		if got := out.String(); got != "hi\r\n$ "+promptOn {
			t.Fatalf("size %d: echo shown: %q", n, got)
		}
		const body = "a\x1b[31mred\x1b[0m\x1b]0;title\a\x1b]7770;other;0\a\x1b\x1b[?25l\r\nb"
		feed(tap, start+body+end+"$ "+promptOn, n)
		if !c.ended() || c.exit != 3 {
			t.Fatalf("size %d: ended %v, exit %d", n, c.ended(), c.exit)
		}
		head, _, _ := tap.output(c)
		if string(head) != body {
			t.Errorf("size %d: output %q, want %q", n, head, body)
		}
		shown := strings.NewReplacer(end, "", promptOn, "").Replace(out.String())
		if want := "hi\r\n$ ls -l\r\n> id\r\n" + body + "$ "; shown != want {
			t.Errorf("size %d: shown %q, want %q", n, shown, want)
		}
	}
}

func TestTapPromptEndsCommand(t *testing.T) {
	tap := &shellTap{out: new(bytes.Buffer)}
	c := newCommand("sudo -i", 80, 24)
	start, end := marks(c, "0")
	tap.begin(c)
	tap.Write([]byte(start + "# " + promptOn + "later"))
	if head, _, _ := tap.output(c); !c.ended() || c.exit != -1 || string(head) != "# "+promptOn {
		t.Fatalf("ended %v, exit %d, output %q", c.ended(), c.exit, head)
	}
	// The marker of the outer shell comes when the inner one exits.
	tap.Write([]byte(end))
	if c.exit != -1 {
		t.Error("late end marker taken")
	}
}

func TestTapAbandon(t *testing.T) {
	var out bytes.Buffer
	tap := &shellTap{out: &out}
	c := newCommand("x", 80, 24)
	tap.begin(c)
	tap.Write([]byte("Password: "))
	if !tap.abandon(c) || out.String() != "Password: " {
		t.Fatalf("held output %q", out.String())
	}
	tap.Write([]byte("more"))
	if out.String() != "Password: more" {
		t.Fatalf("output after abandon %q", out.String())
	}
}

func TestLongOutput(t *testing.T) {
	tap := &shellTap{out: new(bytes.Buffer)}
	c := newCommand("x", 80, 24)
	start, end := marks(c, "0")
	tap.begin(c)
	tap.Write([]byte(start + "first\r\n"))
	line := []byte(strings.Repeat("ü", 30) + "\r\n")
	for range 100_000 {
		tap.Write(line)
	}
	tap.Write([]byte("last\r\n" + end))
	if len(c.tail) > 2*captureTail {
		t.Errorf("%d bytes kept", len(c.tail))
	}
	s := plainOutput(tap, c)
	if len(s) > maxOutput+100 || !strings.HasPrefix(s, "first\n") || !strings.HasSuffix(s, "\nlast") ||
		!strings.Contains(s, "bytes left out") || strings.ContainsRune(s, '�') {
		t.Errorf("%d bytes: %.40q … %q", len(s), s, s[len(s)-20:])
	}
}

func TestPlainOutput(t *testing.T) {
	tap := &shellTap{out: new(bytes.Buffer)}
	c := newCommand("x", 10, 5)
	c.add([]byte("\x1b[1;32mgreen\x1b[0m\r\n10%\r100%\r\nlonger than ten columns\r\n\r\nend\r\n"))
	if got, want := plainOutput(tap, c), "green\n100%\nlonger than ten columns\n\nend"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPromptTrimmed(t *testing.T) {
	for _, c := range []struct {
		out  string
		exit int
		want string
	}{
		{"a\r\n^C\r\nme@nas:/tmp> ", -1, "a\n^C"},
		{"\x1b[1mroot\x1b[0m:~# " + promptOn, -1, ""},
		{"a\r\n~ % \x1b[20C12:30\x1b[25D" + promptOn, -1, "a"}, // a right prompt
		{"a\r\n" + promptOn, -1, "a"},                          // announced before it is shown
		{"a\r\nb>\r\n", -1, "a\nb>"},                           // a whole line is output
		{"a\r\nno newline", -1, "a\nno newline"},
		{"a\r\n100%", 0, "a\n100%"}, // no prompt before the end marker
	} {
		cmd := newCommand("x", 80, 24)
		cmd.add([]byte(c.out))
		cmd.exit = c.exit
		close(cmd.done)
		if got := plainOutput(&shellTap{}, cmd); got != c.want {
			t.Errorf("%q: got %q, want %q", c.out, got, c.want)
		}
	}
}

func TestCommandLine(t *testing.T) {
	l := commandLine("id", "echo 'a\\b'!\t\nü", "zsh")
	if !strings.Contains(l, `'echo \0047a\0134b\0047\0041\0011\0012\0303\0274'`) {
		t.Errorf("line %q", l)
	}
	for _, b := range []byte(l) {
		if b < 0x20 || b >= 0x7f {
			t.Fatalf("byte %#x in %q", b, l)
		}
	}
	if got := shownCommand("a\x1b[2Jb\tc\n"); got != "a\\x1b[2Jb c\r\n" {
		t.Errorf("shown %q", got)
	}
}
