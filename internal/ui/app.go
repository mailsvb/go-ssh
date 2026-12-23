// Package ui implements the Gio user interface of go-ssh.
package ui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"sync"

	"gioui.org/app"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/widget/material"

	"go-ssh/internal/config"
	"go-ssh/internal/conn"
	"go-ssh/internal/native"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/sshkey"
)

// AppName is shown in the window title.
const AppName = "go-ssh"

// App is the whole application state. All fields are owned by the UI
// goroutine; background work hands results back through post.
type App struct {
	w  *app.Window
	th *material.Theme

	// store is the open config file, nil until it is unlocked.
	store   *config.Store
	cfg     *config.Config
	cfgPath string
	// loc is where the config file lives; lock asks for its password.
	loc  config.Location
	lock lockState

	// form holds the fields of the connection editor, which edit shows.
	form    *connectForm
	edit    connEditor
	dash    dashboard
	delConf deleteConfirm
	overlay *hostKeyOverlay
	// sync is the background sync of the connections.
	sync syncState
	// settings is the settings menu; crypto is its security form.
	settings settingsCard
	crypto   cryptoForm
	// conns are the open connections, for the MCP server.
	conns conn.Registry
	mcp   mcpState
	// serial knows the serial devices that are connected.
	serial serialWatch
	// toast is the error on the connect screen.
	toast errorToast

	// Native window services (file dialogs, drag and drop).
	native *native.Host
	// Questions about existing transfer targets, oldest first.
	conflicts []*conflictOverlay
	// Where dropped files are taken, for the native drop callbacks.
	drop  dropZone
	dragQ chan func()

	// Open sessions, one tab each, and the index of the shown one; -1 shows
	// the connect screen.
	sessions []*terminalView
	active   int
	tabs     tabBar
	tabMenu  tabMenu

	connecting bool
	cancel     context.CancelFunc

	// hidden is set while the window is closed but the app runs on in the
	// tray; quit ends it.
	hidden, quit bool
	// title is the window's title, set late if it changes while hidden.
	title string

	mu    sync.Mutex
	queue []func()
}

// Run drives the window until the app is to exit: on Exit in the tray, or,
// where there is no tray, when the window is closed.
func Run(w *app.Window) error {
	a := &App{w: w, th: newTheme(), form: newConnectForm(), cfg: &config.Config{}, active: -1, native: native.New(w)}
	if loc, err := config.Locate(); err != nil {
		a.showError("Cannot locate config file: " + err.Error())
	} else {
		a.loc = loc
		a.cfgPath = loc.Path()
		switch loc.State {
		case config.Encrypted:
			a.openLock(lockUnlock)
		case config.Plain:
			a.openLock(lockMigrate)
		default:
			a.openLock(lockCreate)
		}
	}

	a.startDragQueue()
	a.watchSerial()
	a.native.SetDropHandler(a)
	a.native.StartTray(trayEvents{a}, a.loc.Dir)

	var ops op.Ops
	for !a.quit {
		ev := w.Event()
		a.native.Event(ev)
		switch e := ev.(type) {
		case app.DestroyEvent:
			a.shutdown()
			return e.Err
		case *app.ClosingEvent:
			if a.native.HasTray() {
				e.Abort()
				a.hidden = true
				a.native.HideWindow()
			}
		case app.FrameEvent:
			a.drain()
			gtx := frameContext(&ops, e)
			a.layout(gtx)
			e.Frame(gtx.Ops)
		default:
			// A hidden window may get no frames, only the wakeups of post.
			a.drain()
		}
	}
	a.shutdown()
	return nil
}

// shutdown ends all that runs, before the app exits.
func (a *App) shutdown() {
	a.native.StopTray()
	a.runMCP(nil)
	for _, tv := range a.sessions {
		tv.close()
	}
	if a.cancel != nil {
		a.cancel()
	}
	if a.overlay != nil {
		a.overlay.answer(false)
	}
}

// frameContext is app.NewContext with the window background painted under
// the insets (notch, system bars; none on desktops), which the layout keeps
// clear of.
func frameContext(ops *op.Ops, e app.FrameEvent) layout.Context {
	ops.Reset()
	paint.Fill(ops, colBg)
	size := e.Size
	if e.Insets != (app.Insets{}) {
		left, top := e.Metric.Dp(e.Insets.Left), e.Metric.Dp(e.Insets.Top)
		op.Offset(image.Pt(left, top)).Add(ops)
		size.X -= left + e.Metric.Dp(e.Insets.Right)
		size.Y -= top + e.Metric.Dp(e.Insets.Bottom)
	}
	return layout.Context{
		Ops:         ops,
		Now:         e.Now,
		Source:      e.Source,
		Metric:      e.Metric,
		Constraints: layout.Exact(size),
	}
}

