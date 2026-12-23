package ui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/crypto/ssh"

	"go-ssh/internal/config"
	"go-ssh/internal/conn"
	"go-ssh/internal/sshclient"
)

// Variables for tests.
var (
	// retryDelays are the waits before the attempts to reconnect; the last
	// one repeats.
	retryDelays = []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 30 * time.Second}
	// authRetryDelay is the wait after the server refused the login. A server
	// that is still booting may do that once.
	authRetryDelay = 30 * time.Second
)

const (
	// endGrace is how long the connection may take to end after its shell.
	endGrace = time.Second
	// retryTimeout bounds one attempt, up to the running shell.
	retryTimeout = 30 * time.Second
	// stableAfter is how long a connection must last for the waits to start
	// over.
	stableAfter = time.Minute
	// maxAuthRefused is how many refused logins end the attempts. More could
	// get the user locked out.
	maxAuthRefused = 2
	// typedExitFor is how long after "exit" a lost connection counts as
	// ended by the user.
	typedExitFor = 5 * time.Second
)

func retryDelay(tries int) time.Duration { return retryDelays[min(tries, len(retryDelays)-1)] }

// linkState says how a tab's connection is.
type linkState int

const (
	linkUp      linkState = iota
	linkWaiting           // lost, the next attempt starts at retryAt
	linkDialing           // lost, an attempt runs
	linkStopped           // lost, and trying again is up to the user
)

// link is the connection state of a session.
type link struct {
	state   linkState
	reason  string // why it is not up
	upSince time.Time
	retryAt time.Time
	tries   int  // attempts since the connection was last stable
	refused int  // logins refused since the connection was lost
	opening bool // a serial device is being opened
	gen     int  // tells a timer that its attempt is no longer wanted

	retryBtn, closeBtn, bg widget.Clickable
}

// shellEnd is how a shell ended.
type shellEnd struct {
	err      error // as from sshclient.Shell.Err
	connLost bool  // the connection ended as well, for the reason connErr
	connErr  error
	at       time.Time
}

// waitEnd completes how a shell on cn ended with err. Without an exit status
// it depends on whether the connection is gone too, which may show a moment
// later.
func waitEnd(cn *conn.Conn, err error) shellEnd {
	e := shellEnd{err: err, at: time.Now()}
	var exitErr *ssh.ExitError
	if err == nil || errors.As(err, &exitErr) {
		return e
	}
	select {
	case <-cn.Done():
		e.connLost, e.connErr = true, cn.Err()
	case <-time.After(endGrace):
	}
	return e
}

// lost reports whether the session was cut off, rather than ended by the
// user. A shell that ends by itself reports an exit status; one that is
// killed reports the signal, and a lost connection reports nothing. Some
// devices just hang up on "exit", so typedExit decides for those.
func (e shellEnd) lost(typedExit bool) bool {
	var exitErr *ssh.ExitError
	switch {
	case e.err == nil:
		return false
	case errors.As(e.err, &exitErr):
		return exitErr.Signal() != ""
	}
	return e.connLost && !typedExit
}

// reason describes a lost session.
func (e shellEnd) reason() string {
	var exitErr *ssh.ExitError
	switch {
	case errors.As(e.err, &exitErr):
		return "The shell was ended on the server (signal " + exitErr.Signal() + ")."
	case e.connErr == nil, errors.Is(e.connErr, io.EOF):
		return "The server closed the connection."
	case errors.Is(e.connErr, conn.ErrTimeout):
		return "The server stopped answering."
	}
	return describeLink(e.connErr)
}

// describeLink makes a connection error a sentence, without the addresses and
// system calls that network errors name.
func describeLink(err error) string {
	var opErr *net.OpError
	var sysErr *os.SyscallError
	switch {
	case errors.As(err, &sysErr):
		err = sysErr.Err
	case errors.As(err, &opErr):
		err = opErr.Err
	}
	return sentence(err.Error())
}

// sentence makes an error message a sentence.
func sentence(s string) string {
	s = strings.TrimPrefix(s, "ssh: ")
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "."
}

// exitTracker follows what the user types, to tell when they ended the shell.
type exitTracker struct {
	line []byte
	// unknown is set when the line was edited in a way that cannot be
	// followed, such as taken from the shell's history.
	unknown bool
	at      time.Time // when the user ended the shell, zero if not
}

func (t *exitTracker) feed(p []byte, now time.Time) {
	for _, c := range p {
		switch {
		case c == '\r' || c == '\n':
			t.at = time.Time{}
			if f := strings.Fields(string(t.line)); !t.unknown && len(f) > 0 &&
				slices.Contains([]string{"exit", "logout", "quit"}, f[0]) {
				t.at = now
			}
			t.line, t.unknown = t.line[:0], false
		case c == 0x04: // Ctrl-D
			if len(t.line) == 0 && !t.unknown {
				t.at = now
			}
		case c == 0x03 || c == 0x15: // Ctrl-C, Ctrl-U
			t.line, t.unknown = t.line[:0], false
		case c == 0x7f || c == 0x08:
			t.line = t.line[:max(len(t.line)-1, 0)]
		case c < 0x20 || len(t.line) >= 256:
			t.unknown = true
		default:
			t.line = append(t.line, c)
		}
	}
}

