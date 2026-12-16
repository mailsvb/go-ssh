package conn

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// markerOSC is the number of the private OSC sequence that marks where the
// output of a command typed by Run starts and ends:
//
//	ESC ] 7770 ; id ; S BEL    the command starts
//	ESC ] 7770 ; id ; 0 BEL    it ended, with this exit status
//
// Terminals ignore sequences they do not know.
const markerOSC = "7770"

// Sequences a shell's line editor sends when it starts and stops reading a
// command line (bracketed paste mode).
const (
	promptOn  = "\x1b[?2004h"
	promptOff = "\x1b[?2004l"
)

const (
	// The first captureHead and the last captureTail bytes of a command's
	// output are kept.
	captureHead = 256 << 10
	captureTail = 768 << 10
	// maxSeq bounds an escape sequence looked at; longer ones are output.
	maxSeq = 64
)

// shellTap sits between the interactive shell and the terminal that shows
// it. It passes everything on and, while a command typed by Run is under
// way, picks out its output.
type shellTap struct {
	out io.Writer

	mu  sync.Mutex
	seq []byte   // start of an escape sequence that may be one of ours
	cmd *command // the command under way, nil if none
	// hold keeps back the echo of the line typed for cmd until cmd starts.
	hold bool
	held []byte
	// prompting is set while the shell's line editor reads a line, as far
	// as it says so; saysPrompt is set once it has said so.
	prompting, saysPrompt bool
}

// command is one command typed into the shell.
type command struct {
	id, text   string
	cols, rows int
	started    chan struct{} // closed when its output starts
	done       chan struct{} // closed when it has ended

	// Guarded by shellTap.mu until done is closed.
	running    bool // started and not done
	head, tail []byte
	cut        int64 // bytes left out between head and tail
	last       time.Time
	exit       int // -1 if not known
}

func newCommand(text string, cols, rows int) *command {
	b := make([]byte, 8)
	rand.Read(b) // never fails
	return &command{id: hex.EncodeToString(b), text: text, cols: cols, rows: rows, exit: -1,
		started: make(chan struct{}), done: make(chan struct{})}
}

// add keeps p, dropping bytes from the middle of a long output.
func (c *command) add(p []byte) {
	if len(p) == 0 {
		return
	}
	c.last = time.Now()
	if n := min(captureHead-len(c.head), len(p)); n > 0 {
		c.head = append(c.head, p[:n]...)
		p = p[n:]
	}
	c.tail = append(c.tail, p...)
	if len(c.tail) > 2*captureTail {
		c.trim()
	}
}

// trim cuts the tail to captureTail bytes.
func (c *command) trim() {
	if over := len(c.tail) - captureTail; over > 0 {
		c.cut += int64(over)
		c.tail = append(c.tail[:0], c.tail[over:]...)
	}
}

