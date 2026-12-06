package ui

import (
	"context"
	"errors"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/conn"
	"go-ssh/internal/remotefs"
	"go-ssh/internal/transfer"
)

// sudoPanel is the panel's state for root shells. When the terminal is in
// a root shell the login user started ("sudo su", "sudo -i" …), probes and
// newly opened editors run as root through sudo, once it is unlocked.
type sudoPanel struct {
	sudo    *conn.Root
	user    string // login user, named in the password prompt
	loginPw string // login password, tried first; "" after a key login

	root      bool   // the terminal is in a root shell
	noFast    bool   // root SFTP cannot follow the root shell; probe through sudo
	busy      bool   // an unlock is running
	ask       bool   // show the password form
	dismissed bool   // "Not now" until the terminal leaves the root shell
	triedPw   bool   // the login password was tried and refused
	err       string // why sudo is not available

	pw        widget.Editor
	unlockBtn widget.Clickable
	notNowBtn widget.Clickable
	formTag   byte // presses on the form keep the keyboard
}

func (s *sudoPanel) init(sudo *conn.Root, user, loginPw string) {
	s.sudo, s.user, s.loginPw = sudo, user, loginPw
	s.pw.SingleLine = true
	s.pw.Submit = true
	s.pw.Mask = '•'
}

// useSudo reports whether probes and new editors run as root.
func (p *filePanel) useSudo() bool { return p.su.root && p.su.sudo.Ready() }

// editorFS is where a newly opened editor reads and saves. In a root shell
// that is the shell transport through sudo, so files the login user may not
// write can be edited. Either way the editor saves in place (cat > file, or
// SFTP truncate and write), so a file keeps its owner, group and permission
// bits.
func (p *filePanel) editorFS() (open func(context.Context) (transfer.RemoteFS, error), asRoot bool) {
	if !p.useSudo() {
		return p.cn.FS, false
	}
	return p.su.sudo.FS, true
}

// setRoot follows the terminal into and out of a root shell.
func (p *filePanel) setRoot(root bool) {
	s := &p.su
	if root == s.root {
		return
	}
	s.root = root
	s.ask, s.dismissed, s.err = false, false, ""
	if root && !s.sudo.Ready() && !s.busy {
		p.unlock(s.loginPw, true)
	}
	if !root {
		s.pw.SetText("")
	}
}

// unlock checks sudo in the background. auto is the attempt made when the
// root shell shows up: without a password, then with the login password.
func (p *filePanel) unlock(pw string, auto bool) {
	s := &p.su
	s.busy = true
	go func() {
		ctx, cancel := context.WithTimeout(p.ctx, panelProbeTimeout)
		defer cancel()
		var err error
		if auto || pw == "" {
			err = s.sudo.Unlock(ctx, "")
		}
		if pw != "" && (!auto || errors.Is(err, conn.ErrSudoPassword)) {
			err = s.sudo.Unlock(ctx, pw)
		}
		p.app.post(func() {
			s.busy = false
			if p.ctx.Err() != nil {
				return
			}
			switch {
			case err == nil:
				s.ask, s.err, s.noFast = false, "", false
				s.pw.SetText("")
				if s.root && p.open {
					p.refresh(remotefs.ModeList)
				}
			case errors.Is(err, conn.ErrSudoPassword):
				s.ask = !s.dismissed
				s.err = ""
				if auto && pw != "" {
					s.triedPw = true
				} else if !auto {
					s.err = "Wrong password."
				}
			default:
				s.ask, s.err = false, describeSudo(err)
			}
		})
	}()
}

// sudoFailed handles a refusal by sudo during a probe: back to listing as
// the login user, asking for the password again if that is the problem.
func (p *filePanel) sudoFailed(err error) {
	s := &p.su
	s.sudo.Lock()
	s.noFast = false
	if errors.Is(err, conn.ErrSudoPassword) {
		s.ask = !s.dismissed
		s.err = "sudo no longer accepts the password."
		return
	}
	s.err = describeSudo(err)
}

func describeSudo(err error) string {
	switch {
	case errors.Is(err, conn.ErrSudoDenied):
		return "This user may not use sudo, so files are listed without root rights."
	case errors.Is(err, context.DeadlineExceeded):
		return "sudo did not answer in time."
	}
	var se *conn.SudoError
	if errors.As(err, &se) {
		return "sudo: " + se.Error() + "."
	}
	return "sudo failed: " + err.Error()
}

// updateSudo handles the password form. It reports whether the form was
// pressed, which keeps the keyboard in the form.
func (p *filePanel) updateSudo(gtx layout.Context) (formPressed bool) {
	s := &p.su
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &s.formTag, Kinds: pointer.Press})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok && e.Kind == pointer.Press {
			formPressed = true
		}
	}
	submit := false
	for {
		ev, ok := s.pw.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			submit = true
		}
	}
	if s.unlockBtn.Clicked(gtx) {
		submit = true
	}
	if submit && s.ask && !s.busy && s.pw.Text() != "" {
		p.unlock(s.pw.Text(), false)
	}
	if s.notNowBtn.Clicked(gtx) {
		s.ask, s.dismissed, s.err = false, true, ""
		s.pw.SetText("")
		formPressed = false // hand the keyboard back to the terminal
	}
	return formPressed
}

