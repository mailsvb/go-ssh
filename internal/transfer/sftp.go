package transfer

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/pkg/sftp"
)

// SFTP wraps an SFTP client. Cancelling a context closes the open file,
// which aborts its outstanding requests.
type SFTP struct{ C *sftp.Client }

func (s SFTP) Method() string { return "sftp" }

func (s SFTP) Stat(_ context.Context, p string) (Info, error) {
	fi, err := s.C.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return Info{}, nil
	}
	if err != nil {
		return Info{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if t, err := s.C.Stat(p); err == nil {
			fi = t
		}
	}
	info := Info{Exists: true, IsDir: fi.IsDir(), Size: fi.Size(), Mode: fi.Mode().Perm()}
	if st, ok := fi.Sys().(*sftp.FileStat); ok {
		info.UID, info.GID, info.HasOwner = int(st.UID), int(st.GID), true
	}
	return info, nil
}

func (s SFTP) Open(ctx context.Context, p string) (io.ReadCloser, int64, error) {
	f, err := s.C.Open(p)
	if err != nil {
		return nil, 0, err
	}
	size := int64(-1)
	if fi, err := f.Stat(); err == nil {
		if fi.IsDir() {
			f.Close()
			return nil, 0, errors.New("is a folder")
		}
		size = fi.Size()
	}
	return &sftpFile{File: f, stop: context.AfterFunc(ctx, func() { f.Close() })}, size, nil
}

func (s SFTP) Create(ctx context.Context, p string) (io.WriteCloser, error) {
	f, err := s.C.Create(p)
	if err != nil {
		return nil, err
	}
	return &sftpFile{File: f, stop: context.AfterFunc(ctx, func() { f.Close() })}, nil
}

func (s SFTP) Rename(_ context.Context, oldp, newp string) error {
	err := s.C.PosixRename(oldp, newp)
	if err == nil {
		return nil
	}
	// posix-rename@openssh.com missing: plain SFTP rename refuses to
	// replace, so remove the target first.
	if rerr := s.C.Remove(newp); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return err
	}
	return s.C.Rename(oldp, newp)
}

func (s SFTP) Remove(_ context.Context, p string) error {
	err := s.C.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s SFTP) Chmod(_ context.Context, p string, mode os.FileMode) error {
	return s.C.Chmod(p, mode)
}

func (s SFTP) Chown(_ context.Context, p string, uid, gid int) error {
	return s.C.Chown(p, uid, gid)
}

// sftpFile keeps ReadFrom/WriteTo of *sftp.File visible to io.Copy, which
// use concurrent requests.
type sftpFile struct {
	*sftp.File
	stop func() bool
}

func (f *sftpFile) Close() error {
	f.stop()
	err := f.File.Close()
	if errors.Is(err, os.ErrClosed) {
		return nil // already closed by a cancellation; the copy reported it
	}
	return err
}
