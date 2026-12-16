package ui

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"syscall"

	"gioui.org/io/clipboard"
	"gioui.org/layout"
	"gioui.org/text"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/config"
	"go-ssh/internal/mcpserver"
)

// mcpState is the MCP server and its section of the settings card. It is
// owned by the UI goroutine.
type mcpState struct {
	srv *mcpserver.Server // nil while it does not run
	// startErr is why the server is not running although it is enabled.
	startErr string
	form     mcpForm
}

// mcpForm is the MCP section of the settings card.
type mcpForm struct {
	enabled, all        widget.Bool
	port                widget.Editor
	save, copy, newPath widget.Clickable
	err, note           string
}

// show fills the form with the stored settings.
func (f *mcpForm) show(s *config.MCPSettings) {
	f.port.SingleLine, f.port.Submit = true, true
	f.port.Filter, f.port.MaxLen = "0123456789", 5
	f.port.SetText(strconv.Itoa(s.ListenPort()))
	f.enabled.Value = s != nil && s.Enabled
	f.all.Value = s != nil && s.AllInterfaces
	f.err, f.note = "", ""
}

// values returns the settings to store, nil for the defaults, or what is
// wrong with the input. The path of old stays while the server is on;
// turning the server on makes a new one.
func (f *mcpForm) values(old *config.MCPSettings) (*config.MCPSettings, string) {
	v := &config.MCPSettings{Enabled: f.enabled.Value, AllInterfaces: f.all.Value}
	if txt := strings.TrimSpace(f.port.Text()); txt != "" {
		n, err := strconv.Atoi(txt)
		if err != nil || n < 1 || n > 65535 {
			return nil, "The port must be a number from 1 to 65535."
		}
		if n != config.DefaultMCPPort {
			v.Port = n
		}
	}
	if v.Enabled {
		if old != nil && old.Enabled {
			v.Path = old.Path
		}
		if v.Path == "" {
			v.Path = config.NewMCPPath()
		}
	}
	if *v == (config.MCPSettings{}) {
		return nil, ""
	}
	return v, ""
}

// runMCP makes the MCP server run as s says, or stops it.
func (a *App) runMCP(s *config.MCPSettings) error {
	on := s != nil && s.Enabled && !mobile
	m := &a.mcp
	if on && m.srv != nil && m.srv.Settings() == *s {
		return nil
	}
	m.startErr = ""
	if m.srv != nil {
		m.srv.Close()
		m.srv = nil
	}
	if !on {
		return nil
	}
	srv, err := mcpserver.Start(*s, &a.conns, func(name, msg string, isErr bool) {
		a.post(func() { a.tabs.notify(name+": "+msg, isErr) })
	})
	if err != nil {
		err = listenError(err, s.ListenPort())
		m.startErr = err.Error()
		return err
	}
	m.srv = srv
	return nil
}

// listenError says in plain words why port cannot be listened on.
func listenError(err error, port int) error {
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("Port %d is used by another program.", port)
	}
	if errors.Is(err, syscall.EACCES) {
		return fmt.Errorf("The system does not allow go-ssh to use port %d. Choose one above 1023.", port)
	}
	var oe *net.OpError
	if errors.As(err, &oe) {
		err = oe.Err
	}
	return fmt.Errorf("Cannot listen on port %d: %w", port, err)
}

// startMCP starts the server after the config was unlocked, if it is on.
func (a *App) startMCP() {
	if err := a.runMCP(a.cfg.MCP); err != nil {
		a.showErrorFix("The MCP server is not running. "+err.Error(), "MCP settings", settingsMCP)
	}
}

// setMCP runs the server with v and stores v. If either fails, all stays as
// it was.
func (a *App) setMCP(v *config.MCPSettings) error {
	old := a.cfg.MCP
	err := a.runMCP(v)
	if err == nil {
		a.cfg.MCP = v
		if err = a.storeConfig(); err == nil {
			return nil
		}
		a.cfg.MCP = old
		err = fmt.Errorf("Cannot save the config file: %w", err)
	}
	a.runMCP(old)
	return err
}

