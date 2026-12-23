package ui

import (
	"errors"
	"image"
	"strings"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/config"
	"go-ssh/internal/serial"
	"go-ssh/internal/sshkey"
)

// editMode says whether the editor adds a connection or changes one.
type editMode int

const (
	editAdd editMode = iota
	editChange
)

// connEditor is the window over the dashboard that adds or edits a stored
// connection. Its fields are App.form, or those of serial.
type connEditor struct {
	open bool
	mode editMode
	// onSerial says that the window shows a serial connection. A new one is
	// picked with the tabs, SSH and serial.
	onSerial bool
	tabs     [2]widget.Clickable
	serial   serialForm
	// orig is the identity (user, host, port) of the edited connection.
	orig config.Connection
	// note says why the editor opened, such as a missing password; err is
	// what is wrong with the input.
	note, err string
	// saving is set while a key is decoded to be stored; connect says to
	// connect once it is stored.
	saving, connect bool

	save, saveConnect, once, del, close, block widget.Clickable
	scroll                                     layout.List
}

// openEditor shows the editor: empty for editAdd, filled with c for
// editChange. note, if set, says what is missing to connect.
func (a *App) openEditor(mode editMode, c config.Connection, note string) {
	if a.edit.saving {
		return
	}
	a.form = newConnectForm()
	e := &a.edit
	scroll := e.scroll
	*e = connEditor{open: true, mode: mode, note: note, scroll: scroll}
	e.scroll.Position = layout.Position{}
	f := a.form
	if mode == editChange {
		e.orig = config.Connection{Host: c.Host, Port: c.Port, User: c.User}
		if err := f.fill(c); err != nil {
			e.err = err.Error()
		}
		switch {
		case note == "":
		case f.key != nil && f.key.Encrypted:
			f.focus = &f.passphrase
		case f.key == nil:
			f.focus = &f.password
		}
	} else {
		f.focus = &f.host
	}
	a.settings.open = false
	a.delConf = deleteConfirm{}
	a.clearError()
	a.w.Invalidate()
}

// closeEditor hides the editor and forgets what was typed into it.
func (a *App) closeEditor() {
	if a.edit.saving {
		return
	}
	a.edit.open = false
	a.edit.serial = serialForm{}
	a.form = newConnectForm()
}

// editIndex returns the index of the edited connection, -1 when the editor
// adds one or the connection is gone.
func (a *App) editIndex() int {
	if a.edit.mode != editChange {
		return -1
	}
	for i, c := range a.cfg.Connections {
		if c.Same(a.edit.orig) {
			return i
		}
	}
	return -1
}

// saveEditor stores the connection in the editor, and then connects to it
// if connect is set. A key is decoded first, in the background: that
// checks the passphrase and turns PuTTY keys into OpenSSH text.
func (a *App) saveEditor(connect bool) {
	e, f := &a.edit, a.form
	if e.saving {
		return
	}
	host, port, user, ok := f.address()
	if !ok {
		e.err = "Enter the host, a port between 1 and 65535 and the username."
		return
	}
	if err := a.checkUnique(host, port, user); err != nil {
		e.err = err.Error()
		return
	}
	if f.key == nil && sshkey.LooksLikeKey(f.password.Text()) {
		e.err = "The password field holds key text that cannot be used."
		return
	}
	if f.key != nil && f.key.Encrypted && f.passphrase.Text() == "" {
		e.err = "Enter the passphrase of the key."
		f.focus = &f.passphrase
		return
	}
	e.err = ""
	entry := config.Connection{Host: host, Port: port, User: user, Alias: strings.TrimSpace(f.alias.Text())}
	if f.key == nil {
		entry.Password = f.password.Text()
		a.storeEntry(entry, connect)
		return
	}
	k, passphrase := f.key, f.passphrase.Text()
	entry.Password, entry.KeyPassphrase = f.keptPassword, passphrase
	e.saving, e.connect = true, connect
	go func() {
		_, stored, err := k.Decode(passphrase)
		a.post(func() {
			e.saving = false
			switch {
			case errors.Is(err, sshkey.ErrWrongPassphrase):
				e.err = "Wrong key passphrase."
				f.focus = &f.passphrase
			case err != nil:
				e.err = "Cannot use the key: " + err.Error()
			default:
				entry.PrivateKey = string(stored)
				a.storeEntry(entry, e.connect)
			}
		})
	}()
}

// checkUnique reports an error if another stored connection has the
// identity user@host:port.
func (a *App) checkUnique(host string, port int, user string) error {
	n := config.Connection{Host: host, Port: port, User: user}
	idx := a.editIndex()
	for i, c := range a.cfg.Connections {
		if i != idx && c.Same(n) {
			return errors.New("A connection for " + n.Label() + " is already stored.")
		}
	}
	return nil
}

