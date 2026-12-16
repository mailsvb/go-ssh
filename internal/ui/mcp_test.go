package ui

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"go-ssh/internal/config"
)

func freePort(t *testing.T) (port int, ln net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().(*net.TCPAddr).Port, ln
}

func TestMCPFormValues(t *testing.T) {
	var f mcpForm
	f.show(nil)
	if f.enabled.Value || f.all.Value || f.port.Text() != "8000" {
		t.Fatalf("defaults: %v %v %q", f.enabled.Value, f.all.Value, f.port.Text())
	}
	if v, msg := f.values(nil); v != nil || msg != "" {
		t.Errorf("defaults stored as %+v %q", v, msg)
	}
	for _, bad := range []string{"0", "65536", "99999"} {
		f.port.SetText(bad)
		if _, msg := f.values(nil); msg == "" {
			t.Errorf("port %s accepted", bad)
		}
	}
	f.port.SetText("")
	f.enabled.Value = true
	v, _ := f.values(nil)
	if v == nil || v.Path == "" || v.ListenPort() != config.DefaultMCPPort || v.AllInterfaces {
		t.Fatalf("enabled: %+v", v)
	}
	// The path stays while the server is on, and is gone after that.
	if again, _ := f.values(v); again.Path != v.Path {
		t.Error("path changed by saving")
	}
	f.enabled.Value, f.all.Value = false, true
	off, _ := f.values(v)
	if off.Path != "" || !off.AllInterfaces {
		t.Errorf("off: %+v", off)
	}
	f.enabled.Value = true
	if on, _ := f.values(off); on.Path == "" || on.Path == v.Path {
		t.Error("no new path after turning it on again")
	}
}

func TestMCPSettingsPage(t *testing.T) {
	s := newTestScreen(t)
	t.Cleanup(func() { s.a.runMCP(nil) })
	f := &s.a.mcp.form
	stored := func() *config.MCPSettings {
		t.Helper()
		cfg, err := s.a.store.Load()
		if err != nil {
			t.Fatal(err)
		}
		return cfg.MCP
	}
	s.a.openSettings(settingsList)
	s.frame()
	s.find(t, "MCP entry", 500, func() bool {
		if s.a.settings.section == settingsMCP {
			return true
		}
		s.a.openSettings(settingsList) // clicked one of the others
		s.frame()
		return false
	})
	if s.a.mcp.srv != nil {
		t.Fatal("running by default")
	}
	s.find(t, "enable switch", 665, func() bool { return f.enabled.Value })

	// A port in use is reported and nothing changes.
	port, ln := freePort(t)
	f.port.SetText(strconv.Itoa(port))
	s.find(t, "save button", 500, func() bool { return f.err != "" })
	if !strings.Contains(f.err, "used by another program") || s.a.cfg.MCP != nil || s.a.mcp.srv != nil {
		t.Fatalf("port in use: %q, %+v", f.err, s.a.cfg.MCP)
	}
	ln.Close()
	s.find(t, "save button", 500, func() bool { return f.note == "Saved." })
	c := stored()
	if s.a.mcp.srv == nil || c == nil || !c.Enabled || c.Port != port || c.AllInterfaces {
		t.Fatalf("enabled: %+v", c)
	}
	url := s.a.mcp.srv.URL()
	if url != "http://127.0.0.1:"+strconv.Itoa(port)+c.Path {
		t.Errorf("URL %s", url)
	}

	s.find(t, "new path button", 390, func() bool { return strings.Contains(f.note, "new path") })
	if c2 := stored(); c2.Path == c.Path || !strings.HasSuffix(s.a.mcp.srv.URL(), c2.Path) {
		t.Errorf("new path: %+v, %s", c2, s.a.mcp.srv.URL())
	}

	// A failed change leaves the running server alone.
	other, _ := freePort(t)
	f.port.SetText(strconv.Itoa(other))
	s.a.mcp.form.report(s.a.setMCP(&config.MCPSettings{Enabled: true, Port: other, Path: "/x"}), "")
	if f.err == "" || s.a.mcp.srv == nil || s.a.cfg.MCP.Port != port {
		t.Errorf("after a failure: %q, %+v", f.err, s.a.cfg.MCP)
	}

	// The next start of the app serves at the same URL.
	url = s.a.mcp.srv.URL()
	s.a.runMCP(nil)
	cfg, _ := s.a.store.Load()
	s.a.unlocked(s.a.store, cfg)
	if s.a.mcp.srv == nil || s.a.mcp.srv.URL() != url {
		t.Error("not started after the unlock")
	}

	if err := s.a.setMCP(nil); err != nil || s.a.mcp.srv != nil || stored() != nil {
		t.Errorf("turned off: %v, %+v", err, stored())
	}
	if c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
		c.Close()
		t.Error("still listening")
	}
}

func TestMCPStartFailureShown(t *testing.T) {
	s := newTestScreen(t)
	port, _ := freePort(t)
	s.a.cfg.MCP = &config.MCPSettings{Enabled: true, Port: port, Path: "/x"}
	s.a.unlocked(s.a.store, s.a.cfg)
	if s.a.toast.msg == "" || s.a.toast.section != settingsMCP || s.a.mcp.startErr == "" {
		t.Fatalf("toast %q, %q", s.a.toast.msg, s.a.mcp.startErr)
	}
}
