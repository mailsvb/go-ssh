package conn

import (
	"errors"
	"time"
)

// ErrTimeout is why a connection ended whose server stopped answering.
var ErrTimeout = errors.New("the server stopped answering")

// Variables for tests.
var (
	keepAliveEvery = 15 * time.Second
	// keepAliveTimeout is how long the server may be silent while an answer
	// is due.
	keepAliveTimeout = 45 * time.Second
)

// keepAlive notices when the server or the network is gone without a word,
// as after sleep or a lost Wi-Fi, and ends the connection then. Anything the
// server sends counts as a sign of life, so a slow link that is busy with a
// transfer is not given up. A server that has never answered a ping is not
// judged by it.
func (cn *Conn) keepAlive(every, timeout time.Duration) {
	answered := false
	for {
		sent := time.Now()
		res := make(chan error, 1)
		go func() { res <- cn.c.Ping() }()
		for waiting := true; waiting; {
			var silent <-chan time.Time
			if answered {
				silent = time.After(timeout - time.Since(later(sent, cn.c.LastRead())))
			}
			select {
			case err := <-res:
				if err != nil {
					return
				}
				answered, waiting = true, false
			case <-silent:
				if time.Since(later(sent, cn.c.LastRead())) >= timeout {
					cn.timedOut.Store(true)
					cn.c.Close()
					return
				}
			case <-cn.done:
				return
			}
		}
		select {
		case <-cn.done:
			return
		case <-time.After(every):
		}
	}
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