// handleMCPForm processes the MCP settings.
func (a *App) handleMCPForm(gtx layout.Context) {
	f := &a.mcp.form
	save := f.save.Clicked(gtx)
	for {
		ev, ok := f.port.Update(gtx)
		if !ok {
			break
		}
		switch ev.(type) {
		case widget.SubmitEvent:
			save = true
		case widget.ChangeEvent:
			f.err, f.note = "", ""
		}
	}
	for _, b := range []*widget.Bool{&f.enabled, &f.all} {
		if b.Update(gtx) {
			f.err, f.note = "", ""
		}
	}
	if f.copy.Clicked(gtx) && a.mcp.srv != nil {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(a.mcp.srv.URL()))})
		f.err, f.note = "", "URL copied."
	}
	if f.newPath.Clicked(gtx) && a.mcp.srv != nil {
		v := a.cfg.MCP.Clone()
		v.Path = config.NewMCPPath()
		f.report(a.setMCP(v), "The URL has a new path; the old one no longer works.")
	}
	if save {
		v, msg := f.values(a.cfg.MCP)
		if msg != "" {
			f.err, f.note = msg, ""
			return
		}
		f.report(a.setMCP(v), "Saved.")
	}
}

// report shows err, or note if there is none.
func (f *mcpForm) report(err error, note string) {
	f.err, f.note = "", note
	if err != nil {
		f.err, f.note = err.Error(), ""
	}
}

// mcpContent is the MCP section of the settings card.
func (a *App) mcpContent(gtx layout.Context) layout.Dimensions {
	f := &a.mcp.form
	th := a.th
	children := []layout.FlexChild{
		vspace(4),
		layout.Rigid(label(th, 13, colMuted, "Lets AI agents use your open sessions through the Model Context Protocol: "+
			"they can run commands in the terminal, where you see them, and transfer files. These settings stay on this device.").Layout),
		vspace(18),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return switchRow(gtx, th, &f.enabled, "Enable MCP server", "Runs while go-ssh is open and unlocked")
		}),
		vspace(14),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return switchRow(gtx, th, &f.all, "Listen on all interfaces", "Off: only programs on this computer can connect")
		}),
		vspace(fieldGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.port, "Port", strconv.Itoa(config.DefaultMCPPort), true)
		}),
	}
	if f.all.Value {
		children = append(children, vspace(12), layout.Rigid(label(th, 12, colDanger,
			"The connection is not encrypted (http). Anyone on the network who sees the URL can run commands in your sessions.").Layout))
	}
	children = append(children, vspace(18))
	msg := f.err
	if msg == "" && a.mcp.startErr != "" {
		msg = "The MCP server is not running. " + a.mcp.startErr
	}
	children = append(children, formMessage(th, msg, f.note)...)
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
			return button(gtx, th, &f.save, btnPrimary, "Save")
		})
	}))
	if a.mcp.srv != nil {
		children = append(children, vspace(18), layout.Rigid(divider), vspace(14), layout.Rigid(a.mcpURL))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// mcpURL shows the address of the running server.
func (a *App) mcpURL(gtx layout.Context) layout.Dimensions {
	f := &a.mcp.form
	th := a.th
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(fieldLabel(th, "URL for agents")),
		vspace(fieldLabelGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := monoLabel(th, 13, colText, a.mcp.srv.URL())
			l.WrapPolicy = text.WrapGraphemes
			return l.Layout(gtx)
		}),
		vspace(6),
		layout.Rigid(label(th, 12, colMuted, "Keep it secret like a password: whoever has it can use your open sessions.").Layout),
		vspace(10),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return smallButton(gtx, th, &f.copy, btnGhost, "Copy URL")
				}),
				hspace(8),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return smallButton(gtx, th, &f.newPath, btnGhost, "New path")
				}),
			)
		}),
	)
}

// switchRow is a switch with a title over a short description on its left.
func switchRow(gtx layout.Context, th *material.Theme, b *widget.Bool, title, desc string) layout.Dimensions {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(label(th, 14, colText, title).Layout),
				layout.Rigid(label(th, 12, colMuted, desc).Layout),
			)
		}),
		hspace(12),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			sw := material.Switch(th, b, title)
			sw.Color.Enabled = colAccent
			sw.Color.Disabled = colMuted
			sw.Color.Track = colSurface3
			return withPointer(gtx, sw.Layout)
		}),
	)
}
