package ui

import "go-ssh/internal/native"

// trayEvents is the App as the tray sees it. The calls come from a platform
// thread, so they hand their work to the UI goroutine like the drag
// callbacks do.
type trayEvents struct{ a *App }

// TrayOpen implements native.TrayHandler.
func (t trayEvents) TrayOpen() {
	t.a.native.ShowWindow()
	t.a.queueDrag(t.a.shown, true)
}

// TrayConnect implements native.TrayHandler.
func (t trayEvents) TrayConnect(id string) {
	t.TrayOpen()
	t.a.queueDrag(func() { t.a.trayConnect(id) }, true)
}

// TrayExit implements native.TrayHandler.
func (t trayEvents) TrayExit() {
	t.a.queueDrag(func() { t.a.quit = true }, true)
}

// shown notes that the window is back.
func (a *App) shown() {
	if a.hidden {
		a.hidden = false
		a.applyTitle()
	}
}

// updateTray shows the stored connections in the tray menu.
func (a *App) updateTray() {
	if a.native != nil {
		a.native.SetTrayConnections(a.trayConnections(), a.store == nil)
	}
}

// trayConnections are the entries of the tray's Connect menu. The label is
// their ID: it is unique, and stays right when the list changes while the
// menu is open. Serial devices are only listed while they are connected.
func (a *App) trayConnections() []native.TrayConnection {
	list := make([]native.TrayConnection, 0, len(a.cfg.Connections))
	for _, c := range a.cfg.Connections {
		list = append(list, native.TrayConnection{ID: c.Label(), Name: c.Name()})
	}
	for _, c := range a.serialConns() {
		if a.serialPresent(c.Device) {
			list = append(list, native.TrayConnection{ID: serialKey(c.Device), Name: c.Name()})
		}
	}
	return list
}

// trayConnect opens a new tab with a session to the stored connection id.
// If its login is not complete, the editor asks for what is missing.
func (a *App) trayConnect(id string) {
	if a.store == nil {
		return // the window asks for the password
	}
	if a.connecting {
		a.activate(-1)
		a.showError("Wait until the current connection attempt has ended, then connect again.")
		return
	}
	for _, c := range a.cfg.Connections {
		if c.Label() != id {
			continue
		}
		a.openNewTab()
		a.connectTo(c) // the editor asks for a login that is not stored
		return
	}
	for _, c := range a.serialConns() {
		if serialKey(c.Device) == id {
			a.openNewTab()
			a.connectSerial(c)
			return
		}
	}
	a.openNewTab()
	a.showError("The connection to " + id + " is no longer stored.")
}
