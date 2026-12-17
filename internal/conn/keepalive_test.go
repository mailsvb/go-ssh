package conn

import (
	"context"
	"errors"
	"testing"
	"time"

	"go-ssh/internal/sshclient"
	"go-ssh/internal/sshclient/sshtest"
)

func keepAliveConn(t *testing.T, srv *sshtest.Server) *Conn {
	t.Helper()
	every, timeout := keepAliveEvery, keepAliveTimeout
	keepAliveEvery, keepAliveTimeout = 20*time.Millisecond, 200*time.Millisecond
	defer func() { keepAliveEvery, keepAliveTimeout = every, timeout }()
	c, err := sshclient.Dial(context.Background(), sshclient.Params{Host: "127.0.0.1", Port: srv.Port,
		User: sshtest.User, Password: "secret"}, func(sshclient.HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	cn := New(c, Login{User: sshtest.User})
	t.Cleanup(cn.Close)
	return cn
}

func ended(cn *Conn, wait time.Duration) bool {
	select {
	case <-cn.Done():
		return true
	case <-time.After(wait):
		return false
	}
}

func TestSilentServerEndsConnection(t *testing.T) {
	srv := sshtest.New(t, "secret")
	cn := keepAliveConn(t, srv)
	if ended(cn, 500*time.Millisecond) {
		t.Fatalf("a server that answers was given up: %v", cn.Err())
	}
	srv.Mute()
	if !ended(cn, 5*time.Second) {
		t.Fatal("a silent server was not noticed")
	}
	if !errors.Is(cn.Err(), ErrTimeout) {
		t.Errorf("err = %v", cn.Err())
	}
}

// Some devices ignore keepalives altogether.
func TestServerThatNeverAnsweredIsKept(t *testing.T) {
	srv := sshtest.New(t, "secret")
	srv.Mute()
	if cn := keepAliveConn(t, srv); ended(cn, 700*time.Millisecond) {
		t.Errorf("given up: %v", cn.Err())
	}
}
