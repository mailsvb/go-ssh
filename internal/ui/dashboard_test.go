package ui

import (
	"image"
	"slices"
	"strconv"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/unit"

	"go-ssh/internal/config"
	"go-ssh/internal/sshclient/sshtest"
)

func click(r *input.Router, p f32.Point) {
	r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p},
	)
}

func TestFilterConns(t *testing.T) {
	list := []config.Connection{
		{Alias: "Web", Host: "10.0.0.1", Port: 22, User: "root"},
		{Host: "db.example.org", Port: 2222, User: "admin"},
		{Host: "mail", Port: 22, User: "root"},
	}
	for q, want := range map[string][]int{
		"":        {0, 1, 2},
		"  ":      {0, 1, 2},
		"web":     {0},
		"EXAMPLE": {1},
		"root":    {0, 2},
		"2222":    {1},
		"admin@":  {1},
		"nothing": {},
	} {
		if got := filterConns(list, q); !slices.Equal(got, want) {
			t.Errorf("filter %q: %v, want %v", q, got, want)
		}
	}
}

func TestConnTitle(t *testing.T) {
	for c, want := range map[config.Connection]string{
		{Alias: "web", Host: "h", Port: 22}:    "web",
		{Host: "h", Port: 22}:                  "h",
		{Host: "h", Port: 2222}:                "h:2222",
		{Host: "fe80::1", Port: 2222}:          "[fe80::1]:2222",
		{Host: "fe80::1", Port: 22, User: "u"}: "fe80::1",
	} {
		if got := connTitle(c); got != want {
			t.Errorf("%+v: %q, want %q", c, got, want)
		}
	}
}

func TestGridColumns(t *testing.T) {
	for _, tc := range []struct{ width, want int }{
		{100, 1}, {250, 1}, {515, 1}, {516, 2}, {782, 3}, {1600, 6},
	} {
		if got := gridColumns(tc.width, 250, 16); got != tc.want {
			t.Errorf("width %d: %d columns, want %d", tc.width, got, tc.want)
		}
	}
}

func TestListMode(t *testing.T) {
	a := &App{cfg: &config.Config{}}
	ctx := func(w int) layout.Context {
		return layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, 600))}
	}
	if a.listMode(ctx(1000)) || !a.listMode(ctx(500)) {
		t.Error("default view: cards on wide windows, list on narrow ones")
	}
	a.cfg.View = config.ViewList
	if !a.listMode(ctx(1000)) {
		t.Error("list view chosen, cards shown")
	}
}

// The buttons of a card do what they show; the card itself connects.
func TestDashboardButtons(t *testing.T) {
	bob := config.Connection{Host: "other", Port: 22, User: "bob"}
	web := config.Connection{Alias: "web", Host: "h", Port: 22, User: "u", Password: "p"}
	s := newTestScreen(t, bob, web)
	a := s.a
	it := func(i int) *connItem { return &a.dash.items[i] }

	it(1).edit.Click()
	s.frame()
	if !a.edit.open || a.edit.mode != editChange || a.form.alias.Text() != "web" || a.form.password.Text() != "p" || a.edit.note != "" {
		t.Fatalf("edit: open %v, alias %q, note %q", a.edit.open, a.form.alias.Text(), a.edit.note)
	}
	a.closeEditor()

	// Without a stored password the editor asks for it.
	it(0).card.Click()
	s.frame()
	if !a.edit.open || a.connecting || a.form.host.Text() != "other" || a.edit.note == "" {
		t.Fatalf("connect without password: open %v, connecting %v, note %q", a.edit.open, a.connecting, a.edit.note)
	}
	a.closeEditor()

	it(1).trash.Click()
	s.frame()
	if !a.delConf.open || !a.delConf.target.Same(web) {
		t.Fatalf("trash: %+v", a.delConf)
	}
	a.delConf.cancel.Click()
	s.frame()
	if a.delConf.open || len(a.cfg.Connections) != 2 {
		t.Fatal("cancel deleted")
	}
	it(1).trash.Click()
	s.frame()
	a.delConf.ok.Click()
	s.frame()
	if a.delConf.open || len(a.cfg.Connections) != 1 || !a.cfg.Connections[0].Same(bob) {
		t.Fatalf("delete: %+v", a.cfg.Connections)
	}

	a.dash.addTile.Click()
	s.frame()
	if !a.edit.open || a.edit.mode != editAdd || a.form.host.Text() != "" {
		t.Fatal("add card does not open an empty editor")
	}
}

// A click on a card's pencil edits, a click on the card's body connects.
func TestCardClicks(t *testing.T) {
	s := newTestScreen(t, config.Connection{Host: "other", Port: 22, User: "bob"})
	a := s.a
	// The first card spans x 28..332 in the 1000 wide window: the pencil
	// sits 16 in from its right edge, the body is clear left of the middle.
	edited, asked := false, false
	for y := float32(0); y < 400 && !(edited && asked); y += 4 {
		for _, x := range []float32{301, 100} {
			click(&s.r, f32.Pt(x, y))
			s.frame()
			if !a.edit.open {
				continue
			}
			if a.edit.note == "" {
				edited = edited || x == 301
			} else {
				asked = true
			}
			a.closeEditor()
			s.frame()
		}
	}
	if !edited || !asked {
		t.Errorf("pencil edits: %v, body asks for the password: %v", edited, asked)
	}
}

