// Package transfer copies files between this machine and the SSH server,
// over SFTP when the server offers it and over plain shell commands
// otherwise. All transfers use extra channels on the existing connection;
// nothing is typed into the interactive shell.
package transfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Info describes a remote path.
type Info struct {
	Exists bool
	IsDir  bool
	Size   int64
	Mode   os.FileMode // permission bits, 0 if unknown
	// UID and GID are the numeric owner and group when HasOwner is set.
	UID, GID int
	HasOwner bool
}

// RemoteFS is the server's file system as far as transfers need it.
type RemoteFS interface {
	// Stat reports on p without failing when it does not exist.
	Stat(ctx context.Context, p string) (Info, error)
	// Open reads the file p; size is -1 when unknown.
	Open(ctx context.Context, p string) (r io.ReadCloser, size int64, err error)
	// Create creates or truncates p. Close reports whether all data arrived.
	Create(ctx context.Context, p string) (io.WriteCloser, error)
	// Rename moves oldp to newp, replacing newp.
	Rename(ctx context.Context, oldp, newp string) error
	// Remove deletes the file p; a missing file is not an error.
	Remove(ctx context.Context, p string) error
	// Chmod sets permission bits; implementations may ignore it.
	Chmod(ctx context.Context, p string, mode os.FileMode) error
	// Chown sets the numeric owner and group.
	Chown(ctx context.Context, p string, uid, gid int) error
	// Method names the transport, "sftp" or "shell".
	Method() string
}

// Progress counts transferred bytes. It is safe for concurrent use; the UI
// reads it while a transfer goroutine writes it.
type Progress struct {
	done  atomic.Int64
	total atomic.Int64
}

// NewProgress returns a Progress with an unknown total.
func NewProgress() *Progress {
	p := &Progress{}
	p.total.Store(-1)
	return p
}

// Done returns the bytes transferred so far.
func (p *Progress) Done() int64 { return p.done.Load() }

// Total returns the expected size, -1 if unknown.
func (p *Progress) Total() int64 { return p.total.Load() }

// SetTotal sets the expected size.
func (p *Progress) SetTotal(n int64) { p.total.Store(n) }

func (p *Progress) add(n int) {
	if p != nil && n > 0 {
		p.done.Add(int64(n))
	}
}

func (p *Progress) reset() {
	if p != nil {
		p.done.Store(0)
	}
}

// PartName is the temporary name a file is written under until it is
// complete.
func PartName(name string) string { return "." + name + ".gossh-part" }

// cleanupTimeout bounds removing a part file after a failed transfer.
const cleanupTimeout = 10 * time.Second

// Upload copies src (size bytes, -1 if unknown) to the remote path dst. The
// data goes to a part file next to dst, which replaces dst once complete;
// on failure or cancellation the part file is removed. An existing dst keeps
// its permission bits.
func Upload(ctx context.Context, fs RemoteFS, src io.Reader, size int64, dst string, prog *Progress) error {
	return upload(ctx, fs, src, size, dst, prog, false)
}

// UploadKeepOwner is Upload for a transport working as root: an existing
// dst also keeps its owner and group, and a new file gets the owner and
// group of its folder instead of root's. Both are best effort.
func UploadKeepOwner(ctx context.Context, fs RemoteFS, src io.Reader, size int64, dst string, prog *Progress) error {
	return upload(ctx, fs, src, size, dst, prog, true)
}

func upload(ctx context.Context, fs RemoteFS, src io.Reader, size int64, dst string, prog *Progress, keepOwner bool) (err error) {
	dir, name := path.Split(dst)
	part := path.Join(dir, PartName(name))
	prev, _ := fs.Stat(ctx, dst)
	if prev.IsDir {
		return fmt.Errorf("%s is a folder", name)
	}
	if prog != nil {
		prog.SetTotal(size)
		prog.reset()
	}

	w, err := fs.Create(ctx, part)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			fs.Remove(cctx, part)
			cancel()
		}
	}()
	_, err = io.Copy(w, &countingReader{ctx: ctx, r: src, size: size, prog: prog})
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return err
	}
	if keepOwner {
		owner := prev
		if !prev.Exists {
			owner, _ = fs.Stat(ctx, path.Clean(dir))
		}
		if owner.HasOwner {
			// Before Chmod: chown may clear setuid and setgid bits.
			_ = fs.Chown(ctx, part, owner.UID, owner.GID) // best effort
		}
	}
	if prev.Exists && prev.Mode != 0 {
		_ = fs.Chmod(ctx, part, prev.Mode) // best effort
	}
	return fs.Rename(ctx, part, dst)
}

