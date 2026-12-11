package ui

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/widget"

	"go-ssh/internal/config"
	"go-ssh/internal/configsync"
)

// lockMode is what the password card asks for.
type lockMode int

const (
	lockNone    lockMode = iota
	lockCreate           // first start: choose a password
	lockUnlock           // every start: enter the password
	lockMigrate          // a plaintext config.yaml: choose a password to encrypt it
	lockChange           // change the password
	lockRemote           // take the password another device encrypted the synced file with
)

// lockState is the password card shown in place of the connect card. It
// is owned by the UI goroutine.
type lockState struct {
	mode lockMode
	// current is the password to unlock with (unlock, change, remote); pw
	// and confirm are a new one (create, migrate, change).
	current, pw, confirm widget.Editor
	submit, cancel       widget.Clickable
	// reset starts over with a new config when the password is forgotten;
	// resetAsk shows the question, resetYes and resetNo answer it.
	reset, resetYes, resetNo widget.Clickable
	resetAsk                 bool
	busy                     bool
	err                      string
	focus                    *widget.Editor
	scroll                   layout.List
}

func (l *lockState) editors() []*widget.Editor {
	return []*widget.Editor{&l.current, &l.pw, &l.confirm}
}

// fields returns the editors mode shows, in order.
func (l *lockState) fields() []*widget.Editor {
	switch l.mode {
	case lockUnlock, lockRemote:
		return []*widget.Editor{&l.current}
	case lockChange:
		return []*widget.Editor{&l.current, &l.pw, &l.confirm}
	case lockCreate, lockMigrate:
		return []*widget.Editor{&l.pw, &l.confirm}
	}
	return nil
}

// openLock shows the password card in mode.
func (a *App) openLock(mode lockMode) {
	l := &a.lock
	*l = lockState{mode: mode, scroll: l.scroll}
	for _, e := range l.editors() {
		e.SingleLine = true
		e.Submit = true
		e.Mask = '•'
	}
	if f := l.fields(); len(f) > 0 {
		l.focus = f[0]
	}
	a.sync.form.open = false
	a.w.Invalidate()
}

// closeLock hides the password card and clears what was typed.
func (a *App) closeLock() {
	for _, e := range a.lock.editors() {
		e.SetText("")
	}
	a.lock = lockState{scroll: a.lock.scroll}
	a.form.focusOnce = false
	a.w.Invalidate()
}

// newPassword checks the new password and its repetition.
func (l *lockState) newPassword() (string, error) {
	pw := l.pw.Text()
	switch {
	case len([]rune(pw)) < config.MinPasswordLen:
		return "", fmt.Errorf("Use at least %d characters.", config.MinPasswordLen)
	case pw != l.confirm.Text():
		return "", errors.New("The passwords do not match.")
	}
	return pw, nil
}

// submitLock acts on the card. Key derivation takes a moment, so it runs
// in the background; the files are written back on the UI goroutine, where
// the key is cached and the config is owned.
func (a *App) submitLock() {
	l := &a.lock
	if l.busy {
		return
	}
	l.err = ""
	path := a.loc.Path()
	switch l.mode {
	case lockUnlock:
		pw := l.current.Text()
		if pw == "" {
			return
		}
		a.runLock(func() func() {
			st, cfg, err := config.Open(path, pw)
			return func() {
				if err != nil {
					a.lockFailed(err)
					return
				}
				a.unlocked(st, cfg)
				a.cleanupLegacy()
			}
		})

	case lockCreate:
		pw, err := l.newPassword()
		if err != nil {
			l.err = err.Error()
			return
		}
		a.runLock(func() func() {
			st, err := config.NewStore(path, pw)
			return func() {
				if err == nil {
					cfg := &config.Config{}
					if err = st.SaveVerified(cfg); err == nil {
						a.unlocked(st, cfg)
						return
					}
				}
				a.lockFailed(err)
			}
		})

	case lockMigrate:
		pw, err := l.newPassword()
		if err != nil {
			l.err = err.Error()
			return
		}
		legacy := a.loc.LegacyPath()
		a.runLock(func() func() {
			cfg, err := config.LoadPlain(legacy)
			var st *config.Store
			if err == nil {
				st, err = config.NewStore(path, pw)
			}
			return func() {
				if err == nil {
					cfg.AdoptPassword(pw)
					err = st.SaveVerified(cfg)
				}
				if err != nil {
					a.lockFailed(err)
					return
				}
				a.unlocked(st, cfg)
				a.cleanupLegacy()
			}
		})

	case lockChange:
		old := a.store.Password()
		if subtle.ConstantTimeCompare([]byte(l.current.Text()), []byte(old)) != 1 {
			l.err = "The current password is wrong."
			return
		}
		pw, err := l.newPassword()
		if err == nil && pw == old {
			err = errors.New("The new password is the same as the current one.")
		}
		if err != nil {
			l.err = err.Error()
			return
		}
		a.runLock(func() func() {
			st, err := config.NewStore(path, pw)
			return func() {
				if err != nil {
					a.lockFailed(err)
					return
				}
				// The synced file stays readable with the old password until
				// the next sync has encrypted it with the new one.
				if a.cfg.Sync.Enabled() {
					a.cfg.Sync.AddLegacy(old)
				}
				a.rekey(st, "Password changed.")
			}
		})

	case lockRemote:
		pw := l.current.Text()
		if pw == "" || !a.cfg.Sync.Enabled() {
			return
		}
		settings := *a.cfg.Sync
		a.runLock(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
			defer cancel()
			err := configsync.Probe(ctx, settings, pw)
			var st *config.Store
			if err == nil {
				st, err = config.NewStore(path, pw)
			}
			return func() {
				if errors.Is(err, configsync.ErrDecrypt) {
					a.lock.busy = false
					a.lock.err = "The synced file does not open with this password either."
					return
				}
				if err != nil {
					a.lockFailed(err)
					return
				}
				// The other device's password is this device's one now; the
				// synced file needs no other.
				a.cfg.Sync.LegacyPassphrases = nil
				a.rekey(st, "The app password is now the one of the synced file.")
			}
		})
	}
}

