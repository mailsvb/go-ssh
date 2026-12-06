package conn

import (
	"context"
	"errors"
	"sync"

	"golang.org/x/crypto/ssh"
)

// DefaultBudget is how many hidden channels (exec, SFTP) a connection keeps
// open at most. OpenSSH allows 10 sessions per connection by default
// (MaxSessions); the interactive shell takes one.
const DefaultBudget = 8

// budget limits the hidden channels of one connection. When the server
// refuses a channel, the limit drops to what is open at that moment.
type budget struct {
	mu    sync.Mutex
	limit int
	used  int
	free  chan struct{} // closed and replaced when a slot is released
}

func newBudget(limit int) *budget {
	return &budget{limit: limit, free: make(chan struct{})}
}

// acquire waits for a free slot.
func (b *budget) acquire(ctx context.Context) error {
	for {
		b.mu.Lock()
		if b.used < b.limit {
			b.used++
			b.mu.Unlock()
			return nil
		}
		free := b.free
		b.mu.Unlock()
		select {
		case <-free:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// release frees a slot taken by acquire.
func (b *budget) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used--
	close(b.free)
	b.free = make(chan struct{})
}

// refused is called by the holder of a slot whose channel the server
// refused. It releases that slot and lowers the limit to the channels that
// are open. It reports whether waiting for another slot can help, that is
// whether any other channel is open.
func (b *budget) refused() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used--
	if b.used > 0 && b.used < b.limit {
		b.limit = b.used
	}
	close(b.free)
	b.free = make(chan struct{})
	return b.used > 0
}

// Limit returns the current limit.
func (b *budget) Limit() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit
}

// isRefused reports whether err is the server refusing to open a channel
// because of a session limit.
func isRefused(err error) bool {
	var oe *ssh.OpenChannelError
	return errors.As(err, &oe) && (oe.Reason == ssh.Prohibited || oe.Reason == ssh.ResourceShortage)
}

// withSlot runs open while holding a slot, retrying when the server refuses
// the channel and other channels are open. On success the slot stays taken
// when keep returns true for the result (a long-lived channel the caller
// releases later); otherwise it is released.
func withSlot[T any](ctx context.Context, b *budget, open func() (T, error), keep func(T) bool) (T, error) {
	for {
		if err := b.acquire(ctx); err != nil {
			var zero T
			return zero, err
		}
		v, err := open()
		if err != nil && isRefused(err) {
			if b.refused() && ctx.Err() == nil {
				continue
			}
			return v, err
		}
		if err != nil || !keep(v) {
			b.release()
		}
		return v, err
	}
}
