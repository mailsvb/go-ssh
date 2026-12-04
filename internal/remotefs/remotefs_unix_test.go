//go:build !windows

package remotefs

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// localExec runs commands with the local /bin/sh, standing in for a server.
type localExec struct{}

func (localExec) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	c.Stdin, c.Stdout = stdin, stdout
	return c.Run()
}

func canReadCWD() bool {
	if _, err := os.Stat("/proc/self/cwd"); err == nil {
		return true
	}
	_, err := exec.LookPath("lsof")
	return err == nil
}

// startShellStandIn starts a process whose cwd is dir, in its own session so
// it has no controlling terminal (and no foreground job to follow).
func startShellStandIn(t *testing.T, dir string) int {
	t.Helper()
	c := exec.Command("sleep", "30")
	c.Dir = dir
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill(); c.Wait() })
	return c.Process.Pid
}

func makeTree(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(filepath.Join(dir, "sub"), 0o755))
	must(os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0o644))
	must(os.WriteFile(filepath.Join(dir, "run.sh"), nil, 0o755))
	must(os.WriteFile(filepath.Join(dir, "odd name ü\nline"), nil, 0o644))
	must(os.Symlink("sub", filepath.Join(dir, "tosub")))
	must(os.Symlink("nowhere", filepath.Join(dir, "dangling")))
	must(os.WriteFile(filepath.Join(dir, "readonly"), nil, 0o444))
	return dir
}

func TestScriptFollowsShellPID(t *testing.T) {
	if !canReadCWD() {
		t.Skip("neither /proc nor lsof available")
	}
	dir := makeTree(t)
	pid := startShellStandIn(t, dir)
	res, err := Probe(context.Background(), localExec{}, Hint{PID: pid}, ModeList, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Dir != dir || res.Source != SourceShell || res.PID != pid {
		t.Fatalf("res = %+v, want dir %q", res, dir)
	}
	var got []string
	for _, e := range res.Entries {
		got = append(got, string(e.Kind)+e.Name)
	}
	want := []string{"dsub", "Ltosub", "f.hidden", "ldangling", "fodd name ü\nline", "freadonly", "xrun.sh"}
	if !slices.Equal(got, want) {
		t.Errorf("entries\n got %q\nwant %q", got, want)
	}
	if os.Getuid() != 0 {
		var editable []string
		for _, e := range res.Entries {
			if e.Editable() {
				editable = append(editable, e.Name)
			}
		}
		if want := []string{".hidden", "odd name ü\nline", "run.sh"}; !slices.Equal(editable, want) {
			t.Errorf("editable %q, want %q", editable, want)
		}
	}

	res, err = Probe(context.Background(), localExec{}, Hint{PID: pid}, ModeCWD, nil)
	if err != nil || res.Dir != dir || res.Listed {
		t.Errorf("cwd mode: res=%+v err=%v", res, err)
	}
}

func TestScriptTruncates(t *testing.T) {
	dir := makeTree(t)
	res, err := Probe(context.Background(), localExec{}, Hint{PID: -1, Dir: dir, Max: 2}, ModeList, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != SourceOSC7 || res.Dir != dir || len(res.Entries) != 2 || !res.Truncated {
		t.Errorf("res = %+v", res)
	}
}

func TestScriptFallsBackToHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	res, err := Probe(context.Background(), localExec{}, Hint{Dir: "/does/not/exist"}, ModeList, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != SourceHome || res.Dir != home || res.Home != home || !res.Listed || len(res.Entries) != 0 {
		t.Errorf("res = %+v", res)
	}
}

func TestScriptUnreadableDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	_, err := Probe(context.Background(), localExec{}, Hint{Dir: locked}, ModeList, nil)
	if err == nil {
		t.Fatal("want error")
	}
}
