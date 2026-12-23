package ui

import (
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"go-ssh/internal/config"
	"go-ssh/internal/serial"
)

// Variables for tests.
var (
	listSerial = serial.List
	// openSerial opens the device of a connection, if it is there.
	openSerial = func(c config.SerialConnection) (io.ReadWriteCloser, error) {
		d, err := serial.Find(c.Device)
		if err != nil {
			return nil, err
		}
		return serial.Open(d, serialSettings(c))
	}
	// serialRetry is the wait between attempts to open a device that was
	// disconnected. They cost little, so it does not grow.
	serialRetry = 2 * time.Second
)

// serialPoll is how often to look which devices are connected.
const serialPoll = 2 * time.Second

func serialSettings(c config.SerialConnection) serial.Settings {
	return serial.Settings{Baud: c.Baud, DataBits: c.DataBits, Parity: c.Parity, StopBits: c.StopBits}
}

// serialKey identifies a serial connection where SSH ones use their label,
// user@host:port.
func serialKey(device string) string { return "serial " + device }

// serialWatch keeps the list of connected devices up to date.
type serialWatch struct {
	devices []serial.Device // as last seen
	// wanted is set while something shows or needs the list. The devices are
	// not looked for otherwise.
	wanted atomic.Bool
	kick   chan struct{} // looks now
}

// watchSerial starts looking for serial devices in the background.
func (a *App) watchSerial() {
	if !serial.Supported {
		return
	}
	a.serial.kick = make(chan struct{}, 1)
	go func() {
		var last []serial.Device
		for {
			select {
			case <-a.serial.kick:
			case <-time.After(serialPoll):
			}
			if !a.serial.wanted.Load() {
				continue
			}
			list, _ := listSerial() // with an error, what was found
			if slices.Equal(list, last) {
				continue
			}
			last = list
			a.post(func() { a.setSerialDevices(list) })
		}
	}()
}

// wantSerial says whether the list of devices is needed: for the stored
// connections, also those in the tray menu, or for the editor.
func (a *App) wantSerial() {
	want := len(a.serialConns()) > 0 || (a.edit.open && a.edit.onSerial)
	if a.serial.wanted.Swap(want) == want || !want {
		return
	}
	select {
	case a.serial.kick <- struct{}{}:
	default: // also without a watcher
	}
}

func (a *App) setSerialDevices(list []serial.Device) {
	a.serial.devices = list
	a.updateTray()
	a.w.Invalidate()
}

// serialDevice returns the connected device with the given ID.
func (a *App) serialDevice(id string) (serial.Device, bool) {
	for _, d := range a.serial.devices {
		if d.ID == id {
			return d, true
		}
	}
	return serial.Device{}, false
}

func (a *App) serialPresent(id string) bool {
	_, ok := a.serialDevice(id)
	return ok
}

// serialConns are the stored serial connections. Phones and tablets, which
// cannot open such devices, show none, but keep those that sync brought.
func (a *App) serialConns() []config.SerialConnection {
	if !serial.Supported {
		return nil
	}
	return a.cfg.Serial
}

// filterSerial is filterConns for serial connections.
func filterSerial(list []config.SerialConnection, q string) []int {
	q = strings.ToLower(strings.TrimSpace(q))
	var out []int
	for i, c := range list {
		if strings.Contains(strings.ToLower(c.Alias+"\n"+c.Product+"\n"+c.Device), q) {
			out = append(out, i)
		}
	}
	return out
}

// connectSerial opens a new tab with a session on the device of c.
func (a *App) connectSerial(c config.SerialConnection) {
	if a.connecting {
		a.showError("Wait until the current connection attempt has ended, then connect again.")
		return
	}
	a.connecting = true
	a.dash.connecting = serialKey(c.Device)
	a.clearError()
	go func() {
		port, err := openSerial(c)
		a.post(func() {
			a.connecting = false
			if err != nil {
				a.showError("Cannot open " + c.Name() + ": " + sentence(err.Error()))
				return
			}
			tv := newTerminalView(a, nil, c.Name(), loginInfo{})
			tv.serial, tv.tabText = &c, c.Name()
			tv.started = true
			tv.runSerial(port)
			a.sessions = append(a.sessions, tv)
			a.activate(len(a.sessions) - 1)
		})
	}()
}

// runSerial connects the terminal to port, which it takes over.
func (tv *terminalView) runSerial(port io.ReadWriteCloser) {
	q := tv.openInput()
	sh := serial.Start(port, writerFunc(func(p []byte) (int, error) {
		tv.term.Write(p)
		tv.app.w.Invalidate()
		return len(p), nil
	}))
	tv.shell = sh
	tv.link.state, tv.link.reason, tv.link.upSince = linkUp, "", time.Now()
	go feedShell(sh, q)
	go func() {
		<-sh.Done()
		tv.app.post(func() {
			if tv.ctx.Err() == nil { // else closed by the user
				tv.connectionLost(sentence(sh.Err().Error()))
			}
		})
	}()
}

// reopenSerial tries to open the device of the session again.
func (tv *terminalView) reopenSerial() {
	l := &tv.link
	if l.opening {
		return
	}
	l.opening = true
	l.gen++ // this is the attempt a timer may wait for
	c := *tv.serial
	go func() {
		port, err := openSerial(c)
		tv.app.post(func() {
			l.opening = false
			switch {
			case tv.ctx.Err() != nil:
				if err == nil {
					port.Close()
				}
			case err != nil:
				tv.waitRetry(serialRetry, sentence(err.Error()))
			default:
				tv.notice("Reconnected")
				tv.runSerial(port)
			}
		})
	}()
}