// storeEntry writes the address, alias and login of entry into the stored
// connections: in place of the edited one, which keeps its other fields,
// or as a new one at the end.
func (a *App) storeEntry(entry config.Connection, connect bool) {
	e := &a.edit
	if err := a.checkUnique(entry.Host, entry.Port, entry.User); err != nil {
		e.err = err.Error() // stored meanwhile, by sync
		return
	}
	if i := a.editIndex(); i >= 0 {
		c := a.cfg.Connections[i]
		if !strings.EqualFold(c.Host, entry.Host) || c.Port != entry.Port {
			// Another server: its host key is to be checked, its OS found.
			c.HostKey, c.OS = nil, ""
		}
		c.Host, c.Port, c.User, c.Alias = entry.Host, entry.Port, entry.User, entry.Alias
		c.Password, c.PrivateKey, c.KeyPassphrase = entry.Password, entry.PrivateKey, entry.KeyPassphrase
		a.cfg.Connections[i], entry = c, c
	} else {
		a.cfg.Connections = append(a.cfg.Connections, entry)
	}
	err := a.saveConfig()
	if err != nil && !errors.Is(err, errNoConfig) {
		e.err = "Cannot save the config file: " + err.Error()
		return
	}
	a.closeEditor()
	if connect {
		a.connectTo(entry)
	}
}

// connectOnce connects with what the editor holds, without storing it.
func (a *App) connectOnce() {
	host, port, user, cred, ok := a.form.values()
	if !ok {
		a.edit.err = "Enter the host, port, username and a password or key."
		return
	}
	if a.connecting {
		a.edit.err = "Wait until the current connection attempt has ended."
		return
	}
	a.closeEditor()
	a.dash.connecting = ""
	a.connect(connectReq{host: host, port: port, user: user, cred: cred})
}

// connectTo connects to the stored connection c with its stored login, and
// stores what the login changes. Without a stored login the editor asks
// for one.
func (a *App) connectTo(c config.Connection) {
	if a.connecting {
		a.showError("Wait until the current connection attempt has ended, then connect again.")
		return
	}
	r := connectReq{host: c.Host, port: c.Port, user: c.User, store: true}
	switch {
	case c.PrivateKey != "":
		k, err := sshkey.ParseText(c.PrivateKey)
		if err != nil {
			a.openEditor(editChange, c, "")
			return
		}
		if k.Encrypted && c.KeyPassphrase == "" {
			a.openEditor(editChange, c, "Enter the passphrase of the key to connect.")
			return
		}
		r.cred = credentials{key: k, passphrase: c.KeyPassphrase}
	case c.Password != "":
		r.cred.password = c.Password
	default:
		a.openEditor(editChange, c, "Enter the password, or pick a key, to connect.")
		return
	}
	a.dash.connecting = c.Label()
	a.connect(r)
}

// handleEditor processes the editor's input.
func (a *App) handleEditor(gtx layout.Context) {
	e, f := &a.edit, a.form
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
			a.closeEditor()
			return
		}
	}
	if e.close.Clicked(gtx) {
		a.closeEditor()
		return
	}
	for i := range e.tabs {
		if e.tabs[i].Clicked(gtx) && !e.saving && e.onSerial != (i == 1) {
			e.onSerial = i == 1
			e.err = ""
			if !e.onSerial {
				f.focus = &f.host
			}
		}
	}
	if e.onSerial {
		a.handleSerialForm(gtx)
		return
	}
	submit := false
	for _, ed := range f.editors() {
		for {
			ev, ok := ed.Update(gtx)
			if !ok {
				break
			}
			switch ev.(type) {
			case widget.SubmitEvent:
				submit = true
			case widget.ChangeEvent:
				if ed == &f.password {
					a.takePastedKey()
				}
			}
		}
	}
	if f.pickKey.Clicked(gtx) {
		a.chooseKeyFile()
	}
	if f.clearKey.Clicked(gtx) {
		f.dropKey()
	}
	if e.del.Clicked(gtx) {
		if i := a.editIndex(); i >= 0 {
			a.askDelete(a.cfg.Connections[i])
		}
	}
	if e.save.Clicked(gtx) {
		a.saveEditor(false)
	}
	if e.saveConnect.Clicked(gtx) || (submit && !a.connecting) {
		a.saveEditor(true)
	}
	if e.once.Clicked(gtx) {
		a.connectOnce()
	}
	if f.err != "" {
		e.err, f.err = f.err, ""
	}
	if f.focus != nil && !a.delConf.open {
		gtx.Execute(keyFocus(f.focus))
		f.focus = nil
	}
}

