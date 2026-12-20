//go:build !windows

package conn

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go-ssh/internal/sshclient/sshtest"
)

func init() { idlePoll, startTimeout = 500*time.Millisecond, 2*time.Second }

// screen collects what the terminal shows.
type screen struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *screen) waitFor(t *testing.T, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(s.String(), text); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%q not shown: %q", text, s.String())
		}
	}
}

// openShell connects to a server with a real shell on a terminal.
func openShell(t *testing.T, shell ...string) (*Conn, *screen) {
	t.Helper()
	if _, err := exec.LookPath(shell[0]); err != nil {
		t.Skip(shell[0] + " is not installed")
	}
	home := t.TempDir()
	srv := sshtest.NewWith(t, sshtest.Options{Password: "pw", LocalShell: true, Shell: shell,
		Env: []string{"HOME=" + home, "ZDOTDIR=" + home, "HISTFILE=/dev/null", "PS1=READY$ ", "PROMPT=READY$ ", "BASH_SILENCE_DEPRECATION_WARNING=1"}})
	cn := dial(t, srv, "pw")
	s := &screen{}
	if _, err := cn.Shell(100, 30, s); err != nil {
		t.Fatal(err)
	}
	if shell[0] == "fish" {
		time.Sleep(2 * time.Second)
	} else {
		s.waitFor(t, "READY$ ")
	}
	return cn, s
}

func TestRunInShells(t *testing.T) {
	for _, shell := range [][]string{{"bash", "--norc"}, {"zsh", "-f"}, {"dash"}, {"sh"}, {"ksh"}, {"fish"}} {
		t.Run(shell[0], func(t *testing.T) {
			ctx := context.Background()
			cn, scr := openShell(t, shell...)
			fish := shell[0] == "fish"
			run := func(cmd string) RunResult {
				t.Helper()
				r, err := cn.Run(ctx, cmd, 10*time.Second)
				if err != nil {
					t.Fatalf("%q: %v\nscreen: %q", cmd, err, scr.String())
				}
				return r
			}
			expect := func(cmd, out string, code int) {
				t.Helper()
				if r := run(cmd); r.State != RunExited || r.Output != out || r.ExitCode != code {
					t.Fatalf("%q: %+v, want %q and %d\nscreen: %q", cmd, r, out, code, scr.String())
				}
			}

			dir, _ := filepath.EvalSymlinks(t.TempDir())
			expect("cd '"+dir+"'", "", 0)
			expect("pwd", dir, 0)
			if fish {
				expect("set X \"it's ü\"", "", 0)
			} else {
				expect("X=\"it's ü\"", "", 0)
			}
			expect("echo \"$X\"\nprintf '%s\\n' 'a\\b!'\t# comment", "it's ü\na\\b!", 0)
			expect("sh -c 'echo out; echo err >&2; exit 7'", "out\nerr", 7)
			if strings.Contains(scr.String(), "eval") {
				t.Errorf("wrapper shown: %q", scr.String())
			}
			if !strings.Contains(scr.String(), "pwd\r\n"+dir) {
				t.Errorf("command and output not shown: %q", scr.String())
			}

			// Text the user has typed but not entered does not run.
			cn.shell.Write([]byte("echo half"))
			time.Sleep(100 * time.Millisecond)
			expect("echo whole", "whole", 0)

			// A syntax error must not block the terminal.
			if r := run("for"); r.State == RunRunning || r.Output == "" {
				t.Errorf("syntax error: %+v", r)
			}
			expect("echo after", "after", 0)

			// Longer than the wait, then interrupted.
			r, err := cn.Run(ctx, "echo begin; sleep 30", 500*time.Millisecond)
			if err != nil || r.State != RunRunning || r.Output != "begin" || !cn.Running() {
				t.Fatalf("long command: %+v, %v", r, err)
			}
			if _, err := cn.Run(ctx, "echo no", time.Second); !errors.Is(err, ErrBusy) {
				t.Errorf("second command: %v", err)
			}
			if r, err = cn.Interrupt(ctx, 15*time.Second); err != nil || r.State == RunRunning || strings.Contains(r.Output, "READY") {
				t.Fatalf("interrupt: %+v, %v", r, err)
			}
			if _, err := cn.Interrupt(ctx, time.Second); !errors.Is(err, ErrNoCommand) {
				t.Errorf("second interrupt: %v", err)
			}
			expect("echo again", "again", 0)

			r, err = cn.Run(ctx, "sleep 1; echo late", 100*time.Millisecond)
			if err != nil || r.State != RunRunning {
				t.Fatalf("%+v, %v", r, err)
			}
			for range 2 { // the result can be read again
				if r, err = cn.Wait(ctx, 10*time.Second); err != nil || r.State != RunExited || r.Output != "late" {
					t.Fatalf("wait: %+v, %v", r, err)
				}
			}

			// A builtin that waits for input has not ended.
			if shell[0] == "zsh" {
				if r, err := cn.Run(ctx, "read x", 3*time.Second); err != nil || r.State != RunRunning {
					t.Fatalf("read: %+v, %v", r, err)
				}
				cn.shell.Write([]byte("typed\r"))
				if r, err := cn.Wait(ctx, 5*time.Second); err != nil || r.State != RunExited {
					t.Fatalf("read after input: %+v, %v", r, err)
				}
			}

			// A shell within the shell.
			if !fish {
				if r := run("sh"); r.State != RunPrompt || strings.Contains(r.Output, "READY") {
					t.Fatalf("nested shell: %+v", r)
				}
				expect("echo $((6*7))", "42", 0)
				cn.shell.Write([]byte("exit\r"))
				time.Sleep(300 * time.Millisecond)
				expect("pwd", dir, 0)
			}
		})
	}
}

