package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/widget"

	"go-ssh/internal/config"
	"go-ssh/internal/configsync"
)

// syncTimeout bounds one sync, all retries included.
const syncTimeout = 90 * time.Second

// syncState tracks the background sync of config.yaml. It is owned by the
// UI goroutine.
type syncState struct {
	// running is set while a sync is under way; again asks for another one
	// when it ends, for a change made meanwhile.
	running, again bool
	// gen counts the local changes to the connections, so a sync result
	// can tell whether the connections changed while it ran.
	gen       uint64
	status    string
	statusErr bool

	form syncForm
}

// syncForm is the sync settings card.
type syncForm struct {
	open                        bool
	url, token, passphrase, pin widget.Editor
	settings, now, save, cancel widget.Clickable
	off                         widget.Clickable
	err                         string
}

func (f *syncForm) editors() []*widget.Editor {
	return []*widget.Editor{&f.url, &f.token, &f.passphrase, &f.pin}
}

// show opens the form with the current settings.
func (f *syncForm) show(s *config.SyncSettings) {
	for _, e := range f.editors() {
		e.SingleLine = true
	}
	f.token.Mask = '•'
	f.passphrase.Mask = '•'
	var v config.SyncSettings
	if s != nil {
		v = *s
	}
	f.url.SetText(v.URL)
	f.token.SetText(v.Token)
	f.passphrase.SetText(v.Passphrase)
	f.pin.SetText(v.CertSHA256)
	f.err = ""
	f.open = true
}

func (f *syncForm) values() config.SyncSettings {
	return config.SyncSettings{
		URL:        strings.TrimSpace(f.url.Text()),
		Token:      strings.TrimSpace(f.token.Text()),
		Passphrase: f.passphrase.Text(),
		CertSHA256: strings.TrimSpace(f.pin.Text()),
	}
}

// saveConfig writes config.yaml after a change to the connections and
// syncs the change.
func (a *App) saveConfig() error {
	a.sync.gen++
	if err := a.store.Save(a.cfg); err != nil {
		return err
	}
	a.startSync()
	return nil
}

// startSync syncs the connections in the background, or, while a sync is
// running, asks for another one after it.
func (a *App) startSync() {
	if a.store.Path == "" || !a.cfg.Sync.Enabled() {
		return
	}
	if a.sync.running {
		a.sync.again = true
		return
	}
	a.sync.running = true
	a.sync.status, a.sync.statusErr = "Syncing…", false
	settings := *a.cfg.Sync
	local := config.CloneConnections(a.cfg.Connections)
	gen := a.sync.gen
	statePath := configsync.StatePath(a.store.Path)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
		defer cancel()
		st, err := configsync.LoadState(statePath)
		var res *configsync.Result
		if err == nil {
			res, err = configsync.Sync(ctx, settings, local, st)
		}
		a.post(func() { a.finishSync(settings, local, gen, statePath, res, err) })
	}()
}

// finishSync stores the result of a sync on the UI goroutine. local is the
// copy of the connections the sync started from.
func (a *App) finishSync(settings config.SyncSettings, local []config.Connection, gen uint64,
	statePath string, res *configsync.Result, err error) {
	a.sync.running = false
	defer func() {
		if a.sync.again {
			a.sync.again = false
			a.startSync()
		}
		a.w.Invalidate()
	}()
	if !a.cfg.Sync.Enabled() || a.cfg.Sync.URL != settings.URL {
		// turned off or pointed elsewhere meanwhile
		a.sync.status, a.sync.statusErr = "", false
		return
	}
	if err != nil {
		a.syncFailed(err)
		return
	}
	next := res.Connections
	if gen != a.sync.gen {
		// The connections changed while the sync ran: keep that change on
		// top of what the sync brought, and push it with another sync.
		next, _ = configsync.Merge(local, a.cfg.Connections, res.Connections)
		a.sync.again = true
	}
	if !configsync.SameSet(next, a.cfg.Connections) {
		a.cfg.Connections = next
		if err := a.store.Save(a.cfg); err != nil {
			a.syncFailed(fmt.Errorf("cannot save config.yaml: %w", err))
			return
		}
	}
	// Only now that config.yaml has the result may the state say so;
	// otherwise the next sync would take the missing entries as deleted.
	if err := configsync.SaveState(statePath, res.State); err != nil {
		a.syncFailed(fmt.Errorf("cannot save the sync state: %w", err))
		return
	}
	msg := "Synced at " + time.Now().Format("15:04")
	for _, c := range res.Conflicts {
		msg += fmt.Sprintf(". Changed on two devices: %s (%s); kept this device's", c.Label, strings.Join(c.Fields, ", "))
	}
	a.sync.status, a.sync.statusErr = msg, false
}