// Write passes shell output on to the terminal.
func (t *shellTap) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(p)
	from := 0     // first byte not yet passed on
	capFrom := -1 // first byte of p not yet given to the command
	if t.capturing() {
		capFrom = 0
	}
	// Bytes of a sequence are not given to the command before it is known
	// that the sequence is not the end marker.
	flushCap := func(to int) {
		if capFrom >= 0 && to > capFrom {
			t.cmd.add(p[capFrom:to])
		}
	}
	for i, c := range p {
		if len(t.seq) == 0 {
			if c == 0x1b {
				flushCap(i)
				if capFrom >= 0 {
					capFrom = i + 1
				}
				t.seq = append(t.seq, c)
			}
			continue
		}
		if capFrom >= 0 {
			capFrom = i + 1
		}
		if c == 0x1b { // a new one
			t.dropSeq()
			t.seq = append(t.seq, c)
			continue
		}
		t.seq = append(t.seq, c)
		switch verdict, val := t.match(); verdict {
		case seqMore:
		case seqOther:
			t.dropSeq()
		case seqPromptOn:
			t.dropSeq()
			t.prompting, t.saysPrompt = true, true
			if t.capturing() {
				// The shell asks for the next command without having run
				// the end marker: the command was interrupted, or it is a
				// program with a prompt of its own, such as another shell.
				t.finish(-1)
				capFrom = -1
			}
		case seqPromptOff:
			t.dropSeq()
			t.prompting = false
		case seqStart:
			t.seq = t.seq[:0]
			if t.cmd.running {
				break
			}
			if t.hold {
				// In place of the echo, show the command alone.
				t.hold, t.held = false, nil
				if _, err := io.WriteString(t.out, shownCommand(t.cmd.text)); err != nil {
					return 0, err
				}
				from = i + 1
			}
			t.cmd.running, t.cmd.last = true, time.Now()
			close(t.cmd.started)
			capFrom = i + 1
		case seqEnd:
			t.seq = t.seq[:0]
			if t.cmd.running {
				t.finish(val)
				capFrom = -1
			}
		}
	}
	flushCap(n)
	if t.hold {
		t.held = append(t.held, p[from:]...)
		return n, nil
	}
	if from < n {
		if _, err := t.out.Write(p[from:]); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// capturing reports whether output belongs to a command.
func (t *shellTap) capturing() bool { return t.cmd != nil && t.cmd.running }

// dropSeq gives up on the sequence looked at: it is output like any other.
func (t *shellTap) dropSeq() {
	if t.capturing() {
		t.cmd.add(t.seq)
	}
	t.seq = t.seq[:0]
}

type seqKind int

const (
	seqMore  seqKind = iota // may still become one of the others
	seqOther                // none of ours
	seqPromptOn
	seqPromptOff
	seqStart
	seqEnd
)

// match looks at the sequence read so far. val is the exit status of seqEnd.
func (t *shellTap) match() (kind seqKind, val int) {
	s := string(t.seq)
	switch {
	case s == promptOn:
		return seqPromptOn, 0
	case s == promptOff:
		return seqPromptOff, 0
	case strings.HasPrefix(promptOn, s), strings.HasPrefix(promptOff, s):
		return seqMore, 0
	case t.cmd == nil:
		return seqOther, 0
	}
	prefix := "\x1b]" + markerOSC + ";" + t.cmd.id + ";"
	if strings.HasPrefix(prefix, s) {
		return seqMore, 0
	}
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok || len(s) > maxSeq {
		return seqOther, 0
	}
	rest, ended := strings.CutSuffix(rest, "\a")
	if !ended {
		return seqMore, 0
	}
	if rest == "S" {
		return seqStart, 0
	}
	if n, err := strconv.Atoi(rest); err == nil {
		return seqEnd, n
	}
	return seqOther, 0
}

// begin makes c the command under way and holds output back from now on.
func (t *shellTap) begin(c *command) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cmd, t.hold, t.held = c, true, nil
}

// abandon gives up on c if it has not started, and shows what was held
// back. It reports whether it did.
func (t *shellTap) abandon(c *command) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cmd != c || c.running {
		return false
	}
	t.cmd = nil
	close(c.done)
	held := t.held
	t.hold, t.held = false, nil
	if len(held) > 0 {
		t.out.Write(held)
	}
	return true
}

// finish ends the command under way; t.mu is held.
func (t *shellTap) finish(exit int) {
	c := t.cmd
	t.cmd = nil
	c.running, c.exit = false, exit
	close(c.done)
}

// finishQuiet ends c without an exit status if it is still under way and
// has written nothing since last.
func (t *shellTap) finishQuiet(c *command, last time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cmd == c && c.running && c.last.Equal(last) {
		t.finish(-1)
	}
}

// output copies what c has written so far.
func (t *shellTap) output(c *command) (head, tail []byte, cut int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c.trim()
	return bytes.Clone(c.head), bytes.Clone(c.tail), c.cut
}

// shownCommand is how a command is shown behind the prompt. Control
// characters are left out, so a command cannot hide what it does.
func shownCommand(text string) string {
	var b strings.Builder
	for i, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if i > 0 {
			b.WriteString("\r\n> ")
		}
		for _, r := range line {
			switch {
			case r == '\t':
				b.WriteByte(' ')
			case r < 0x20, r >= 0x7f && r < 0xa0:
				fmt.Fprintf(&b, "\\x%02x", r)
			default:
				b.WriteRune(r)
			}
		}
	}
	b.WriteString("\r\n")
	return b.String()
}

// commandLine is the line typed to run text in the interactive shell:
// between two markers and through eval, so it runs in the shell itself, where
// cd and variables last. Anything that is special to a line editor or
// within quotes is sent as an octal escape, so the line is plain ASCII. The
// leading blank keeps it out of the history of shells set up that way.
func commandLine(id, text, shell string) string {
	var enc strings.Builder
	for i := 0; i < len(text); i++ {
		if c := text[i]; c < 0x20 || c >= 0x7f || c == '\'' || c == '\\' || c == '!' {
			fmt.Fprintf(&enc, `\0%03o`, c)
		} else {
			enc.WriteByte(c)
		}
	}
	mark := func(v string) string {
		return `printf '\033]` + markerOSC + ";" + id + ";" + v + `\007'`
	}
	if shell == "fish" {
		return " " + mark("S") + "; eval (printf '%b' '" + enc.String() + "' | string collect); " + mark("%s") + " $status"
	}
	return " " + mark("S") + `; eval "$(printf '%b' '` + enc.String() + `')"; ` + mark("%s") + ` "$?"`
}