// exited reports whether the user ended the shell shortly before at.
func (t *exitTracker) exited(at time.Time) bool {
	return !t.at.IsZero() && at.Sub(t.at) < typedExitFor
}

// sendTyped sends input of the user to the shell.
func (tv *terminalView) sendTyped(p []byte) {
	tv.typed.feed(p, time.Now())
	tv.send(p)
}

// shellEnded closes the tab if the user ended the shell. Otherwise the tab
// stays and go-ssh connects again.
func (tv *terminalView) shellEnded(e shellEnd) {
	if tv.ctx.Err() != nil {
		return // closed by the user
	}
	if e.lost(tv.typed.exited(e.at)) {
		tv.connectionLost(e.reason())
		return
	}
	msg, isErr := "Session to "+tv.label+" closed.", false
	var exitErr *ssh.ExitError
	var missing *ssh.ExitMissingError
	switch {
	case e.err == nil, errors.As(e.err, &missing):
	case errors.As(e.err, &exitErr):
		msg = fmt.Sprintf("Session to %s closed (exit status %d).", tv.label, exitErr.ExitStatus())
	default:
		msg, isErr = "Session to "+tv.label+" ended: "+e.err.Error(), true
	}
	tv.app.endSession(tv, msg, isErr)
}

// connectionLost keeps the tab with its text and plans the first attempt to
// reconnect.
func (tv *terminalView) connectionLost(reason string) {
	tv.shell = nil
	tv.input.Store(nil)
	tv.typed = exitTracker{}
	tv.files.lost()
	tv.term.ResetModes()
	io.WriteString(tv.term, "\r\n") // the cursor may be behind a prompt
	tv.notice("Connection lost")
	l := &tv.link
	l.refused = 0
	if time.Since(l.upSince) >= stableAfter {
		l.tries = 0
	}
	delay := retryDelay(l.tries)
	if tv.serial != nil {
		delay = serialRetry
	}
	tv.waitRetry(delay, reason)
	if tv.app.current() != tv {
		tv.app.tabs.notify("Connection to "+tv.label+" lost, reconnecting.", true)
	}
}

// notice writes msg and the time into the terminal, on the cursor's line.
func (tv *terminalView) notice(msg string) {
	fmt.Fprintf(tv.term, "\r\x1b[J\x1b[90m— %s, %s —\x1b[0m\r\n", msg, time.Now().Format("2006-01-02 15:04:05"))
}

// waitRetry starts the next attempt after d.
func (tv *terminalView) waitRetry(d time.Duration, reason string) {
	l := &tv.link
	l.gen++
	gen := l.gen
	l.state, l.reason, l.retryAt = linkWaiting, reason, time.Now().Add(d)
	time.AfterFunc(d, func() {
		tv.app.post(func() {
			if l.gen == gen && l.state == linkWaiting {
				tv.redial()
			}
		})
	})
	tv.app.w.Invalidate()
}

// stopRetry leaves it to the user to try again.
func (tv *terminalView) stopRetry(reason string) {
	tv.link.gen++
	tv.link.state, tv.link.reason = linkStopped, reason
	tv.app.w.Invalidate()
}

// retryNow starts an attempt without waiting.
func (tv *terminalView) retryNow() {
	if s := tv.link.state; s == linkWaiting || s == linkStopped {
		tv.redial()
	}
}

// redial connects again with the login of the session and opens a new shell.
func (tv *terminalView) redial() {
	if tv.ctx.Err() != nil {
		return
	}
	if tv.serial != nil {
		tv.reopenSerial()
		return
	}
	l := &tv.link
	l.gen++
	l.tries++
	l.state = linkDialing
	tv.app.w.Invalidate()

	in := tv.login
	pin := in.hostKey
	// The user may have accepted a new key in another tab.
	if c, ok := tv.app.cfg.Find(in.user, in.host, in.port); ok && c.HostKey != nil {
		pin = *c.HostKey
	}
	p := sshclient.Params{Host: in.host, Port: in.port, User: in.user, Password: in.password,
		Signer: in.signer, Pinned: &pin, Crypto: in.crypto}
	cols, rows := tv.cols, tv.rows
	go func() {
		ctx, cancel := context.WithTimeout(tv.ctx, retryTimeout)
		defer cancel()
		failed := func(err error) { tv.app.post(func() { tv.redialFailed(err) }) }
		// Never accept another host key here: nobody is asked.
		client, err := sshclient.Dial(ctx, p, func(sshclient.HostKeyRequest) bool { return false })
		if err != nil {
			failed(err)
			return
		}
		cn := conn.New(client, conn.Login{User: in.user, Password: in.password})
		stop := context.AfterFunc(ctx, cn.Close)
		q := tv.openInput()
		greet := sync.OnceFunc(func() { tv.notice("Reconnected") })
		sh, err := cn.Shell(cols, rows, writerFunc(func(b []byte) (int, error) {
			greet()
			tv.term.Write(b)
			tv.app.w.Invalidate()
			return len(b), nil
		}))
		if !stop() && err == nil {
			err = ctx.Err()
		}
		if err != nil {
			tv.input.Store(nil)
			cn.Close()
			failed(err)
			return
		}
		greet()
		tv.runShell(cn, sh, q, cols, rows, func() { tv.reconnected(cn, pin) })
	}()
}