// runLock runs work in the background with the card busy; work returns
// what to do with its result on the UI goroutine.
func (a *App) runLock(work func() func()) {
	a.lock.busy = true
	go func() {
		done := work()
		a.post(func() {
			a.lock.busy = false
			done()
		})
	}()
}

func (a *App) lockFailed(err error) {
	a.lock.busy = false
	if errors.Is(err, config.ErrWrongPassword) {
		a.lock.err = "Wrong password."
		a.lock.current.SetText("")
		a.lock.focus = &a.lock.current
		return
	}
	a.lock.err = err.Error()
}

// unlocked makes st and cfg the open config and leaves the card.
func (a *App) unlocked(st *config.Store, cfg *config.Config) {
	a.store, a.cfg = st, cfg
	a.cfgPath = st.Path
	a.closeLock()
	a.startSync()
}

// rekey writes the config and the sync state with the store of a new
// password, then syncs, so the synced file follows.
func (a *App) rekey(st *config.Store, msg string) {
	old := a.store
	statePath := configsync.StatePath(st.Path)
	state, stateErr := configsync.LoadState(statePath, old)
	if err := st.SaveVerified(a.cfg); err != nil {
		a.lockFailed(err)
		return
	}
	a.store = st
	// Without a state the next sync merges without a base and loses
	// nothing, so a state that cannot be carried over is dropped.
	if stateErr != nil || configsync.SaveState(statePath, st, state) != nil {
		config.RemoveIfExists(statePath)
	}
	a.closeLock()
	a.setStatus(msg, false)
	a.sync.wrongPassword = false
	a.startSync()
}

// cleanupLegacy encrypts a plaintext sync state of an older version and
// removes the plaintext files, after a migration or an unlock that follows
// an interrupted one.
func (a *App) cleanupLegacy() {
	err := configsync.MigrateState(a.store)
	if err == nil {
		err = config.RemoveIfExists(a.loc.LegacyPath())
	}
	if err != nil {
		a.setStatus("The config is encrypted, but the old plaintext files could not be removed: "+err.Error(), true)
	}
}

// startOver sets the config that cannot be opened aside and asks for a new
// password.
func (a *App) startOver() {
	path := a.loc.Path()
	err := config.SetAside(path)
	if err == nil {
		err = config.SetAside(configsync.StatePath(path))
	}
	if err != nil {
		a.lock.err = "Cannot set the old config aside: " + err.Error()
		a.lock.resetAsk = false
		return
	}
	a.openLock(lockCreate)
	a.setStatus("The old config file was kept as "+config.FileName+".old.", false)
}

// handleLock processes the card's input.
func (a *App) handleLock(gtx layout.Context) {
	l := &a.lock
	submit := false
	for _, e := range l.editors() {
		for {
			ev, ok := e.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok {
				submit = true
			}
		}
	}
	if l.submit.Clicked(gtx) {
		submit = true
	}
	if l.cancel.Clicked(gtx) && !l.busy {
		a.closeLock()
		return
	}
	if l.reset.Clicked(gtx) {
		l.resetAsk = true
	}
	if l.resetNo.Clicked(gtx) {
		l.resetAsk = false
	}
	if l.resetYes.Clicked(gtx) && !l.busy {
		a.startOver()
		return
	}
	if submit {
		a.submitLock()
	}
	if l.focus != nil {
		gtx.Execute(keyFocus(l.focus))
		l.focus = nil
	}
}