func TestEditorAdd(t *testing.T) {
	s := newTestScreen(t, config.Connection{Host: "h", Port: 22, User: "u"})
	a := s.a
	a.openEditor(editAdd, config.Connection{}, "")
	a.saveEditor(false)
	if a.edit.err == "" || !a.edit.open {
		t.Fatal("empty form saved")
	}
	f := a.form
	f.host.SetText(" h ")
	f.user.SetText("u")
	a.saveEditor(false)
	if a.edit.err == "" || len(a.cfg.Connections) != 1 {
		t.Fatalf("duplicate saved: %q", a.edit.err)
	}
	f.port.SetText("2222")
	f.alias.SetText(" box ")
	f.password.SetText("pw")
	a.saveEditor(false)
	if a.edit.open || a.edit.err != "" || a.connecting {
		t.Fatalf("save: open %v, err %q", a.edit.open, a.edit.err)
	}
	want := config.Connection{Alias: "box", Host: "h", Port: 2222, User: "u", Password: "pw"}
	if got := a.cfg.Connections; len(got) != 2 || !got[1].Equal(want) {
		t.Fatalf("stored %+v", got)
	}
	if _, cfg, err := config.Open(a.store.Path, "password"); err != nil || len(cfg.Connections) != 2 {
		t.Fatalf("config file: %v %+v", err, cfg)
	}
}

func TestEditorChange(t *testing.T) {
	hk := &config.HostKey{Key: "ssh-ed25519 AAAA"}
	first := config.Connection{Host: "a", Port: 22, User: "u", Password: "p", HostKey: hk, OS: "debian"}
	second := config.Connection{Host: "b", Port: 22, User: "u", Password: "p"}
	s := newTestScreen(t, first, second)
	a := s.a

	// Another user on the same server keeps its host key, in place.
	a.openEditor(editChange, first, "")
	a.form.user.SetText("root")
	a.form.alias.SetText("A")
	a.saveEditor(false)
	c := a.cfg.Connections[0]
	if a.edit.open || c.User != "root" || c.Alias != "A" || c.HostKey != hk || c.OS != "debian" || c.Password != "p" {
		t.Fatalf("user change: %+v (err %q)", c, a.edit.err)
	}

	// Taking the address of another connection is refused.
	a.openEditor(editChange, c, "")
	a.form.host.SetText("b")
	a.form.user.SetText("u")
	a.saveEditor(false)
	if a.edit.err == "" {
		t.Fatal("identity of another connection taken")
	}

	// Another server drops what belongs to the old one.
	a.form.host.SetText("c")
	a.form.password.SetText("")
	a.form.alias.SetText("")
	a.saveEditor(false)
	c = a.cfg.Connections[0]
	if c.Host != "c" || c.HostKey != nil || c.OS != "" || c.Password != "" || c.Alias != "" {
		t.Fatalf("host change: %+v", c)
	}
	if len(a.cfg.Connections) != 2 || !a.cfg.Connections[1].Same(second) {
		t.Fatalf("list: %+v", a.cfg.Connections)
	}
}

// Deleting from the editor closes it.
func TestEditorDelete(t *testing.T) {
	c := config.Connection{Host: "a", Port: 22, User: "u"}
	s := newTestScreen(t, c)
	a := s.a
	a.openEditor(editChange, c, "")
	s.frame()
	a.edit.del.Click()
	s.frame()
	a.delConf.ok.Click()
	s.frame()
	if a.edit.open || len(a.cfg.Connections) != 0 {
		t.Fatalf("editor open %v, %+v", a.edit.open, a.cfg.Connections)
	}
}

func TestSetView(t *testing.T) {
	s := newTestScreen(t)
	a := s.a
	a.dash.viewList.Click()
	s.frame()
	if _, cfg, err := config.Open(a.store.Path, "password"); err != nil || cfg.View != config.ViewList {
		t.Fatalf("stored view: %v %+v", err, cfg)
	}
	a.dash.viewCards.Click()
	s.frame()
	if a.cfg.View != config.ViewCards {
		t.Fatalf("view %q", a.cfg.View)
	}
}

// Save & connect stores the connection and logs in; Connect without saving
// stores nothing.
func TestEditorConnect(t *testing.T) {
	srv := sshtest.New(t, "secret")
	s := newTestScreen(t)
	a := s.a
	t.Cleanup(func() {
		for _, tv := range a.sessions {
			tv.close()
		}
	})
	fill := func() {
		a.form.host.SetText("127.0.0.1")
		a.form.port.SetText(strconv.Itoa(srv.Port))
		a.form.user.SetText(sshtest.User)
		a.form.password.SetText("secret")
	}

	a.openEditor(editAdd, config.Connection{}, "")
	fill()
	a.connectOnce()
	s.settle(t)
	if len(a.sessions) != 1 || len(a.cfg.Connections) != 0 {
		t.Fatalf("once: %d sessions, stored %+v, %q", len(a.sessions), a.cfg.Connections, a.toast.msg)
	}

	a.openNewTab()
	a.openEditor(editAdd, config.Connection{}, "")
	fill()
	a.form.alias.SetText("web")
	a.saveEditor(true)
	if !a.connecting || a.dash.connecting == "" {
		t.Fatalf("save & connect does not connect: %q", a.edit.err)
	}
	s.settle(t)
	if len(a.sessions) != 2 || len(a.cfg.Connections) != 1 {
		t.Fatalf("save & connect: %d sessions, stored %+v", len(a.sessions), a.cfg.Connections)
	}
	if c := a.cfg.Connections[0]; c.Alias != "web" || c.HostKey == nil || c.Password != "secret" {
		t.Errorf("stored %+v", c)
	}
}