// layoutEditor draws the editor over the dashboard, if it is open.
func (a *App) layoutEditor(gtx layout.Context) {
	if !a.edit.open {
		return
	}
	a.handleEditor(gtx)
	if !a.edit.open {
		return
	}
	e := &a.edit
	modalBackdrop(gtx, &e.block)
	centerOrScroll(gtx, &e.scroll, func(gtx layout.Context) layout.Dimensions {
		pad := unit.Dp(28)
		if mobile || gtx.Constraints.Max.X < gtx.Dp(480) {
			pad = 20
		}
		width := max(1, min(gtx.Dp(500), gtx.Constraints.Max.X-gtx.Dp(16)))
		gtx.Constraints = layout.Exact(image.Pt(width, 0))
		gtx.Constraints.Max.Y = 1 << 20
		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(pad).Layout(gtx, a.editorContent)
		call := m.Stop()
		shadow(gtx, dims.Size, 20)
		fillRRect(gtx, dims.Size, 20, colSurface)
		strokeRRect(gtx, dims.Size, 20, 1, colBorder)
		call.Add(gtx.Ops)
		return dims
	})
}

// modalBackdrop dims the screen and keeps clicks off what is below.
func modalBackdrop(gtx layout.Context, block *widget.Clickable) {
	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, colScrim, clip.Rect{Max: size}.Op())
	block.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: size}
	})
}

func (a *App) editorContent(gtx layout.Context) layout.Dimensions {
	e := &a.edit
	th := a.th
	title, sub := "New connection", "Stored connections show up on the start screen."
	if e.mode == editChange {
		title, sub = "Edit connection", e.orig.Label()
		if e.onSerial {
			sub = e.serial.origName
		}
	}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					l := label(th, 22, colText, title)
					l.Font.Weight = font.Bold
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return iconButton(gtx, &e.close, closeIcon)
				}),
			)
		}),
		vspace(2),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(th, 13, colMuted, sub)
			l.MaxLines = 1
			l.Truncator = "…"
			return l.Layout(gtx)
		}),
		vspace(18),
	}
	if e.note != "" {
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return surface(gtx, withAlpha(colAccent, 0x18), withAlpha(colAccent, 0x50), 10, layout.UniformInset(12),
						label(th, 13, colAccentHi, e.note).Layout)
				})
			}),
			vspace(16),
		)
	}
	if e.mode == editAdd && serial.Supported {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			active := 0
			if e.onSerial {
				active = 1
			}
			return segmented(gtx, th, e.tabs[:], []string{"SSH", "Serial"}, active)
		}), vspace(18))
	}
	fields := a.formFields
	if e.onSerial {
		fields = a.serialFields
	}
	children = append(children, layout.Rigid(fields), vspace(20))
	children = append(children, formMessage(th, e.err, "")...)
	children = append(children, layout.Rigid(a.editorButtons))
	// On phones the file sits in the app's sandbox, out of the user's reach.
	if a.cfgPath != "" && !mobile {
		children = append(children, vspace(14), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(th, 11, withAlpha(colMuted, 0xa0), "Stored in "+a.cfgPath)
			l.MaxLines = 1
			l.Truncator = "…"
			return l.Layout(gtx)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// editorButtons are Save & connect, Save, and Delete (edit) or Connect
// without saving (add). Narrow cards stack them.
func (a *App) editorButtons(gtx layout.Context) layout.Dimensions {
	e := &a.edit
	th := a.th
	busy := e.saving
	connectTxt := "Save & connect"
	switch {
	case e.saving:
		connectTxt = "Saving…"
	case a.connecting:
		connectTxt = "Connecting…"
	}
	// A serial connection can be stored while its device is missing.
	missing := e.onSerial && !a.serialPresent(e.serial.device)
	saveConnect := func(gtx layout.Context) layout.Dimensions {
		if busy || a.connecting || missing {
			gtx = gtx.Disabled()
		}
		return button(gtx, th, &e.saveConnect, btnPrimary, connectTxt)
	}
	save := func(gtx layout.Context) layout.Dimensions {
		if busy {
			gtx = gtx.Disabled()
		}
		return button(gtx, th, &e.save, btnGhost, "Save")
	}
	extra := func(gtx layout.Context) layout.Dimensions {
		if busy {
			gtx = gtx.Disabled()
		}
		if e.mode == editChange {
			if (e.onSerial && a.cfg.SerialIndex(e.serial.orig) < 0) || (!e.onSerial && a.editIndex() < 0) {
				return layout.Dimensions{}
			}
			return button(gtx, th, &e.del, btnDanger, "Delete")
		}
		if a.connecting || missing {
			gtx = gtx.Disabled()
		}
		return textButton(gtx, th, &e.once, "Connect without saving")
	}
	if gtx.Constraints.Max.X < gtx.Dp(400) {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return fullWidth(gtx, saveConnect) }),
			vspace(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return fullWidth(gtx, save) }),
			vspace(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, extra)
			}),
		)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(extra),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Min.X, 0)}
		}),
		hspace(8),
		layout.Rigid(save),
		hspace(8),
		layout.Rigid(saveConnect),
	)
}