// post schedules f on the UI goroutine.
func (a *App) post(f func()) {
	a.mu.Lock()
	a.queue = append(a.queue, f)
	a.mu.Unlock()
	a.w.Invalidate()
}

func (a *App) drain() {
	a.mu.Lock()
	q := a.queue
	a.queue = nil
	a.mu.Unlock()
	for _, f := range q {
		f()
	}
}

func (a *App) layout(gtx layout.Context) {
	var zone image.Rectangle
	if len(a.sessions) == 0 {
		a.layoutConnect(gtx)
		a.layoutError(gtx, 0)
	} else {
		tabsH := 0
		layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d := a.layoutTabs(gtx)
				tabsH = d.Size.Y
				return d
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min = gtx.Constraints.Max
				if tv := a.current(); tv != nil {
					return tv.layout(gtx, a.th)
				}
				return a.layoutConnect(gtx)
			}),
		)
		zone = image.Rectangle{}
		if tv := a.current(); tv != nil && !tv.modal() && tv.link.state == linkUp {
			zone = tv.panelRect.Add(image.Pt(0, tabsH))
		}
		switch {
		case a.current() == nil && a.toast.msg != "":
			a.layoutError(gtx, tabsH)
		case mobile:
			a.layoutToast(gtx, tabsH)
		}
	}
	if a.overlay != nil || len(a.conflicts) > 0 {
		zone = image.Rectangle{}
	}
	if a.tabMenu.open {
		zone = image.Rectangle{}
	}
	a.drop.set(zone)
	a.wantSerial()
	a.layoutTabMenu(gtx)
	// Transfer questions belong to a session but show over any tab.
	if a.overlay == nil {
		a.layoutConflicts(gtx)
	}
	// The host key prompt is modal and may arrive while another tab is shown.
	if a.overlay != nil {
		if a.overlay.layout(gtx, a.th) {
			a.overlay = nil
			a.w.Invalidate()
		}
	}
}

// connectReq is a connection attempt: where to, how to log in, and whether
// to store the login and pin the host key.
type connectReq struct {
	host  string
	port  int
	user  string
	cred  credentials
	store bool
}

// connect starts a connection attempt. Key login is preferred: a key stored
// for the connection is tried before a typed password, and a stored
// password is the fallback for a key.
func (a *App) connect(r connectReq) {
	host, port, user, cred, store := r.host, r.port, r.user, r.cred, r.store
	if a.connecting {
		return
	}
	p := sshclient.Params{Host: host, Port: port, User: user, Password: cred.password, Crypto: a.cfg.Crypto.Clone()}
	var cfgKey *sshkey.Key
	var cfgPassphrase, knownOS string
	if existing, found := a.cfg.Find(user, host, port); found {
		p.Pinned = existing.HostKey
		knownOS = existing.OS
		switch {
		case cred.key == nil && existing.PrivateKey != "":
			if k, err := sshkey.ParseText(existing.PrivateKey); err == nil {
				cfgKey, cfgPassphrase = k, existing.KeyPassphrase
			}
		case cred.key != nil && existing.Password != "":
			p.Password = existing.Password
		}
	}
	label := config.Connection{Host: host, Port: port, User: user}.Label()
	tab := tabLabel(user, host, port)

	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.connecting = true
	a.clearError()

	go func() {
		verify := func(req sshclient.HostKeyRequest) bool {
			reply := make(chan bool, 1)
			a.post(func() { a.overlay = newHostKeyOverlay(req, reply) })
			select {
			case ok := <-reply:
				return ok
			case <-ctx.Done():
				return false
			}
		}
		var client *sshclient.Client
		var storedKey []byte
		var err error
		switch {
		case cred.key != nil:
			// Unlocking may take a moment (key derivation), so it runs here.
			p.Signer, storedKey, err = cred.key.Decode(cred.passphrase)
			if err != nil && !errors.Is(err, sshkey.ErrWrongPassphrase) {
				err = fmt.Errorf("cannot use the key: %w", err)
			}
		case cfgKey != nil:
			// A stored key that cannot be unlocked leaves the password.
			if signer, _, derr := cfgKey.Decode(cfgPassphrase); derr == nil {
				p.Signer = signer
			}
		}
		if err == nil {
			client, err = sshclient.Dial(ctx, p, verify)
		}
		a.post(func() {
			a.connecting = false
			a.cancel = nil
			cancel()
			if err != nil {
				var algErr *sshclient.AlgorithmError
				switch {
				case errors.Is(err, sshclient.ErrHostKeyRejected):
					a.showError("Host key rejected — connection aborted.")
				case errors.Is(err, sshkey.ErrWrongPassphrase):
					a.showError("Wrong key passphrase.")
				case errors.As(err, &algErr):
					a.showErrorFix("Connection to "+label+" failed. "+algErr.Error(), "Security settings", settingsSecurity)
				default:
					a.showError("Connection failed: " + err.Error())
				}
				return
			}
			a.clearError()
			var saveErr error
			if store {
				hk := client.HostKey
				// Only the fields this login used change; a key stored next
				// to the password stays.
				a.cfg.Edit(user, host, port, func(e *config.Connection) {
					e.HostKey = &hk
					if cred.password != "" {
						e.Password = cred.password
					}
					if cred.key != nil {
						e.PrivateKey = string(storedKey)
						e.KeyPassphrase = cred.passphrase
					}
				})
				saveErr = a.saveConfig()
			}
			cn := conn.New(client, conn.Login{User: user, Password: p.Password})
			tv := newTerminalView(a, cn, label, loginInfo{host: host, port: port, user: user,
				password: p.Password, signer: p.Signer, hostKey: client.HostKey, crypto: p.Crypto})
			tv.tabText = tab
			a.register(tv)
			tv.os = knownOS // until the check that follows the shell start
			a.sessions = append(a.sessions, tv)
			a.activate(len(a.sessions) - 1)
			if client.UsedPassword {
				if p.Signer != nil {
					a.tabs.notify("The key was not accepted for "+label+"; logged in with the password.", false)
				}
				tv.startKeyCheck()
			}
			if saveErr != nil {
				a.showError("Connected, but saving config failed: " + saveErr.Error())
			}
		})
	}()
}

