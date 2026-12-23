package ui

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go-ssh/internal/config"
	"go-ssh/internal/native"
	"go-ssh/internal/serial"
)

// fakeLine is a serial device in place of a real one.
type fakeLine struct {
	mu      sync.Mutex
	plugged bool
	opened  int
	dev     *io.PipeWriter // what the device sends
	got     bytes.Buffer   // what it received
}

type fakePort struct {
	*io.PipeReader
	l *fakeLine
}

func (p fakePort) Write(b []byte) (int, error) {
	p.l.mu.Lock()
	defer p.l.mu.Unlock()
	return p.l.got.Write(b)
}

func (l *fakeLine) open(config.SerialConnection) (io.ReadWriteCloser, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.plugged {
		return nil, serial.ErrNotFound
	}
	l.opened++
	r, w := io.Pipe()
	l.dev = w
	return fakePort{r, l}, nil
}

func (l *fakeLine) plug(in bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.plugged = in
	if !in && l.dev != nil {
		l.dev.CloseWithError(serial.ErrDisconnected)
	}
}

func (l *fakeLine) received() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.got.String()
}

func useLine(t *testing.T, l *fakeLine) {
	open, retry := openSerial, serialRetry
	openSerial, serialRetry = l.open, 10*time.Millisecond
	t.Cleanup(func() { openSerial, serialRetry = open, retry })
}

// waitFor runs frames until done reports true.
func (s *testScreen) waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timeout: " + what)
		}
		s.a.drain()
		s.frame()
	}
}

var (
	ttl     = serial.Device{ID: "usb:0403:f3c0:X", Name: "TTL", Detail: "USB 0403:f3c0"}
	console = config.SerialConnection{Alias: "router", Device: ttl.ID, Product: "TTL", Baud: 115200, DataBits: 8, Parity: "N", StopBits: 1}
)