// textButton is a button without a frame, for a secondary action.
func textButton(gtx layout.Context, th *material.Theme, c *widget.Clickable, txt string) layout.Dimensions {
	fg := colMuted
	if gtx.Enabled() && c.Hovered() {
		fg = colText
	}
	if !gtx.Enabled() {
		fg = withAlpha(colMuted, 0x70)
	}
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return withPointer(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 11, Bottom: 11, Left: 4, Right: 4}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				l := label(th, 13, fg, txt)
				l.Font.Weight = font.Medium
				return l.Layout(gtx)
			})
		})
	})
}

// deleteConfirm asks before a stored connection is deleted.
type deleteConfirm struct {
	open   bool
	target config.Connection
	// serial, if set, is the connection to delete instead of target.
	serial *config.SerialConnection

	ok, cancel, block widget.Clickable
}

// askDelete asks whether to delete the stored connection c.
func (a *App) askDelete(c config.Connection) {
	a.delConf = deleteConfirm{open: true, target: c}
	a.w.Invalidate()
}

// deleteConnection deletes the stored connection c, and closes the editor
// if it shows c.
func (a *App) deleteConnection(c config.Connection) {
	if a.edit.open && a.edit.mode == editChange && a.edit.orig.Same(c) {
		a.closeEditor()
	}
	if !a.cfg.Delete(c.User, c.Host, c.Port) {
		return
	}
	if err := a.saveConfig(); err != nil && !errors.Is(err, errNoConfig) {
		a.showError("Cannot save the config file: " + err.Error())
	}
}

// layoutDeleteConfirm draws the question whether to delete, if it is open.
func (a *App) layoutDeleteConfirm(gtx layout.Context) {
	d := &a.delConf
	if !d.open {
		return
	}
	for {
		ev, ok := gtx.Event(key.Filter{Focus: d, Name: key.NameEscape}, key.Filter{Focus: d, Name: key.NameReturn})
		if !ok {
			break
		}
		if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
			if ke.Name == key.NameReturn {
				d.ok.Click()
			} else {
				d.cancel.Click()
			}
		}
	}
	if d.cancel.Clicked(gtx) {
		d.open = false
		return
	}
	if d.ok.Clicked(gtx) {
		d.open = false
		if d.serial != nil {
			a.deleteSerial(*d.serial)
		} else {
			a.deleteConnection(d.target)
		}
		return
	}
	name := connTitle(d.target)
	text := "The stored login and the pinned host key of " + d.target.Label() + " are removed. Open sessions stay connected."
	if d.serial != nil {
		name = d.serial.Name()
		text = "The stored settings of the device are removed. Open sessions stay connected."
	}
	gtx.Execute(key.FocusCmd{Tag: d})
	th := a.th
	size := gtx.Constraints.Max
	modalBackdrop(gtx, &d.block)
	area := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, d)
	area.Pop()
	layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		w := max(min(gtx.Dp(400), size.X-gtx.Dp(32)), 1)
		gtx.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, size.Y)}
		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(24).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							s := gtx.Dp(36)
							fillRRect(gtx, image.Pt(s, s), 10, colDangerBg)
							is := gtx.Dp(18)
							off := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
							trashIcon(gtx, is, colDanger)
							off.Pop()
							return layout.Dimensions{Size: image.Pt(s, s)}
						}),
						hspace(12),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							l := label(th, 17, colText, "Delete "+name+"?")
							l.Font.Weight = font.SemiBold
							return l.Layout(gtx)
						}),
					)
				}),
				vspace(12),
				layout.Rigid(label(th, 13, colMuted, text).Layout),
				vspace(20),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return layout.Dimensions{Size: image.Pt(gtx.Constraints.Min.X, 0)}
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return button(gtx, th, &d.cancel, btnGhost, "Cancel")
						}),
						hspace(8),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return button(gtx, th, &d.ok, btnDanger, "Delete")
						}),
					)
				}),
			)
		})
		call := m.Stop()
		shadow(gtx, dims.Size, 16)
		fillRRect(gtx, dims.Size, 16, colSurface)
		strokeRRect(gtx, dims.Size, 16, 1, colBorder)
		call.Add(gtx.Ops)
		return dims
	})
}
