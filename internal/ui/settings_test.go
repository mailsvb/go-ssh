package ui

import (
	"errors"
	"image"
	"strconv"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"go-ssh/internal/config"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/sshclient/sshtest"
)

// testScreen drives the window of an unlocked app without a window.
type testScreen struct {
	a   *App
	r   input.Router
	now time.Time
}

func newTestScreen(t *testing.T, list ...config.Connection) *testScreen {
	t.Helper()
	dir := t.TempDir()
	loc := config.Location{Dir: dir}
	st, err := config.NewStore(loc.Path(), "password")
	if err != nil {
		t.Fatal(err)
	}
	a := &App{w: new(app.Window), th: newTheme(), form: newConnectForm(), active: -1, loc: loc,
		store: st, cfg: &config.Config{Connections: list}}
	s := &testScreen{a: a, now: time.Now()}
	s.frame()
	return s
}

func (s *testScreen) frame() {
	// Two frames: one for the input, one to show what it changed.
	for range 2 {
		var ops op.Ops
		s.a.layout(layout.Context{Ops: &ops, Now: s.now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1000, 1000)), Source: s.r.Source()})
		s.r.Frame(&ops)
	}
}

// find clicks down the column x until done reports true.
func (s *testScreen) find(t *testing.T, what string, x float32, done func() bool) {
	t.Helper()
	for y := float32(0); y < 1000; y += 6 {
		click(&s.r, f32.Pt(x, y))
		s.frame()
		if done() {
			return
		}
	}
	t.Fatalf("%s not found", what)
}

func TestSettingsMenu(t *testing.T) {
	s := newTestScreen(t)
	set := &s.a.settings
	at := func(sec settingsSection) func() bool {
		return func() bool { return set.open && set.section == sec }
	}
	const left, right = 270 + 32 + 10, 730 - 32 - 10 // inside the 460 wide card

	s.find(t, "gear", right, at(settingsList))
	s.find(t, "security button", 500, at(settingsSecurity))
	s.a.crypto.set(sshclient.Modern())
	s.find(t, "back arrow", left, at(settingsList))
	// Going back drops what was not saved.
	s.a.openSettings(settingsSecurity)
	if v, _ := cryptoToStore(s.a.crypto.values()); v != nil || s.a.cfg.Crypto != nil {
		t.Error("unsaved algorithms were kept")
	}
	s.a.openSettings(settingsSync)
	s.frame()
	s.find(t, "close button", right, func() bool { return !set.open })
}

func TestErrorToast(t *testing.T) {
	s := newTestScreen(t)
	toast := &s.a.toast

	s.a.showErrorFix("no common cipher", "Security settings", settingsSecurity)
	s.frame()
	if toast.msg == "" {
		t.Fatal("error not shown")
	}
	for y := float32(12); y < 120 && !s.a.settings.open; y += 4 {
		click(&s.r, f32.Pt(270+30, y))
		s.frame()
	}
	if !s.a.settings.open || s.a.settings.section != settingsSecurity || toast.msg != "" {
		t.Fatalf("button: open %v section %v toast %q", s.a.settings.open, s.a.settings.section, toast.msg)
	}

	s.a.showError("gone soon")
	s.now = time.Now().Add(toastFor - time.Second)
	s.frame()
	if toast.msg == "" {
		t.Fatal("error went away early")
	}
	s.now = s.now.Add(2 * time.Second)
	s.frame()
	if toast.msg != "" {
		t.Fatal("error did not expire")
	}
}

// A failed sync must not go unnoticed now that the connect screen has no
// sync line, but the sync section shows it without a toast.
func TestSyncFailureShown(t *testing.T) {
	s := newTestScreen(t)
	s.a.syncFailed(errors.New("server gone"))
	if s.a.toast.msg == "" || s.a.toast.section != settingsSync {
		t.Fatalf("toast: %+v", s.a.toast.msg)
	}
	s.a.clearError()
	s.a.openSettings(settingsSync)
	s.a.syncFailed(errors.New("server gone"))
	if s.a.toast.msg != "" || !s.a.sync.statusErr {
		t.Fatal("sync section: expected the status only")
	}
}