// layoutSudo draws the password form or sudo's refusal above the listing.
func (p *filePanel) layoutSudo(gtx layout.Context, th *material.Theme) layout.Dimensions {
	s := &p.su
	if !s.root || p.useSudo() || (!s.ask && s.err == "") {
		return layout.Dimensions{}
	}
	return layout.Inset{Top: 10, Left: 10, Right: 10, Bottom: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		m := op.Record(gtx.Ops)
		dims := surface(gtx, colSurface2, colBorder, 10, layout.UniformInset(12), func(gtx layout.Context) layout.Dimensions {
			if !s.ask {
				return label(th, 12, colDanger, s.err).Layout(gtx)
			}
			msg := "The terminal is in a root shell. Enter the sudo password of " + orDefault(s.user, "the login user") +
				" to work with files as root."
			if s.triedPw {
				msg = "The terminal is in a root shell. sudo did not accept the login password of " +
					orDefault(s.user, "the login user") + "; enter the sudo password to work with files as root."
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := label(th, 13, colText, "Root shell")
					l.Font.Weight = font.SemiBold
					return l.Layout(gtx)
				}),
				vspace(4),
				layout.Rigid(label(th, 12, colMuted, msg).Layout),
				vspace(10),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					border := colBorder
					if gtx.Focused(&s.pw) {
						border = colAccent
					}
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return surface(gtx, colBg, border, 8, layout.Inset{Top: 8, Bottom: 8, Left: 10, Right: 10},
						func(gtx layout.Context) layout.Dimensions {
							e := material.Editor(th, &s.pw, "sudo password")
							e.Color = colText
							e.HintColor = withAlpha(colMuted, 0x90)
							e.SelectionColor = withAlpha(colAccent, 0x60)
							e.TextSize = 13
							if s.busy {
								gtx = gtx.Disabled()
							}
							return e.Layout(gtx)
						})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if s.err == "" {
						return layout.Dimensions{}
					}
					return layout.Inset{Top: 6}.Layout(gtx, label(th, 12, colDanger, s.err).Layout)
				}),
				vspace(10),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							if !s.busy {
								return layout.Dimensions{}
							}
							return spinner(gtx, gtx.Dp(14), colAccent)
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return button(gtx, th, &s.notNowBtn, btnGhost, "Not now")
						}),
						hspace(8),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							if s.busy || s.pw.Text() == "" {
								gtx = gtx.Disabled()
							}
							return button(gtx, th, &s.unlockBtn, btnPrimary, "Unlock")
						}),
					)
				}),
			)
		})
		call := m.Stop()
		area := clip.Rect{Max: dims.Size}.Push(gtx.Ops)
		event.Op(gtx.Ops, &s.formTag)
		call.Add(gtx.Ops)
		area.Pop()
		return dims
	})
}

// errNoFastPath: the server cannot read the root shell's directory over
// root SFTP; the panel uses the probe through sudo instead.
var errNoFastPath = errors.New("no root SFTP path")

// rootProbe finds and lists the root shell's directory without running
// sudo on every probe. The probe runs as the login user, which is enough to
// find the root shell's process; root SFTP (one sudo call when it opens)
// reads that process's directory from /proc and lists it. It fails with
// errNoFastPath when root file access is not SFTP or the server has no
// /proc.
func rootProbe(ctx context.Context, cn *conn.Conn, hint remotefs.Hint, mode remotefs.Mode, onDir func(remotefs.Result)) (remotefs.Result, error) {
	root := cn.Root()
	if _, err := root.FS(ctx); err != nil {
		return remotefs.Result{}, err
	}
	if root.Method() != "sftp" {
		return remotefs.Result{}, errNoFastPath
	}
	res, err := remotefs.Probe(ctx, cn, hint, remotefs.ModeCWD, nil)
	if err != nil || !res.Root || res.RPID <= 0 {
		// Out of the root shell: the caller sees Root unset and lists
		// again as the login user.
		return res, err
	}
	dir, err := root.CWD(ctx, res.RPID)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, errNoFastPath
	}
	res.Dir, res.Source = dir, remotefs.SourceShell
	if onDir != nil {
		onDir(res)
	}
	if mode == remotefs.ModeCWD {
		return res, nil
	}
	res.Entries, res.Truncated, err = root.List(ctx, dir, 0)
	res.Listed = err == nil
	return res, err
}

// rootChip marks the panel and editors that work as root.
func rootChip(gtx layout.Context, th *material.Theme) layout.Dimensions {
	return surface(gtx, withAlpha(colDanger, 0x22), withAlpha(colDanger, 0x60), 999, layout.Inset{Top: 2, Bottom: 2, Left: 7, Right: 7},
		func(gtx layout.Context) layout.Dimensions {
			l := label(th, 11, colDanger, "root")
			l.Font.Weight = font.SemiBold
			return l.Layout(gtx)
		})
}