// redialFailed plans the next attempt, unless it would fail the same way.
func (tv *terminalView) redialFailed(err error) {
	if tv.ctx.Err() != nil {
		return
	}
	l := &tv.link
	var authErr *sshclient.AuthError
	var algErr *sshclient.AlgorithmError
	switch {
	case errors.Is(err, sshclient.ErrHostKeyRejected):
		tv.stopRetry("The host key of the server has changed, which can mean that someone intercepts the connection. " +
			"To check and accept the new key, connect in a new tab with “Store connection” on. Then reconnect here.")
	case errors.As(err, &algErr):
		tv.stopRetry(sentence(err.Error()))
	case errors.As(err, &authErr):
		l.refused++
		if l.refused >= maxAuthRefused {
			tv.stopRetry(sentence(err.Error()))
			return
		}
		tv.waitRetry(authRetryDelay, sentence(err.Error()))
	case errors.Is(err, context.DeadlineExceeded):
		tv.waitRetry(retryDelay(l.tries), "The server took too long to answer.")
	default:
		tv.waitRetry(retryDelay(l.tries), describeLink(err))
	}
}

// reconnected moves the session to its new connection.
func (tv *terminalView) reconnected(cn *conn.Conn, pin config.HostKey) {
	tv.cn = cn
	tv.login.hostKey = pin
	tv.link.state, tv.link.reason = linkUp, ""
	tv.files = tv.files.renew(cn)
	if tv.editor != nil {
		tv.editor.rebind(cn)
	}
	tv.app.register(tv)
	// The check did not get through on the lost connection.
	if cn.Info().UsedPassword && (tv.keyLogin == keyChecking || tv.keyLogin == keyUnsupported) {
		tv.startKeyCheck()
	}
}

// layoutLink shows over the top of the session that its connection is lost.
func (tv *terminalView) layoutLink(gtx layout.Context, th *material.Theme, size image.Point) {
	l := &tv.link
	if l.retryBtn.Clicked(gtx) {
		tv.retryNow()
		tv.requestFocus(gtx)
	}
	if l.closeBtn.Clicked(gtx) && l.state != linkUp {
		// Not now: the tab bar of this frame still shows the tab.
		tv.app.post(func() { tv.app.closeSession(tv) })
	}
	if l.state == linkUp {
		return
	}
	title := "Not connected"
	switch {
	case tv.serial != nil:
		title = "Not connected. Waiting for the device…"
	case l.state == linkDialing:
		title = "Connection lost. Reconnecting…"
	case l.state == linkWaiting:
		left := l.retryAt.Sub(gtx.Now)
		sec := max(int((left+time.Second-1)/time.Second), 0)
		title = fmt.Sprintf("Connection lost. Reconnecting in %d s", sec)
		if sec > 0 {
			gtx.Execute(op.InvalidateCmd{At: l.retryAt.Add(-time.Duration(sec-1) * time.Second)})
		}
	}

	m := gtx.Dp(12)
	width := max(0, min(gtx.Dp(640), size.X-2*m))
	narrow := width < gtx.Dp(480)
	defer op.Offset(image.Pt((size.X-width)/2, m)).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, size.Y)}

	message := func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(label(th, 13, colText, title).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if l.reason == "" {
					return layout.Dimensions{}
				}
				c := colMuted
				if l.state == linkStopped {
					c = colDanger
				}
				t := label(th, 12, c, l.reason)
				t.MaxLines = 6
				t.Truncator = "…"
				return layout.Inset{Top: 2}.Layout(gtx, t.Layout)
			}),
		)
	}
	buttons := func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Point{}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if l.state == linkDialing {
					gtx = gtx.Disabled()
				}
				return smallButton(gtx, th, &l.retryBtn, btnPrimary, "Reconnect now")
			}),
			hspace(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return smallButton(gtx, th, &l.closeBtn, btnGhost, "Close")
			}),
		)
	}
	body, dims := recorded(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 10, Bottom: 10, Left: 14, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			if narrow {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, layout.Rigid(message), vspace(8), layout.Rigid(buttons))
			}
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx, layout.Flexed(1, message), hspace(12), layout.Rigid(buttons))
		})
	})
	border := colBorder
	if l.state == linkStopped {
		border = withAlpha(colDanger, 0x80)
	}
	shadow(gtx, dims, 10)
	fillRRect(gtx, dims, 10, colSurface2)
	strokeRRect(gtx, dims, 10, 1, border)
	l.bg.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{Size: dims} })
	body.Add(gtx.Ops)
}
