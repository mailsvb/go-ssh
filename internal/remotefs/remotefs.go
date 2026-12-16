// Package remotefs finds the working directory of the interactive shell on
// the SSH server and lists it, using a hidden helper session on the same
// connection. Nothing is typed into the user's shell.
package remotefs

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

//go:embed probe.sh
var probeScript string

// Command is the remote command the probe script is fed to on stdin.
// exec makes the server's per-connection process the script's parent, and
// reading the script from stdin avoids quoting for the user's login shell.
const Command = "exec /bin/sh -s"

// MaxEntries is the default limit of entries per listing.
const MaxEntries = 5000

// Kind is the type of a directory entry.
type Kind byte

const (
	KindFile    Kind = 'f'
	KindExec    Kind = 'x'
	KindDir     Kind = 'd'
	KindLink    Kind = 'l' // symlink to a file, or dangling
	KindLinkDir Kind = 'L' // symlink to a directory
	KindOther   Kind = 'o' // socket, fifo, device …
)

// IsDir reports whether the entry can be entered like a directory.
func (k Kind) IsDir() bool { return k == KindDir || k == KindLinkDir }

// IsLink reports whether the entry is a symbolic link.
func (k Kind) IsLink() bool { return k == KindLink || k == KindLinkDir }

// Entry is one item of a listing.
type Entry struct {
	Name     string
	Kind     Kind
	Writable bool // the user the probe ran as (login user or root) may write it
}

// Editable reports whether the entry is a file the user may change in place
// (a link to a file counts; a dangling link fails when it is opened).
func (e Entry) Editable() bool {
	return e.Writable && (e.Kind == KindFile || e.Kind == KindExec || e.Kind == KindLink)
}

// Hidden reports whether the name starts with a dot.
func (e Entry) Hidden() bool { return strings.HasPrefix(e.Name, ".") }

// Source says how the directory was found.
type Source string

const (
	SourceShell Source = "shell" // the shell's own cwd, read from the server OS
	SourceOSC7  Source = "osc7"  // last directory the shell reported via OSC 7
	SourceHome  Source = "home"  // nothing worked; the user's home directory
)

// Mode selects how much work a probe does.
type Mode int

const (
	ModeList Mode = iota // directory and its entries
	ModeCWD              // directory only
)

// Hint carries what the caller already knows.
type Hint struct {
	PID int    // shell process found by an earlier probe, 0 if unknown
	Dir string // directory last reported by the shell via OSC 7
	Max int    // entry limit, 0 = MaxEntries
}

// Result is the outcome of a probe.
type Result struct {
	Dir       string
	Home      string
	Source    Source
	PID       int
	Root      bool // the terminal is in a root shell the (non-root) login user started
	RPID      int  // that root shell's process, when Root
	Listed    bool // Entries is valid (ModeList and the directory was readable)
	Entries   []Entry
	Truncated bool
}

// DirError reports a directory that could not be listed.
type DirError struct {
	Dir    string
	Reason string // "missing", "denied" or "unreadable"
}

func (e *DirError) Error() string {
	switch e.Reason {
	case "missing":
		return "directory no longer exists"
	case "denied", "unreadable":
		return "permission denied"
	}
	return "cannot list directory: " + e.Reason
}

// Execer runs a command on the server; *sshclient.Client implements it.
type Execer interface {
	Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error
}

// Probe finds the shell's directory and, in ModeList, lists it. onDir (may
// be nil) is called from the calling goroutine as soon as the directory is
// known, before the listing has arrived.
func Probe(ctx context.Context, ex Execer, h Hint, mode Mode, onDir func(Result)) (Result, error) {
	pr, pw := io.Pipe()
	errc := make(chan error, 1)
	go func() {
		err := ex.Exec(ctx, Command, strings.NewReader(Script(h, mode)), pw)
		pw.CloseWithError(err)
		errc <- err
	}()
	res, perr := parse(pr, onDir)
	pr.Close()
	if err := <-errc; err != nil {
		return res, err
	}
	return res, perr
}

// Program is what has the interactive shell's terminal.
type Program struct {
	// Name is the program in the foreground: the shell itself while it
	// shows its prompt, "bash script" for a shell that runs a script, "?"
	// for a program that cannot be told. It is "" if the server does not say.
	Name string
	PID  int // the foreground process
	// ShellPID is the login shell, to be passed to the next call.
	ShellPID int
}

// Foreground finds the program in the foreground of the interactive shell's
// terminal. shellPID is the shell's process if known from an earlier call,
// else 0.
func Foreground(ctx context.Context, ex Execer, shellPID int) (Program, error) {
	var out bytes.Buffer
	if err := ex.Exec(ctx, Command, strings.NewReader(script(Hint{PID: shellPID}, "fg")), &out); err != nil {
		return Program{}, err
	}
	var p Program
	for line := range strings.Lines(out.String()) {
		switch key, val, _ := strings.Cut(strings.TrimSpace(line), " "); key {
		case "@pid":
			p.ShellPID, _ = strconv.Atoi(val)
		case "@fgpid":
			p.PID, _ = strconv.Atoi(val)
		case "@fg":
			p.Name = val
		}
	}
	return p, nil
}

// Script returns the probe script with the hint variables set.
func Script(h Hint, mode Mode) string {
	if mode == ModeCWD {
		return script(h, "cwd")
	}
	return script(h, "list")
}

func script(h Hint, mode string) string {
	max := h.Max
	if max <= 0 {
		max = MaxEntries
	}
	pid := ""
	if h.PID > 0 {
		pid = strconv.Itoa(h.PID)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "GOSSH_PID=%s\nGOSSH_HINT=%s\nGOSSH_MODE=%s\nGOSSH_MAX=%d\n",
		ShellQuote(pid), ShellQuote(h.Dir), mode, max)
	b.WriteString(probeScript)
	return b.String()
}

// ShellQuote quotes s for a POSIX shell (and fish, csh as long as s has no
// line breaks).
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// parse reads the probe output until EOF.
func parse(r io.Reader, onDir func(Result)) (Result, error) {
	var res Result
	br := bufio.NewReader(r)
	var dirErr error
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				if res.Dir == "" {
					return res, errors.New("no answer from the server")
				}
				return res, dirErr
			}
			return res, err
		}
		key, val, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		switch key {
		case "@pid":
			res.PID, _ = strconv.Atoi(val)
		case "@src":
			res.Source = Source(val)
		case "@root":
			res.Root = val == "1"
		case "@rpid":
			res.RPID, _ = strconv.Atoi(val)
		case "@home":
			res.Home = val
		case "@cwd":
			res.Dir = val
			if onDir != nil {
				onDir(res)
			}
		case "@err":
			dirErr = &DirError{Dir: res.Dir, Reason: val}
		case "@ls":
			res.Listed = true
			return res, readEntries(br, &res)
		}
	}
}

func readEntries(br *bufio.Reader, res *Result) error {
	for {
		rec, err := br.ReadString(0)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		rec = strings.TrimSuffix(rec, "\x00")
		if rec == "T" {
			res.Truncated = true
			continue
		}
		if len(rec) < 3 {
			continue
		}
		res.Entries = append(res.Entries, Entry{Kind: Kind(rec[0]), Writable: rec[1] == 'w', Name: rec[2:]})
	}
	Sort(res.Entries)
	return nil
}

// Sort orders entries like a file browser: directories first, then by
// name ignoring case.
func Sort(es []Entry) {
	slices.SortFunc(es, func(a, b Entry) int {
		if ad, bd := a.Kind.IsDir(), b.Kind.IsDir(); ad != bd {
			if ad {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}
