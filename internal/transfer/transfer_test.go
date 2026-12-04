package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pkg/sftp"
)

func TestUniqueName(t *testing.T) {
	taken := map[string]bool{"a.txt": true, "a (1).txt": true, "x.tar.gz": true, ".bashrc": true, "dir.": true}
	exists := func(n string) bool { return taken[n] }
	for in, want := range map[string]string{
		"new.txt":  "new.txt",
		"a.txt":    "a (2).txt",
		"x.tar.gz": "x (1).tar.gz",
		".bashrc":  ".bashrc (1)",
		"dir.":     "dir. (1)",
	} {
		if got := UniqueName(in, exists); got != want {
			t.Errorf("UniqueName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDescribe(t *testing.T) {
	if got := Describe(context.Canceled); got != "Cancelled" {
		t.Errorf("got %q", got)
	}
	if got := Describe(&os.PathError{Op: "open", Err: os.ErrPermission}); got != "Permission denied" {
		t.Errorf("got %q", got)
	}
}

// sftpPipe serves the local file system over SFTP in process.
func sftpPipe(t *testing.T) *sftp.Client {
	t.Helper()
	cr, cw := io.Pipe()
	sr, sw := io.Pipe()
	srv, err := sftp.NewServer(struct {
		io.Reader
		io.WriteCloser
	}{cr, sw})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	c, err := sftp.NewClientPipe(sr, cw, sftp.UseConcurrentWrites(true), sftp.MaxPacket(1<<12))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close(); c.Close() })
	return c
}

func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

func testFS(t *testing.T, fs RemoteFS) {
	ctx := context.Background()
	dir := t.TempDir()
	data := payload(300_000)
	dst := filepath.ToSlash(filepath.Join(dir, "up.bin"))

	if info, err := fs.Stat(ctx, dst); err != nil || info.Exists {
		t.Fatalf("Stat missing = %+v, %v", info, err)
	}
	prog := NewProgress()
	if err := Upload(ctx, fs, bytes.NewReader(data), int64(len(data)), dst, prog); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, data) {
		t.Fatalf("uploaded %d bytes, want %d", len(got), len(data))
	}
	if prog.Done() != int64(len(data)) || prog.Total() != int64(len(data)) {
		t.Errorf("progress %d/%d", prog.Done(), prog.Total())
	}
	if _, err := os.Stat(filepath.Join(dir, PartName("up.bin"))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("part file left behind: %v", err)
	}
	info, err := fs.Stat(ctx, dst)
	if err != nil || !info.Exists || info.IsDir || info.Size != int64(len(data)) {
		t.Fatalf("Stat = %+v, %v", info, err)
	}
	if info, _ := fs.Stat(ctx, filepath.ToSlash(dir)); !info.IsDir {
		t.Errorf("Stat dir = %+v", info)
	}

	// Replacing keeps the old permission bits.
	if runtime.GOOS != "windows" {
		os.Chmod(dst, 0o751)
		if err := Upload(ctx, fs, bytes.NewReader([]byte("new")), 3, dst, nil); err != nil {
			t.Fatal(err)
		}
		fi, _ := os.Stat(dst)
		if fi.Mode().Perm() != 0o751 || fi.Size() != 3 {
			t.Errorf("replaced file mode %v size %d", fi.Mode(), fi.Size())
		}
		os.WriteFile(dst, data, 0o644)
	}

	var out bytes.Buffer
	prog = NewProgress()
	if err := Download(ctx, fs, dst, &out, prog); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), data) || prog.Done() != int64(len(data)) {
		t.Fatalf("downloaded %d bytes (progress %d), want %d", out.Len(), prog.Done(), len(data))
	}

	local := filepath.Join(t.TempDir(), "down.bin")
	if err := DownloadFile(ctx, fs, dst, local, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(local); !bytes.Equal(got, data) {
		t.Fatal("DownloadFile content differs")
	}

	if err := Download(ctx, fs, dst+".missing", io.Discard, nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing download err = %v", err)
	}

	// A cancelled upload removes its part file and leaves dst alone.
	cctx, cancel := context.WithCancel(ctx)
	r := &cancelAfter{data: data, n: 100_000, cancel: cancel}
	if err := Upload(cctx, fs, r, int64(len(data)), dst, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled upload err = %v", err)
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, data) {
		t.Error("cancelled upload changed the target")
	}
	if _, err := os.Stat(filepath.Join(dir, PartName("up.bin"))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("part file left after cancel: %v", err)
	}
}

// cancelAfter cancels its context once n bytes were read.
type cancelAfter struct {
	data   []byte
	off, n int
	cancel context.CancelFunc
}

func (c *cancelAfter) Read(p []byte) (int, error) {
	if c.off >= c.n {
		c.cancel()
	}
	if c.off >= len(c.data) {
		return 0, io.EOF
	}
	n := copy(p, c.data[c.off:min(len(c.data), c.off+4096)])
	c.off += n
	return n, nil
}

func TestSFTP(t *testing.T) { testFS(t, SFTP{C: sftpPipe(t)}) }

func TestSFTPReadWriteFile(t *testing.T) { testReadWriteFile(t, SFTP{C: sftpPipe(t)}) }

func testReadWriteFile(t *testing.T, fs RemoteFS) {
	ctx := context.Background()
	dir := t.TempDir()
	target := filepath.Join(dir, "conf.txt")
	if err := os.WriteFile(target, []byte("old content that is longer\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	p := filepath.ToSlash(target)

	got, err := ReadFile(ctx, fs, p, 1<<20)
	if err != nil || string(got) != "old content that is longer\n" {
		t.Fatalf("ReadFile = %q, %v", got, err)
	}
	if _, err := ReadFile(ctx, fs, p, 5); !errors.Is(err, ErrTooLarge) {
		t.Errorf("small limit err = %v", err)
	}
	if err := WriteFile(ctx, fs, p, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "new\n" {
		t.Errorf("after WriteFile: %q", b)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode changed to %v", fi.Mode())
	}
	// Writing through a symbolic link changes the target and keeps the link.
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink("conf.txt", link); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(ctx, fs, filepath.ToSlash(link), []byte("via link")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("link was replaced by a file")
	}
	if b, _ := os.ReadFile(target); string(b) != "via link" {
		t.Errorf("target after write via link: %q", b)
	}
}