func termText(t *testing.T, tv *terminalView) string {
	t.Helper()
	var b strings.Builder
	if err := tv.term.WriteText(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// A session on a serial device survives that the device is unplugged.
func TestSerialSession(t *testing.T) {
	l := &fakeLine{plugged: true}
	useLine(t, l)
	s := newTestScreen(t)
	a := s.a
	a.cfg.Serial = []config.SerialConnection{console}
	a.setSerialDevices([]serial.Device{ttl})
	s.frame()

	a.dash.items[0].card.Click()
	s.waitFor(t, "session", func() bool { return a.current() != nil })
	tv := a.current()
	t.Cleanup(tv.close)
	if tv.tabText != "router" || tv.files.width(s.ctx(), 1000) != 0 {
		t.Errorf("tab %q, files panel shown", tv.tabText)
	}
	if len(a.conns.List()) != 0 {
		t.Error("listed for the MCP server, which needs a shell")
	}
	l.dev.Write([]byte("login: "))
	s.waitFor(t, "output", func() bool { return strings.Contains(termText(t, tv), "login:") })
	tv.sendTyped([]byte("root\r"))
	s.waitFor(t, "input", func() bool { return l.received() == "root\r" })

	l.plug(false)
	s.waitFor(t, "loss", func() bool { return tv.link.state == linkWaiting })
	time.Sleep(50 * time.Millisecond) // some attempts that fail
	s.waitFor(t, "failed attempt", func() bool { return tv.link.reason == "The device is not connected." })
	l.plug(true)
	s.waitFor(t, "reconnect", func() bool { return tv.link.state == linkUp })
	tv.sendTyped([]byte("again"))
	s.waitFor(t, "input after reconnect", func() bool { return strings.HasSuffix(l.received(), "again") })
	if txt := termText(t, tv); !strings.Contains(txt, "login:") || !strings.Contains(txt, "Reconnected") {
		t.Errorf("text after reconnect: %q", txt)
	}

	a.closeSession(tv)
	time.Sleep(20 * time.Millisecond)
	a.drain()
	if len(a.sessions) != 0 || l.opened != 2 {
		t.Errorf("closed: %d tabs, opened %d times", len(a.sessions), l.opened)
	}
}

// Without its device a stored connection cannot be opened, but edited and
// deleted.
func TestSerialMissing(t *testing.T) {
	l := &fakeLine{plugged: true}
	useLine(t, l)
	bob := config.Connection{Host: "other", Port: 22, User: "bob"}
	s := newTestScreen(t, bob)
	a := s.a
	a.cfg.Serial = []config.SerialConnection{console}
	s.frame()
	it := &a.dash.items[1]

	if v := a.connViews(""); len(v) != 2 || !v[1].off || v[1].title != "router" {
		t.Fatalf("views: %+v", v)
	}
	it.card.Click()
	it.play.Click()
	s.frame()
	if a.connecting || l.opened != 0 {
		t.Fatal("connects to a missing device")
	}
	if got := a.trayConnections(); len(got) != 1 {
		t.Errorf("tray lists a missing device: %+v", got)
	}

	it.edit.Click()
	s.frame()
	if !a.edit.open || !a.edit.onSerial || a.edit.serial.alias.Text() != "router" {
		t.Fatal("pencil does not edit")
	}
	a.edit.serial.baud.SetText("9600")
	a.edit.save.Click()
	s.frame()
	if a.edit.open || a.cfg.Serial[0].Baud != 9600 {
		t.Fatalf("edit: open %v, %+v, %q", a.edit.open, a.cfg.Serial, a.edit.err)
	}

	a.setSerialDevices([]serial.Device{ttl})
	want := native.TrayConnection{ID: "serial " + ttl.ID, Name: "router"}
	if a.connViews("")[1].off || !slices.Contains(a.trayConnections(), want) {
		t.Error("still off with the device connected")
	}

	it.trash.Click()
	s.frame()
	a.delConf.ok.Click()
	s.frame()
	if len(a.cfg.Serial) != 0 || len(a.cfg.Connections) != 1 {
		t.Errorf("delete: %+v %+v", a.cfg.Serial, a.cfg.Connections)
	}
}

func TestSerialEditorAdd(t *testing.T) {
	s := newTestScreen(t)
	a := s.a
	a.dash.addTile.Click()
	s.frame()
	a.edit.tabs[1].Click()
	s.frame()
	f := &a.edit.serial
	if !a.edit.onSerial || !a.serial.wanted.Load() {
		t.Fatal("tab does not switch, or does not look for devices")
	}
	a.edit.save.Click()
	s.frame()
	if a.edit.err == "" || !a.edit.open {
		t.Fatal("saved without a device")
	}

	// A device that is connected now is chosen by itself.
	a.setSerialDevices([]serial.Device{ttl})
	s.frame()
	if f.device != ttl.ID || f.baud.Text() != "115200" {
		t.Fatalf("device %q, baud %q", f.device, f.baud.Text())
	}
	f.baud.SetText("1")
	a.edit.save.Click()
	s.frame()
	if a.edit.err == "" {
		t.Fatal("bad baud rate saved")
	}
	f.baudBtns[0].Click()
	f.parityBtns[1].Click()
	f.dataBitsBtns[0].Click()
	s.frame()
	f.alias.SetText(" box ")
	a.edit.save.Click()
	s.frame()
	want := config.SerialConnection{Alias: "box", Device: ttl.ID, Product: "TTL", Baud: 9600, DataBits: 7, Parity: "E", StopBits: 1}
	if a.edit.open || !slices.Equal(a.cfg.Serial, []config.SerialConnection{want}) {
		t.Fatalf("stored %+v (err %q)", a.cfg.Serial, a.edit.err)
	}
	if _, cfg, err := config.Open(a.store.Path, "password"); err != nil || !slices.Equal(cfg.Serial, a.cfg.Serial) {
		t.Fatalf("config file: %v %+v", err, cfg)
	}

	// One connection for each device.
	a.openEditor(editAdd, config.Connection{}, "")
	a.edit.onSerial = true
	s.frame()
	if f.device != "" {
		t.Error("stored device chosen by itself")
	}
	f.rows[0].Click()
	s.frame()
	a.edit.save.Click()
	s.frame()
	if !strings.Contains(a.edit.err, "box") || len(a.cfg.Serial) != 1 {
		t.Errorf("second connection for the device: %q", a.edit.err)
	}
}

func TestFilterSerial(t *testing.T) {
	list := []config.SerialConnection{console, {Product: "Other", Device: "port:COM1"}}
	for q, want := range map[string][]int{"": {0, 1}, "ROUTER": {0}, "com1": {1}, "f3c0": {0}, "none": nil} {
		if got := filterSerial(list, q); !slices.Equal(got, want) {
			t.Errorf("filter %q: %v, want %v", q, got, want)
		}
	}
}