// register lists tv's connection for the MCP server.
func (a *App) register(tv *terminalView) {
	l := tv.login
	a.conns.Add(tv.cn, conn.Meta{Name: a.connName(l.user, l.host, l.port, tv.tabText), User: l.user, Host: l.host, Port: l.port})
}

// connName is the alias of a stored connection, or else fallback.
func (a *App) connName(user, host string, port int, fallback string) string {
	if c, ok := a.cfg.Find(user, host, port); ok && c.Alias != "" {
		return c.Alias
	}
	return fallback
}

// current returns the shown session, or nil when the connect screen is shown.
func (a *App) current() *terminalView {
	if a.active < 0 || a.active >= len(a.sessions) {
		return nil
	}
	return a.sessions[a.active]
}

// activate shows tab i, or the connect screen for -1.
func (a *App) activate(i int) {
	if i >= len(a.sessions) {
		i = -1
	}
	a.active = i
	if tv := a.current(); tv != nil {
		tv.focusTries = 0 // grab the keyboard again
		a.title = tv.label + " — " + AppName
	} else {
		a.title = AppName
	}
	a.applyTitle()
	a.w.Invalidate()
}

// applyTitle sets the window's title, unless the window is hidden: on
// Windows, Gio shows a window whenever it sets an option of it.
func (a *App) applyTitle() {
	if !a.hidden && a.title != "" {
		a.w.Option(app.Title(a.title))
	}
}

// openNewTab shows the connect screen for another connection.
func (a *App) openNewTab() {
	if !a.connecting {
		a.closeEditor()
		a.delConf = deleteConfirm{}
		a.settings.open = false
		a.clearError()
	}
	a.activate(-1)
}

// removeSession drops tv from the tabs and picks the tab to show next. It
// reports whether tv was open.
func (a *App) removeSession(tv *terminalView) bool {
	idx := slices.Index(a.sessions, tv)
	if idx < 0 {
		return false
	}
	tv.files.stop()
	a.sessions = slices.Delete(a.sessions, idx, idx+1)
	a.activate(nextActive(a.active, idx, len(a.sessions)))
	return true
}

// closeSession disconnects tv on the user's request.
func (a *App) closeSession(tv *terminalView) {
	if a.removeSession(tv) {
		tv.close()
	}
}

// endSession removes a session whose shell ended, unless its connection was
// lost; see terminalView.shellEnded. With no tabs left the
// connect screen shows msg if it is an error; otherwise the tab bar shows
// it for a while.
func (a *App) endSession(tv *terminalView, msg string, isErr bool) {
	tv.cancel()
	tv.files.stop()
	if !a.removeSession(tv) {
		return
	}
	if len(a.sessions) == 0 {
		if isErr {
			a.showError(msg)
		}
		return
	}
	a.tabs.notify(msg, isErr)
}

// keyFocus returns a command focusing tag.
func keyFocus(tag any) key.FocusCmd { return key.FocusCmd{Tag: tag} }