func (a *App) syncFailed(err error) {
	var msg string
	switch {
	case errors.Is(err, configsync.ErrDecrypt):
		msg = "Sync failed: wrong passphrase, or the synced file is damaged. Nothing was uploaded."
	case errors.Is(err, context.DeadlineExceeded):
		msg = "Sync failed: the server did not answer in time."
	default:
		msg = "Sync failed: " + err.Error()
	}
	a.sync.status, a.sync.statusErr = msg, true
	if a.current() != nil {
		a.tabs.notify(msg, true)
	}
}

// handleSyncForm processes the sync buttons.
func (a *App) handleSyncForm(gtx layout.Context) {
	f := &a.sync.form
	if f.settings.Clicked(gtx) {
		f.show(a.cfg.Sync)
	}
	if f.now.Clicked(gtx) {
		a.startSync()
	}
	if f.cancel.Clicked(gtx) {
		f.open = false
	}
	if f.off.Clicked(gtx) {
		a.cfg.Sync = nil
		if err := a.store.Save(a.cfg); err != nil {
			f.err = "Cannot save config.yaml: " + err.Error()
			return
		}
		a.sync.status, a.sync.statusErr = "", false
		f.open = false
	}
	if f.save.Clicked(gtx) {
		v := f.values()
		switch {
		case v.URL == "":
			f.err = "Enter the URL of the sync file."
			return
		case v.Passphrase == "":
			f.err = "Enter a passphrase. Every device needs the same one."
			return
		}
		if err := configsync.Check(v); err != nil {
			f.err = err.Error()
			return
		}
		a.cfg.Sync = &v
		if err := a.store.Save(a.cfg); err != nil {
			f.err = "Cannot save config.yaml: " + err.Error()
			return
		}
		f.open = false
		a.startSync()
	}
}

// syncRow is the sync line at the foot of the connect card.
func (a *App) syncRow(gtx layout.Context) layout.Dimensions {
	th := a.th
	f := &a.sync.form
	enabled := a.cfg.Sync.Enabled()
	text, c := "Sync connections with other devices through a go-fs server.", colMuted
	switch {
	case a.sync.status != "":
		text = a.sync.status
		if a.sync.statusErr {
			c = colDanger
		}
	case enabled:
		text = "Sync is on."
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			l := label(th, 12, c, text)
			l.MaxLines = 3
			l.Truncator = "…"
			return l.Layout(gtx)
		}),
		hspace(8),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if !enabled {
				return layout.Dimensions{}
			}
			if a.sync.running {
				gtx = gtx.Disabled()
			}
			return layout.Inset{Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &f.now, btnGhost, "Sync now")
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			txt := "Set up"
			if enabled {
				txt = "Settings"
			}
			return button(gtx, th, &f.settings, btnGhost, txt)
		}),
	)
}

// syncContent is the sync settings card, shown in place of the connect
// form.
func (a *App) syncContent(gtx layout.Context) layout.Dimensions {
	f := &a.sync.form
	th := a.th
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(th, 24, colText, "Sync")
			l.Font.Weight = font.Bold
			return l.Layout(gtx)
		}),
		vspace(4),
		layout.Rigid(label(th, 13, colMuted, "Stored connections are kept in one file on a go-fs server, "+
			"encrypted on this device with the passphrase. Use the same URL, token and passphrase on every device.").Layout),
		vspace(20),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.url, "File URL", "https://fs.example/go-ssh/config.sync", true)
		}),
		vspace(14),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.token, "go-fs token", "Bearer token for the file", false)
		}),
		vspace(14),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.passphrase, "Passphrase", "Encrypts the file", false)
		}),
		vspace(14),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.pin, "Certificate SHA-256 (optional)", "Only for a self-signed certificate", true)
		}),
		vspace(18),
	}
	if f.err != "" {
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return surface(gtx, colDangerBg, withAlpha(colDanger, 0x50), 10, layout.UniformInset(12),
						label(th, 13, colDanger, f.err).Layout)
				})
			}),
			vspace(16),
		)
	}
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		btns := []layout.FlexChild{
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return button(gtx, th, &f.save, btnPrimary, "Save and sync")
				})
			}),
			hspace(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &f.cancel, btnGhost, "Cancel")
			}),
		}
		if a.cfg.Sync != nil {
			btns = append(btns, hspace(8), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &f.off, btnDanger, "Turn off")
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, btns...)
	}))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}
