package conn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"go-ssh/internal/remotefs"
	"go-ssh/internal/term"
)

// Errors of Run, Wait and Interrupt.
var (
	ErrNoShell   = errors.New("the terminal of this connection is not open yet")
	ErrBusy      = errors.New("another command is still running in this terminal")
	ErrNoCommand = errors.New("no command is running in this terminal")
	ErrNoStart   = errors.New("the shell did not start the command")
)

// ForegroundError is returned by Run when a program other than a shell
// waiting for a command has the terminal.
type ForegroundError struct{ Program string }

func (e *ForegroundError) Error() string {
	if e.Program == "?" {
		return "another program is running in the terminal; the command was not typed"
	}
	return fmt.Sprintf("%q is running in the terminal; the command was not typed", e.Program)
}

// MaxCommandLen is the longest command Run takes, in bytes.
const MaxCommandLen = 32 << 10

// Output longer than maxOutput bytes is cut in the middle; outputHead bytes
// of its start stay.
const (
	maxOutput  = 100 << 10
	outputHead = 30 << 10
)

// Variables for tests.
var (
	foregroundTimeout = 5 * time.Second
	startTimeout      = 5 * time.Second
	// clearWait is how long the echo of clearing the input line may take.
	clearWait = 100 * time.Millisecond
	// idlePoll is how often a shell that does not announce its prompt is
	// checked for being back at it.
	idlePoll = 2 * time.Second
)

// shells are the programs Run types commands into.
var shells = []string{"sh", "bash", "zsh", "dash", "ash", "ksh", "mksh", "yash", "fish"}

// RunState says how far a command is.
type RunState string

const (
	// RunExited: the command has ended and its exit status is known.
	RunExited RunState = "exited"
	// RunRunning: it still runs; Wait waits on.
	RunRunning RunState = "running"
	// RunPrompt: the terminal shows a prompt again, but the command did not
	// report an exit status: it was interrupted, or it started another shell
	// or a program with a prompt of its own.
	RunPrompt RunState = "prompt"
)

// RunResult is what is known about a command.
type RunResult struct {
	Command string
	State   RunState
	// ExitCode is only valid in RunExited.
	ExitCode int
	// Output is what the command has written so far, as plain text. In
	// RunPrompt it is without the prompt, if that can be told.
	Output string
}

// Run types cmd into the interactive shell, as if the user had entered it,
// and waits up to wait for it to end. It runs in the user's session: cd and
// variables last, and the user sees the command and its output. What was
// typed at the prompt but not entered is cleared.
//
// One command runs at a time, others fail with ErrBusy. A command that
// takes longer goes on, also when ctx ends; see Wait and Interrupt.
func (cn *Conn) Run(ctx context.Context, cmd string, wait time.Duration) (RunResult, error) {
	if strings.TrimSpace(cmd) == "" {
		return RunResult{}, errors.New("the command is empty")
	}
	if strings.ContainsRune(cmd, 0) {
		return RunResult{}, errors.New("the command contains a NUL byte")
	}
	if len(cmd) > MaxCommandLen {
		return RunResult{}, fmt.Errorf("the command is longer than %d bytes; upload it as a script instead", MaxCommandLen)
	}
	cn.mu.Lock()
	sh, tap := cn.shell, cn.tap
	switch {
	case cn.closed:
		cn.mu.Unlock()
		return RunResult{}, ErrClosed
	case sh == nil:
		cn.mu.Unlock()
		return RunResult{}, ErrNoShell
	case cn.starting || cn.last != nil && !cn.last.ended():
		cn.mu.Unlock()
		return RunResult{}, ErrBusy
	}
	cn.starting = true
	cn.mu.Unlock()

	c, err := cn.startCommand(ctx, sh, tap, cmd)
	cn.mu.Lock()
	cn.starting = false
	if err == nil {
		cn.last = c
	}
	cn.mu.Unlock()
	if err != nil {
		return RunResult{}, err
	}
	return cn.Wait(ctx, wait)
}

// shellIO is the part of sshclient.Shell that commands need.
type shellIO interface {
	io.Writer
	Size() (cols, rows int)
}

