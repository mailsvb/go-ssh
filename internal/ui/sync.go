package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/widget"

	"go-ssh/internal/config"
	"go-ssh/internal/configsync"
)

// syncTimeout bounds one sync, all retries included.
const syncTimeout = 90 * time.Second

// syncState tracks the background sync of the connections. It is owned by
// the UI goroutine.
type syncState struct {
	// running is set while a sync is under way; again asks for another one
	// when it ends, for a change made meanwhile.
	running, again bool
	// gen counts the local changes to the connections, so a sync result
	// can tell whether the connections changed while it ran.
	gen       uint64
	status    string
	statusErr bool
	// wrongPassword is set when the remote file did not open with the app
	// password, so the sync row offers to enter the other device's one.
	wrongPassword bool

	form syncForm
}

// syncForm is the sync section of the settings card.
type syncForm struct {
	url, token, pin               widget.Editor
	now, save, off, enterPassword widget.Clickable
	err                           string
}

func (f *syncForm) editors() []*widget.Editor {
	return []*widget.Editor{&f.url, &f.token, &f.pin}
}

// show fills the form with the current settings.
func (f *syncForm) show(s *config.SyncSettings) {
	for _, e := range f.editors() {
		e.SingleLine = true
	}
	f.token.Mask = '•'
	var v config.SyncSettings
	if s != nil {
		v = *s
	}
	f.url.SetText(v.URL)
	f.token.SetText(v.Token)
	f.pin.SetText(v.CertSHA256)
	f.err = ""
}

// values returns the settings in the form on top of old, whose earlier
// passwords of the same remote file are kept.
func (f *syncForm) values(old *config.SyncSettings) config.SyncSettings {
	v := config.SyncSettings{
		URL:        strings.TrimSpace(f.url.Text()),
		Token:      strings.TrimSpace(f.token.Text()),
		CertSHA256: strings.TrimSpace(f.pin.Text()),
	}
	if old != nil && old.URL == v.URL {
		v.LegacyPassphrases = slices.Clone(old.LegacyPassphrases)
	}
	return v
}

// errNoConfig is returned when there is no config file to write.
var errNoConfig = errors.New("the config file is not open")

// storeConfig writes the config file as it is now. Every change to the
// connections ends here, so the tray menu follows them.
func (a *App) storeConfig() error {
	a.updateTray()
	if a.store == nil {
		return errNoConfig
	}
	return a.store.Save(a.cfg)
}

// saveConfig writes the config file after a change to the connections and
// syncs the change.
func (a *App) saveConfig() error {
	a.sync.gen++
	if err := a.storeConfig(); err != nil {
		return err
	}
	a.startSync()
	return nil
}

// syncedConfig is the part of the config that is synced.
type syncedConfig struct {
	conns  []config.Connection
	serial []config.SerialConnection
	view   string
}

// startSync syncs the connections in the background, or, while a sync is
// running, asks for another one after it.
func (a *App) startSync() {
	if a.store == nil || !a.cfg.Sync.Enabled() {
		return
	}
	if a.sync.running {
		a.sync.again = true
		return
	}
	a.sync.running = true
	a.sync.status, a.sync.statusErr, a.sync.wrongPassword = "Syncing…", false, false
	settings := a.cfg.Clone().Sync
	store := a.store
	local := syncedConfig{conns: config.CloneConnections(a.cfg.Connections)}
	local.serial, local.view = slices.Clone(a.cfg.Serial), a.cfg.View
	gen := a.sync.gen
	statePath := configsync.StatePath(store.Path)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
		defer cancel()
		st, err := configsync.LoadState(statePath, store)
		if err != nil {
			// An unreadable state only costs the base of the merge.
			st, err = &configsync.State{}, nil
		}
		res, err := configsync.Sync(ctx, *settings, store.Password(), local.conns, local.serial, local.view, st)
		a.post(func() { a.finishSync(*settings, store.Password(), local, gen, statePath, res, err) })
	}()
}

