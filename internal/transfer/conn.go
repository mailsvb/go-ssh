package transfer

import (
	"context"
	"sync"

	"github.com/pkg/sftp"

	"go-ssh/internal/remotefs"
)

// Conn is what a connection must offer; *sshclient.Client implements it.
type Conn interface {
	remotefs.Execer
	SFTP() (*sftp.Client, error)
}

// Session picks and keeps the transport for one connection: SFTP when the
// server starts its subsystem, shell commands otherwise.
type Session struct {
	conn Conn

	mu sync.Mutex
	fs RemoteFS
	sc *sftp.Client
}

// NewSession returns a Session for conn. Nothing is opened until FS.
func NewSession(conn Conn) *Session { return &Session{conn: conn} }

// FS returns the transport, opening SFTP on first use.
func (s *Session) FS(ctx context.Context) (RemoteFS, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fs != nil {
		return s.fs, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if sc, err := s.conn.SFTP(); err == nil {
		s.sc = sc
		s.fs = SFTP{C: sc}
	} else {
		s.fs = Shell{Ex: s.conn}
	}
	return s.fs, nil
}

// Close ends the SFTP session, if one was opened.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sc != nil {
		s.sc.Close()
	}
	s.sc, s.fs = nil, nil
}