func (cn *Conn) startCommand(ctx context.Context, sh shellIO, tap *shellTap, text string) (*command, error) {
	// Never type into an editor or a password prompt. A server that cannot
	// tell what runs (no ps, no second channel) gets the benefit of the doubt.
	fg := cn.foreground(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fg.Name != "" && !slices.Contains(shells, fg.Name) {
		return nil, &ForegroundError{Program: fg.Name}
	}

	// Ctrl-U: clear what the user has typed so far.
	if _, err := sh.Write([]byte{0x15}); err != nil {
		return nil, err
	}
	time.Sleep(clearWait)

	cols, rows := sh.Size()
	c := newCommand(text, cols, rows)
	line := commandLine(c.id, text, fg.Name)
	tap.begin(c)
	tap.mu.Lock()
	if tap.prompting {
		// As a paste, so no completion or bracket pairing gets in the way.
		line = "\x1b[200~" + line + "\x1b[201~"
	}
	tap.mu.Unlock()
	if _, err := io.WriteString(sh, line+"\r"); err != nil {
		tap.abandon(c)
		return nil, err
	}
	// From here on the line is typed: ctx does not matter until the shell
	// has reacted.
	t := time.NewTimer(startTimeout)
	defer t.Stop()
	select {
	case <-c.started:
	case <-cn.done:
		return nil, ErrClosed
	case <-t.C:
		if tap.abandon(c) {
			if fg.Name != "" {
				// The shell may wait for the rest of a line that did not
				// arrive whole.
				sh.Write([]byte{0x03})
			}
			return nil, ErrNoStart
		}
	}
	go cn.watch(tap, c, fg.PID)
	return c, nil
}

// foreground is remotefs.Foreground with a time limit; it remembers the
// shell's process. The result is empty if it cannot be found out.
func (cn *Conn) foreground(ctx context.Context) remotefs.Program {
	ctx, cancel := context.WithTimeout(ctx, foregroundTimeout)
	defer cancel()
	cn.mu.Lock()
	pid := cn.shellPID
	cn.mu.Unlock()
	p, err := remotefs.Foreground(ctx, cn, pid)
	if err != nil {
		return remotefs.Program{}
	}
	cn.mu.Lock()
	cn.shellPID = p.ShellPID
	cn.mu.Unlock()
	return p
}

// watch notices the end of a command that did not get to its end marker, as
// after Ctrl-C in some shells or when it started another shell. Most shells
// announce their prompt, which the tap sees; for others it looks whether a
// shell waits in the foreground. shellPID is the shell that runs c.
func (cn *Conn) watch(tap *shellTap, c *command, shellPID int) {
	tick := time.NewTicker(idlePoll)
	defer tick.Stop()
	var idleSince time.Time // c.last when a shell was first seen waiting
	for {
		select {
		case <-c.done:
			return
		case <-cn.done:
			return
		case <-tick.C:
		}
		tap.mu.Lock()
		says, last := tap.saysPrompt, c.last
		tap.mu.Unlock()
		if time.Since(last) < idlePoll/2 {
			idleSince = time.Time{}
			continue
		}
		fg := cn.foreground(context.Background())
		switch {
		case fg.Name == "":
			return // the server cannot tell
		case !slices.Contains(shells, fg.Name), says && fg.PID == shellPID:
			// A program, or a builtin such as read: the shell would have
			// announced its prompt.
			idleSince = time.Time{}
		case idleSince.Equal(last):
			tap.finishQuiet(c, last)
		default:
			idleSince = last
		}
	}
}

func (c *command) ended() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Wait waits up to wait for the command started last by Run and returns
// what is known about it. After its end, the result stays available until the
// next Run.
func (cn *Conn) Wait(ctx context.Context, wait time.Duration) (RunResult, error) {
	cn.mu.Lock()
	c, tap := cn.last, cn.tap
	cn.mu.Unlock()
	if c == nil {
		return RunResult{}, ErrNoCommand
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-c.done:
	case <-cn.done:
	case <-t.C:
	case <-ctx.Done():
		return RunResult{}, ctx.Err()
	}
	res := RunResult{Command: c.text, State: RunRunning, Output: plainOutput(tap, c)}
	if !c.ended() {
		select {
		case <-cn.done:
			return res, ErrClosed
		default:
			return res, nil
		}
	}
	if c.exit < 0 {
		res.State = RunPrompt
	} else {
		res.State, res.ExitCode = RunExited, c.exit
	}
	return res, nil
}

// Interrupt presses Ctrl-C while a command of Run is running, and waits up
// to wait for it to end.
func (cn *Conn) Interrupt(ctx context.Context, wait time.Duration) (RunResult, error) {
	cn.mu.Lock()
	c, sh := cn.last, cn.shell
	cn.mu.Unlock()
	if c == nil || c.ended() {
		return RunResult{}, ErrNoCommand
	}
	if _, err := sh.Write([]byte{0x03}); err != nil {
		return RunResult{}, err
	}
	return cn.Wait(ctx, wait)
}

// SendKeys types text and then presses keys (see KeyNames) while a command of
// Run is running, and waits up to wait for it to end. Nothing is sent if a key
// is unknown.
func (cn *Conn) SendKeys(ctx context.Context, text string, keys []string, wait time.Duration) (RunResult, error) {
	cn.mu.Lock()
	c, sh, tap := cn.last, cn.shell, cn.tap
	cn.mu.Unlock()
	if c == nil || c.ended() {
		if _, err := encodeKeys(text, keys, false); err != nil {
			return RunResult{}, err
		}
		return RunResult{}, ErrNoCommand
	}
	em := replay(tap, c)
	var s term.Snapshot
	em.Snapshot(&s, 0)
	em.Close()
	b, err := encodeKeys(text, keys, s.AppCursor)
	if err != nil {
		return RunResult{}, err
	}
	if _, err := sh.Write(b); err != nil {
		return RunResult{}, err
	}
	return cn.Wait(ctx, wait)
}

// Running reports whether a command of Run is under way.
func (cn *Conn) Running() bool {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	return cn.starting || cn.last != nil && !cn.last.ended()
}

// plainOutput renders the output of c the way a terminal shows it, which
// resolves colors, carriage returns and cursor movement, and returns the text.
func plainOutput(tap *shellTap, c *command) string {
	em := replay(tap, c)
	defer em.Close()
	var b strings.Builder
	em.WriteText(&b)
	out := strings.TrimRight(b.String(), "\n")
	if c.ended() && c.exit < 0 && atPrompt(em) {
		out = strings.TrimRight(out[:strings.LastIndexByte(out, '\n')+1], "\n")
	}
	return cutMiddle(out)
}

// replay returns a terminal that has shown the output of c. Close it.
func replay(tap *shellTap, c *command) *term.Terminal {
	head, tail, cut := tap.output(c)
	em := term.New(io.Discard, max(c.cols, 1), max(c.rows, 1))
	em.Write(head)
	if cut > 0 {
		// End a sequence that was cut, and its colors.
		fmt.Fprintf(em, "\x1b\\\x1b[0m\r\n[… %d bytes left out …]\r\n", cut)
	}
	em.Write(tail)
	return em
}

// atPrompt reports whether the cursor is behind what looks like a shell
// prompt. Only the text left of it counts: some shells show more on the right.
func atPrompt(em *term.Terminal) bool {
	var s term.Snapshot
	em.Snapshot(&s, 0)
	var left strings.Builder
	for x := range s.CursorX {
		left.WriteString(s.At(x, s.CursorY).Text())
	}
	line := strings.TrimRight(left.String(), " ")
	for _, end := range []string{"$", "#", "%", ">", "❯", "➜", "λ"} {
		if strings.HasSuffix(line, end) {
			return true
		}
	}
	return false
}

// cutMiddle shortens s to about maxOutput bytes, whole lines if possible.
func cutMiddle(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	head, tail := s[:outputHead], s[len(s)-(maxOutput-outputHead):]
	if i := strings.LastIndexByte(head, '\n'); i > outputHead/2 {
		head = head[:i]
	}
	if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)/2 {
		tail = tail[i+1:]
	}
	// A cut within a character leaves parts of it.
	head = strings.ToValidUTF8(head, "")
	tail = strings.ToValidUTF8(tail, "")
	return fmt.Sprintf("%s\n[… %d bytes left out …]\n%s", head, len(s)-len(head)-len(tail), tail)
}
