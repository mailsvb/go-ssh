package ui

import (
	"context"
	"time"

	"go-ssh/internal/config"
	"go-ssh/internal/osinfo"
)

const osCheckTimeout = 15 * time.Second

// startOSCheck finds out in the background which operating system the server
// runs, for the icon on the tab and in the list of saved connections. It
// runs on every connect, as the server may have been installed anew.
func (tv *terminalView) startOSCheck() {
	cn := tv.cn
	go func() {
		ctx, cancel := context.WithTimeout(tv.ctx, osCheckTimeout)
		defer cancel()
		vendor, err := osinfo.Detect(ctx, cn)
		tv.app.post(func() { tv.app.finishOSCheck(tv, vendor, err) })
	}()
}

// finishOSCheck shows the vendor found for tv and stores it if the
// connection is stored. If the server did not say, what is known stays.
func (a *App) finishOSCheck(tv *terminalView, vendor string, err error) {
	if err != nil {
		return
	}
	tv.os = vendor
	l := tv.login
	// Edit would add a connection that is not stored, or was deleted during
	// the check.
	if c, ok := a.cfg.Find(l.user, l.host, l.port); !ok || c.OS == vendor {
		return
	}
	a.cfg.Edit(l.user, l.host, l.port, func(e *config.Connection) { e.OS = vendor })
	if err := a.saveConfig(); err != nil {
		a.tabs.notify("Cannot save the operating system of "+tv.label+": "+err.Error(), true)
	}
}