// finishSync stores the result of a sync on the UI goroutine. settings and
// password are the ones the sync ran with, local is what it started from.
func (a *App) finishSync(settings config.SyncSettings, password string, local syncedConfig, gen uint64,
	statePath string, res *configsync.Result, err error) {
	a.sync.running = false
	defer func() {
		if a.sync.again {
			a.sync.again = false
			a.startSync()
		}
		a.w.Invalidate()
	}()
	if a.store == nil || !a.cfg.Sync.Enabled() || a.cfg.Sync.URL != settings.URL {
		// turned off or pointed elsewhere meanwhile
		a.sync.status, a.sync.statusErr = "", false
		return
	}
	if err != nil {
		a.syncFailed(err)
		return
	}
	next, nextSerial, nextView := res.Connections, res.Serial, res.View
	if gen != a.sync.gen {
		// The connections changed while the sync ran: keep that change on
		// top of what the sync brought, and push it with another sync.
		next, _ = configsync.Merge(local.conns, a.cfg.Connections, res.Connections)
		nextSerial, _ = configsync.MergeSerial(local.serial, a.cfg.Serial, res.Serial)
		nextView = configsync.MergeView(local.view, a.cfg.View, res.View)
		a.sync.again = true
	}
	changed := !configsync.SameSet(next, a.cfg.Connections)
	if changed {
		a.cfg.Connections = next
	}
	if !configsync.SameSerial(nextSerial, a.cfg.Serial) {
		a.cfg.Serial = nextSerial
		changed = true
	}
	if nextView != a.cfg.View {
		a.cfg.View = nextView
		changed = true
	}
	if password == a.store.Password() && len(settings.LegacyPassphrases) > 0 {
		// The remote file opens with the app password now.
		a.cfg.Sync.DropLegacy(settings.LegacyPassphrases)
		changed = true
	} else if password != a.store.Password() {
		// The password changed meanwhile: the remote file still needs it.
		a.sync.again = true
	}
	if changed {
		if err := a.storeConfig(); err != nil {
			a.syncFailed(fmt.Errorf("cannot save the config file: %w", err))
			return
		}
	}
	// Only now that the config file has the result may the state say so;
	// otherwise the next sync would take the missing entries as deleted.
	if err := configsync.SaveState(statePath, a.store, res.State); err != nil {
		a.syncFailed(fmt.Errorf("cannot save the sync state: %w", err))
		return
	}
	msg := "Synced at " + time.Now().Format("15:04")
	if res.Rekeyed {
		msg += ", now encrypted with the app password"
	}
	for _, c := range res.Conflicts {
		msg += fmt.Sprintf(". Changed on two devices: %s (%s); kept this device's", c.Label, strings.Join(c.Fields, ", "))
	}
	a.sync.status, a.sync.statusErr = msg, false
}

func (a *App) syncFailed(err error) {
	var msg string
	switch {
	case errors.Is(err, configsync.ErrDecrypt):
		msg = "Sync failed: the synced file needs another password. Nothing was uploaded."
		a.sync.wrongPassword = true
	case errors.Is(err, context.DeadlineExceeded):
		msg = "Sync failed: the server did not answer in time."
	default:
		msg = "Sync failed: " + err.Error()
	}
	a.sync.status, a.sync.statusErr = msg, true
	// The sync section shows the status itself.
	if a.current() != nil || !a.settings.open || a.settings.section != settingsSync {
		a.showErrorFix(msg, "Sync settings", settingsSync)
	}
}

// handleSyncForm processes the sync buttons.
func (a *App) handleSyncForm(gtx layout.Context) {
	f := &a.sync.form
	if f.now.Clicked(gtx) {
		a.startSync()
	}
	if f.enterPassword.Clicked(gtx) {
		a.openLock(lockRemote)
	}
	if f.off.Clicked(gtx) {
		a.cfg.Sync = nil
		if err := a.storeConfig(); err != nil {
			f.err = "Cannot save the config file: " + err.Error()
			return
		}
		a.sync.status, a.sync.statusErr, a.sync.wrongPassword = "", false, false
		f.show(nil)
	}
	if f.save.Clicked(gtx) {
		v := f.values(a.cfg.Sync)
		if v.URL == "" {
			f.err = "Enter the URL of the sync file."
			return
		}
		if err := configsync.Check(v); err != nil {
			f.err = err.Error()
			return
		}
		a.cfg.Sync = &v
		if err := a.storeConfig(); err != nil {
			f.err = "Cannot save the config file: " + err.Error()
			return
		}
		f.err = ""
		a.startSync()
	}
}

// syncRow shows how the last sync went, with a button to sync again or to
// enter the password another device set. It is only shown while sync is on.
func (a *App) syncRow(gtx layout.Context) layout.Dimensions {
	th := a.th
	f := &a.sync.form
	text, c := "Sync is on.", colMuted
	if a.sync.status != "" {
		text = a.sync.status
		if a.sync.statusErr {
			c = colDanger
		}
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			l := label(th, 12, c, text)
			return l.Layout(gtx)
		}),
		hspace(8),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if a.sync.wrongPassword && !a.sync.running {
				return button(gtx, th, &f.enterPassword, btnGhost, "Enter password")
			}
			if a.sync.running {
				gtx = gtx.Disabled()
			}
			return button(gtx, th, &f.now, btnGhost, "Sync now")
		}),
	)
}

// syncContent is the sync section of the settings card.
func (a *App) syncContent(gtx layout.Context) layout.Dimensions {
	f := &a.sync.form
	th := a.th
	children := []layout.FlexChild{
		vspace(4),
		layout.Rigid(label(th, 13, colMuted, "Stored connections are kept in one file on a go-fs server, "+
			"encrypted on this device with the app password. Use the same URL, token and app password on every device.").Layout),
		vspace(16),
	}
	if a.cfg.Sync.Enabled() {
		children = append(children, layout.Rigid(a.syncRow), vspace(16))
	}
	children = append(children,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.url, "File URL", "https://fs.example/go-ssh/config.sync", true)
		}),
		vspace(fieldGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.token, "go-fs token", "Bearer token for the file", false)
		}),
		vspace(fieldGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.pin, "Certificate SHA-256 (optional)", "Only for a self-signed certificate", true)
		}),
		vspace(18),
	)
	children = append(children, formMessage(th, f.err, "")...)
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		btns := []layout.FlexChild{
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return button(gtx, th, &f.save, btnPrimary, "Save and sync")
				})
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