func TestRunRefusesPrograms(t *testing.T) {
	ctx := context.Background()
	cn, scr := openShell(t, "bash", "--norc")
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, []byte("untouched\n"), 0o644)
	cn.shell.Write([]byte("vi '" + file + "'\r"))
	scr.waitFor(t, "untouched")
	time.Sleep(500 * time.Millisecond) // the rest of the screen
	before := len(scr.String())
	var fe *ForegroundError
	if _, err := cn.Run(ctx, "echo x", time.Second); !errors.As(err, &fe) || !strings.HasPrefix(fe.Program, "vi") {
		t.Fatalf("with vi open: %v", err)
	}
	if len(scr.String()) != before {
		t.Error("something was typed into vi")
	}
	cn.shell.Write([]byte("\x1b:q!\r"))
	time.Sleep(300 * time.Millisecond)

	// A script's shell does not wait for a command.
	cn.shell.Write([]byte("sh -c 'read x; echo got $x'\r"))
	time.Sleep(300 * time.Millisecond)
	if _, err := cn.Run(ctx, "echo x", time.Second); !errors.As(err, &fe) {
		t.Fatalf("with a script waiting: %v", err)
	}
	cn.shell.Write([]byte("\r"))
	time.Sleep(300 * time.Millisecond)
	// A background job does not matter.
	if r, err := cn.Run(ctx, "sleep 20 & echo ok", 5*time.Second); err != nil || !strings.Contains(r.Output, "ok") {
		t.Fatalf("%+v, %v", r, err)
	}
	if r, err := cn.Run(ctx, "kill $!; echo fine", 5*time.Second); err != nil || !strings.Contains(r.Output, "fine") {
		t.Fatalf("%+v, %v", r, err)
	}
}

func TestRunErrors(t *testing.T) {
	ctx := context.Background()
	srv := sshtest.NewWith(t, sshtest.Options{Password: "pw"})
	cn := dial(t, srv, "pw")
	if _, err := cn.Run(ctx, "x", time.Second); !errors.Is(err, ErrNoShell) {
		t.Errorf("no shell: %v", err)
	}
	if _, err := cn.Wait(ctx, 0); !errors.Is(err, ErrNoCommand) {
		t.Errorf("no command: %v", err)
	}
	for _, bad := range []string{" \n", "a\x00b", strings.Repeat("x", MaxCommandLen+1)} {
		if _, err := cn.Run(ctx, bad, 0); err == nil {
			t.Errorf("%.10q accepted", bad)
		}
	}

	// A "shell" that only echoes never starts the command.
	scr := &screen{}
	if _, err := cn.Shell(80, 24, scr); err != nil {
		t.Fatal(err)
	}
	scr.waitFor(t, "welcome")
	if _, err := cn.Run(ctx, "hello", time.Second); !errors.Is(err, ErrNoStart) {
		t.Errorf("echo shell: %v", err)
	}
	if !strings.Contains(scr.String(), "printf") {
		t.Error("held output lost")
	}
	if cn.Running() {
		t.Error("still running")
	}

	// The UI closes the connection when the shell ends.
	cn2, _ := openShell(t, "sh")
	go func() { <-cn2.shell.Done(); cn2.Close() }()
	if _, err := cn2.Run(ctx, "exit", 10*time.Second); !errors.Is(err, ErrClosed) {
		t.Errorf("exit: %v", err)
	}
	if _, err := cn2.Run(ctx, "x", time.Second); !errors.Is(err, ErrClosed) {
		t.Errorf("closed: %v", err)
	}
}

func TestSendKeys(t *testing.T) {
	ctx := context.Background()
	cn, _ := openShell(t, "bash", "--norc")
	if _, err := cn.SendKeys(ctx, "q", nil, time.Second); !errors.Is(err, ErrNoCommand) {
		t.Errorf("without a command: %v", err)
	}
	if _, err := cn.SendKeys(ctx, "", []string{"hyper"}, time.Second); err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Errorf("unknown key: %v", err)
	}

	r, err := cn.Run(ctx, "sh -c 'read x; echo got $x'", time.Second)
	if err != nil || r.State != RunRunning {
		t.Fatalf("read: %+v, %v", r, err)
	}
	if _, err := cn.SendKeys(ctx, "", []string{"hyper"}, time.Second); err == nil || !cn.Running() {
		t.Fatalf("unknown key while running: %v", err)
	}
	r, err = cn.SendKeys(ctx, "hi", []string{"enter"}, 10*time.Second)
	if err != nil || r.State != RunExited || r.ExitCode != 0 || !strings.HasSuffix(r.Output, "got hi") {
		t.Fatalf("after keys: %+v, %v", r, err)
	}

	// A program that turns on application cursor keys gets them.
	r, err = cn.Run(ctx, `sh -c 'printf "\033[?1h"; IFS= read -r x; printf "%s" "$x" | od -An -tx1'`, time.Second)
	if err != nil || r.State != RunRunning {
		t.Fatalf("read: %+v, %v", r, err)
	}
	r, err = cn.SendKeys(ctx, "", []string{"up", "enter"}, 10*time.Second)
	if err != nil || r.State != RunExited || !strings.Contains(strings.Join(strings.Fields(r.Output), " "), "1b 4f 41") {
		t.Fatalf("app cursor: %+v, %v", r, err)
	}
}