// Download copies the remote file src to w.
func Download(ctx context.Context, fs RemoteFS, src string, w io.Writer, prog *Progress) error {
	r, size, err := fs.Open(ctx, src)
	if err != nil {
		return err
	}
	defer r.Close()
	if prog != nil {
		prog.SetTotal(size)
		prog.reset()
	}
	_, err = io.Copy(&countingWriter{ctx: ctx, w: w, prog: prog}, r)
	if err == nil {
		err = ctx.Err()
	}
	return err
}

// DownloadFile copies the remote file src to the local path dst, through a
// part file next to dst that replaces dst once complete.
func DownloadFile(ctx context.Context, fs RemoteFS, src, dst string, prog *Progress) (err error) {
	part := filepath.Join(filepath.Dir(dst), PartName(filepath.Base(dst)))
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(part)
		}
	}()
	err = Download(ctx, fs, src, f, prog)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(part, dst) // replaces dst, also on Windows
}

// ErrTooLarge is returned by ReadFile for a file above its limit.
var ErrTooLarge = errors.New("file is too large")

// ReadFile reads the whole remote file p, failing with ErrTooLarge when it
// is longer than limit bytes.
func ReadFile(ctx context.Context, fs RemoteFS, p string, limit int64) ([]byte, error) {
	r, size, err := fs.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if size > limit {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

// WriteFile replaces the content of the remote file p with data. The file
// is written in place, not through a part file: owner, group, permission
// bits, symbolic and hard links stay as they are, and only the file itself
// (not its folder) needs to be writable.
func WriteFile(ctx context.Context, fs RemoteFS, p string, data []byte) error {
	w, err := fs.Create(ctx, p)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, &countingReader{ctx: ctx, r: bytes.NewReader(data), size: int64(len(data))})
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = ctx.Err()
	}
	return err
}

// UniqueName returns name, or the first of "base (1).ext", "base (2).ext" …
// for which exists reports false.
func UniqueName(name string, exists func(string) bool) string {
	if !exists(name) {
		return name
	}
	base, ext := splitExt(name)
	for i := 1; ; i++ {
		n := base + " (" + strconv.Itoa(i) + ")" + ext
		if !exists(n) {
			return n
		}
	}
}

// splitExt splits "archive.tar.gz" into "archive" and ".tar.gz"; a leading
// dot (".bashrc") is part of the base.
func splitExt(name string) (base, ext string) {
	i := strings.Index(strings.TrimLeft(name, "."), ".")
	if i < 0 {
		return name, ""
	}
	i += len(name) - len(strings.TrimLeft(name, "."))
	if i == len(name)-1 {
		return name, ""
	}
	return name[:i], name[i:]
}

// countingReader feeds the upload, counting bytes and stopping when ctx is
// cancelled. Size lets SFTP pick concurrent writes.
type countingReader struct {
	ctx  context.Context
	r    io.Reader
	size int64
	prog *Progress
}

func (c *countingReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	c.prog.add(n)
	return n, err
}

func (c *countingReader) Size() int64 { return c.size }

type countingWriter struct {
	ctx  context.Context
	w    io.Writer
	prog *Progress
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.w.Write(p)
	c.prog.add(n)
	return n, err
}

// Describe turns a transfer error into a short sentence for the UI.
func Describe(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "Cancelled"
	case errors.Is(err, os.ErrPermission):
		return "Permission denied"
	case errors.Is(err, os.ErrNotExist):
		return "No such file or folder"
	}
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return msg
}