// lockText returns the title, explanation and button text of mode.
func lockText(mode lockMode) (title, text, action string) {
	switch mode {
	case lockCreate:
		return "Choose a password",
			"Stored connections are encrypted with this password. You enter it at every start. " +
				"It also encrypts the synced file, so use the same one on every device you sync. " +
				"It cannot be recovered if you forget it.",
			"Set password"
	case lockMigrate:
		return "Protect your connections",
			"go-ssh now encrypts the stored connections. Choose a password; you enter it at every start. " +
				"config.yaml is then encrypted and the plaintext file removed. " +
				"If you sync, use the same password on every device.",
			"Encrypt"
	case lockChange:
		return "Change password",
			"The config file and the synced file are encrypted with the new password. " +
				"Other devices that sync ask for it on their next sync.",
			"Change password"
	case lockRemote:
		return "Password of the synced file",
			"The synced file was encrypted with another password, most likely changed on another device. " +
				"Enter that password; it becomes this device's app password too.",
			"Use password"
	}
	return "Unlock go-ssh", "Enter the password that encrypts your stored connections.", "Unlock"
}

// layoutLock draws the password card.
func (a *App) layoutLock(gtx layout.Context) layout.Dimensions {
	a.handleLock(gtx)
	paintBg(gtx, colBg)
	return layoutCard(gtx, &a.lock.scroll, a.lockContent)
}

func (a *App) lockContent(gtx layout.Context) layout.Dimensions {
	l := &a.lock
	th := a.th
	title, text, action := lockText(l.mode)
	if l.busy {
		action = "Working…"
		if l.mode == lockUnlock {
			action = "Unlocking…"
		}
	}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			t := label(th, 24, colText, title)
			t.Font.Weight = font.Bold
			return t.Layout(gtx)
		}),
		vspace(4),
		layout.Rigid(label(th, 13, colMuted, text).Layout),
		vspace(20),
	}
	names := map[*widget.Editor][2]string{
		&l.current: {"Password", ""},
		&l.pw:      {"New password", fmt.Sprintf("At least %d characters", config.MinPasswordLen)},
		&l.confirm: {"Repeat new password", ""},
	}
	switch l.mode {
	case lockChange:
		names[&l.current] = [2]string{"Current password", ""}
	case lockRemote:
		names[&l.current] = [2]string{"Password of the synced file", ""}
	}
	for _, e := range l.fields() {
		n := names[e]
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if l.busy {
					gtx = gtx.Disabled()
				}
				return field(gtx, th, e, n[0], n[1], false)
			}),
			vspace(14),
		)
	}
	children = append(children, vspace(4))

	status, statusErr := l.err, true
	if status == "" && a.status != "" {
		status, statusErr = a.status, a.statusErr
	}
	if status != "" {
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				c, bg := colMuted, withAlpha(colSurface2, 0xff)
				if statusErr {
					c, bg = colDanger, colDangerBg
				}
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return surface(gtx, bg, withAlpha(c, 0x50), 10, layout.UniformInset(12), label(th, 13, c, status).Layout)
				})
			}),
			vspace(16),
		)
	}

	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		btns := []layout.FlexChild{
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				if l.busy {
					gtx = gtx.Disabled()
				}
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return button(gtx, th, &l.submit, btnPrimary, action)
				})
			}),
		}
		if (l.mode == lockChange || l.mode == lockRemote) && !l.busy {
			btns = append(btns, hspace(8), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &l.cancel, btnGhost, "Cancel")
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, btns...)
	}))

	if l.mode == lockUnlock && !l.busy {
		children = append(children, vspace(18), layout.Rigid(divider), vspace(14),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if !l.resetAsk {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, label(th, 12, colMuted, "Forgot the password?").Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return button(gtx, th, &l.reset, btnGhost, "Start over")
						}),
					)
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(label(th, 12, colDanger, "Start with an empty config and a new password? "+
						"The stored connections are lost on this device, unless sync brings them back "+
						"(set it up again with the same password as the other devices). "+
						"The old file is kept as "+config.FileName+".old.").Layout),
					vspace(10),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
								return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
									return button(gtx, th, &l.resetYes, btnDanger, "Start over")
								})
							}),
							hspace(8),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return button(gtx, th, &l.resetNo, btnGhost, "Cancel")
							}),
						)
					}),
				)
			}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// passwordRow is the app password line at the foot of the connect card.
func (a *App) passwordRow(gtx layout.Context) layout.Dimensions {
	th := a.th
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return label(th, 12, colMuted, "Stored connections are encrypted with the app password.").Layout(gtx)
		}),
		hspace(8),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return button(gtx, th, &a.sync.form.changePassword, btnGhost, "Change password")
		}),
	)
}
