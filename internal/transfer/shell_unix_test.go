//go:build !windows

package transfer

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"slices"
	"testing"
)

// localExec runs commands with the local /bin/sh, standing in for a server.
type localExec struct{}

func (localExec) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	c.Stdin, c.Stdout = stdin, stdout
	return c.Run()
}

func TestShell(t *testing.T) { testFS(t, Shell{Ex: localExec{}}) }

func TestShellReadWriteFile(t *testing.T) { testReadWriteFile(t, Shell{Ex: localExec{}}) }

func TestShellQuotesNames(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	fs := Shell{Ex: localExec{}}
	name := dir + "/it's a \"file\" $(touch x); `y`"
	if err := Upload(ctx, fs, stringsReader("hi"), 2, name, nil); err != nil {
		t.Fatal(err)
	}
	if info, err := fs.Stat(ctx, name); err != nil || info.Size != 2 {
		t.Fatalf("Stat = %+v, %v", info, err)
	}
}

func stringsReader(s string) io.Reader { return &sr{s: s} }

type sr struct{ s string }

func (r *sr) Read(p []byte) (int, error) {
	if r.s == "" {
		return 0, io.EOF
	}
	n := copy(p, r.s)
	r.s = r.s[n:]
	return n, nil
}

// ownerFS reports made-up owners for some paths and records Chown calls.
type ownerFS struct {
	RemoteFS
	owners map[string][2]int
	chowns []string
}

func (o *ownerFS) Stat(ctx context.Context, p string) (Info, error) {
	info, err := o.RemoteFS.Stat(ctx, p)
	if ow, ok := o.owners[p]; ok && info.Exists {
		info.UID, info.GID = ow[0], ow[1]
	}
	return info, err
}

func (o *ownerFS) Chown(_ context.Context, p string, uid, gid int) error {
	o.chowns = append(o.chowns, fmt.Sprintf("%s %d:%d", path.Base(p), uid, gid))
	return nil
}

func TestUploadKeepOwner(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	old := dir + "/old"
	if err := os.WriteFile(old, []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	fs := &ownerFS{RemoteFS: Shell{Ex: localExec{}}, owners: map[string][2]int{old: {33, 34}, dir: {1000, 50}}}

	if err := UploadKeepOwner(ctx, fs, stringsReader("new"), 3, old, nil); err != nil {
		t.Fatal(err)
	}
	if err := UploadKeepOwner(ctx, fs, stringsReader("new"), 3, dir+"/fresh", nil); err != nil {
		t.Fatal(err)
	}
	want := []string{PartName("old") + " 33:34", PartName("fresh") + " 1000:50"}
	if !slices.Equal(fs.chowns, want) {
		t.Errorf("chowns %q, want %q", fs.chowns, want)
	}
	if fi, _ := os.Stat(old); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}

	fs.chowns = nil
	if err := Upload(ctx, fs, stringsReader("new"), 3, old, nil); err != nil {
		t.Fatal(err)
	}
	if len(fs.chowns) != 0 {
		t.Errorf("plain Upload changed the owner: %q", fs.chowns)
	}
}

func TestStatOwner(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	f := dir + "/f"
	os.WriteFile(f, []byte("abc"), 0o644)
	for _, fs := range []RemoteFS{Shell{Ex: localExec{}}, SFTP{C: sftpPipe(t)}} {
		for _, p := range []string{dir, f} {
			info, err := fs.Stat(ctx, p)
			if err != nil || !info.HasOwner || info.UID != os.Getuid() || info.GID < 0 {
				t.Errorf("%s Stat(%s) = %+v, %v", fs.Method(), p, info, err)
			}
		}
		if err := fs.Chown(ctx, f, os.Getuid(), os.Getgid()); err != nil {
			t.Errorf("%s Chown to self: %v", fs.Method(), err)
		}
	}
}