func TestAliasForm(t *testing.T) {
	web := config.Connection{Alias: "web", Host: "h", Port: 22, User: "u", Password: "p"}
	other := config.Connection{Host: "o", Port: 22, User: "u", Password: "p"}
	s := newTestScreen(t, web, other)
	f := s.a.form
	if it := f.saved.items; len(it) != 2 || it[0] != "web" || it[1] != "u@o:22" {
		t.Fatalf("list: %q", it)
	}

	// typed by hand: an empty field says nothing about the alias
	e := web
	applyAlias(&e, "", f.picked)
	if e.Alias != "web" {
		t.Error("alias lost without picking the connection")
	}
	if err := f.fill(web); err != nil || f.alias.Text() != "web" {
		t.Fatalf("fill: %v %q", err, f.alias.Text())
	}
	applyAlias(&e, "www", f.picked)
	if e.Alias != "www" {
		t.Errorf("rename: %q", e.Alias)
	}
	applyAlias(&e, "", f.picked)
	if e.Alias != "" {
		t.Errorf("clear: %q", e.Alias)
	}
	// picked one connection, then typed the host of another
	o := other
	o.Alias = "other"
	applyAlias(&o, "", f.picked)
	if o.Alias != "other" {
		t.Error("alias of another connection lost")
	}
	if err := f.fill(other); err != nil || f.alias.Text() != "" {
		t.Fatalf("fill without alias: %q", f.alias.Text())
	}
}

// connectAs fills in the login for srv, connects and closes the session.
func (s *testScreen) connectAs(t *testing.T, srv *sshtest.Server, password string) {
	t.Helper()
	f := s.a.form
	f.host.SetText("127.0.0.1")
	f.port.SetText(strconv.Itoa(srv.Port))
	f.user.SetText(sshtest.User)
	f.password.SetText(password)
	s.a.connect()
	for deadline := time.Now().Add(20 * time.Second); s.a.connecting; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("connect did not finish")
		}
		s.a.drain()
		if s.a.overlay != nil {
			s.a.overlay.answer(true)
			s.a.overlay = nil
		}
	}
	if tv := s.a.current(); tv != nil {
		s.a.closeSession(tv)
	}
}

func TestConnectStoresAlias(t *testing.T) {
	s := newTestScreen(t)
	srv := sshtest.New(t, "secret")
	stored := func() string {
		t.Helper()
		_, cfg, err := config.Open(s.a.store.Path, "password")
		if err != nil || len(cfg.Connections) != 1 {
			t.Fatalf("stored config: %v %+v", err, cfg)
		}
		return cfg.Connections[0].Alias
	}

	s.a.form.alias.SetText("  web ")
	s.connectAs(t, srv, "wrong")
	if s.a.toast.msg == "" || len(s.a.cfg.Connections) != 0 {
		t.Fatalf("failed login: toast %q, stored %+v", s.a.toast.msg, s.a.cfg.Connections)
	}
	s.connectAs(t, srv, "secret")
	if s.a.toast.msg != "" || stored() != "web" {
		t.Fatalf("login: toast %q, alias %q", s.a.toast.msg, stored())
	}

	// A fresh form does not know the alias; the filled one may remove it.
	s.a.form = newConnectForm()
	s.connectAs(t, srv, "secret")
	if stored() != "web" {
		t.Fatalf("alias after a login by hand: %q", stored())
	}
	s.a.form.fill(s.a.cfg.Connections[0])
	s.a.form.alias.SetText("")
	s.connectAs(t, srv, "secret")
	if stored() != "" {
		t.Fatalf("alias after clearing: %q", stored())
	}
}

// Every kind of field has the same height.
func TestFieldHeights(t *testing.T) {
	th := newTheme()
	a := &App{th: th, form: newConnectForm(), cfg: &config.Config{}}
	for _, scale := range []float32{1, 1.5, 2, 3} {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Constraints{Max: image.Pt(1200, 2000)}}
		want := gtx.Dp(fieldHeight)
		head := fieldLabel(th, "X")(gtx).Size.Y + gtx.Dp(fieldLabelGap)
		box := widget.Bool{Value: true}
		got := map[string]int{
			"text":     field(gtx, th, new(widget.Editor), "X", "", false).Size.Y - head,
			"mono":     field(gtx, th, new(widget.Editor), "X", "", true).Size.Y - head,
			"password": a.authField(gtx).Size.Y - head,
			"select":   (&dropdown{items: []string{"a"}}).layout(gtx, th, "pick").Size.Y,
			"icon":     (&dropdown{initDone: true, items: []string{"a"}, icons: []string{"debian"}}).layout(gtx, th, "pick").Size.Y,
			"multi":    new(multiSelect).layout(gtx, th, []msItem{{name: "a", value: &box}}).Size.Y,
		}
		for name, h := range got {
			if h < want-1 || h > want+1 {
				t.Errorf("scale %v: %s field is %d high, want %d", scale, name, h, want)
			}
		}
	}
}
