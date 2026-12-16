//go:build !windows

package osinfo

import (
	"context"
	"io"
	"os/exec"
	"runtime"
	"slices"
	"testing"
)

// localExec runs commands like a server whose login shell is /bin/sh.
type localExec struct{}

func (localExec) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	c.Stdin, c.Stdout = stdin, stdout
	return c.Run()
}

func TestDetectLocal(t *testing.T) {
	v, err := Detect(context.Background(), localExec{})
	if err != nil {
		t.Fatal(err)
	}
	switch runtime.GOOS {
	case "darwin":
		if v != "macos" {
			t.Errorf("got %q", v)
		}
	case "linux":
		if !slices.Contains(Vendors(), v) {
			t.Errorf("got %q", v)
		}
	}
}
