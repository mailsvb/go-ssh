package ui

import (
	"errors"
	"image"
	"image/color"
	"strconv"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/config"
	"go-ssh/internal/native"
	"go-ssh/internal/sshkey"
)

// connectForm holds the state of the connect screen.
type connectForm struct {
	host, port, user, password, passphrase, alias widget.Editor
	store                                         widget.Bool
	connect, pickKey, clearKey                    widget.Clickable
	saved                                         dropdown
	focusOnce                                     bool

	// picked is the stored connection the form was filled from; its User is
	// empty when there is none.
	picked config.Connection

	// key is the private key to log in with, shown as a chip in place of
	// the password; nil means password login.
	key *sshkey.Key
	// picking is set while the key file dialog is open.
	picking bool
	// scroll moves the card on screens too short for it.
	scroll layout.List
	// focus, if set, gets the keyboard focus on the next frame.
	focus *widget.Editor
}

// credentials is how to log in: a password, or a key and its passphrase.
type credentials struct {
	password   string
	key        *sshkey.Key
	passphrase string
}

func newConnectForm() *connectForm {
	f := &connectForm{}
	for _, e := range f.editors() {
		e.SingleLine = true
		e.Submit = true
	}
	f.port.Filter = "0123456789"
	f.port.MaxLen = 5
	f.port.SetText("22")
	f.password.Mask = '•'
	f.passphrase.Mask = '•'
	f.alias.MaxLen = 64
	f.store.Value = true
	return f
}

func (f *connectForm) editors() []*widget.Editor {
	return []*widget.Editor{&f.host, &f.port, &f.user, &f.password, &f.passphrase, &f.alias}
}

// applyAlias names e, the entry for what the form connects to. An empty
// field removes the alias only if e is the entry picked from the list: who
// types in a known host by hand has not seen its alias.
func applyAlias(e *config.Connection, alias string, picked config.Connection) {
	if alias != "" || (picked.User != "" && e.Same(picked)) {
		e.Alias = alias
	}
}

// fill loads a stored connection into the form.
func (f *connectForm) fill(c config.Connection) error {
	defer func() { f.focus = nil }() // leave the focus where it is
	f.host.SetText(c.Host)
	f.port.SetText(strconv.Itoa(c.Port))
	f.user.SetText(c.User)
	f.alias.SetText(c.Alias)
	f.picked = config.Connection{Host: c.Host, Port: c.Port, User: c.User}
	f.store.Value = true
	f.setKey(nil)
	f.password.SetText(c.Password)
	if c.PrivateKey == "" {
		return nil
	}
	f.password.SetText("")
	k, err := sshkey.ParseText(c.PrivateKey)
	if err != nil {
		return errors.New("The stored key cannot be used: " + err.Error())
	}
	k.Name = "Stored key"
	f.setKey(k)
	f.passphrase.SetText(c.KeyPassphrase)
	return nil
}

// setKey switches the form to key login with k, or back to the password
// when k is nil.
func (f *connectForm) setKey(k *sshkey.Key) {
	f.key = k
	f.passphrase.SetText("")
	switch {
	case k == nil:
		f.focus = &f.password
	case k.Encrypted:
		f.focus = &f.passphrase
	default:
		f.focus = nil
	}
}

// values returns the trimmed inputs and whether they are complete.
func (f *connectForm) values() (host string, port int, user string, cred credentials, ok bool) {
	host = strings.TrimSpace(f.host.Text())
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	user = strings.TrimSpace(f.user.Text())
	port, err := strconv.Atoi(strings.TrimSpace(f.port.Text()))
	ok = host != "" && user != "" && err == nil && port > 0 && port < 65536
	if f.key != nil {
		cred.key = f.key
		if f.key.Encrypted {
			cred.passphrase = f.passphrase.Text()
			ok = ok && cred.passphrase != ""
		}
		return
	}
	// Key text is never sent as a password, not even a damaged one.
	cred.password = f.password.Text()
	ok = ok && cred.password != "" && !sshkey.LooksLikeKey(cred.password)
	return
}

// takePastedKey turns key text pasted into the password field into a key.
func (a *App) takePastedKey() {
	f := a.form
	txt := f.password.Text()
	if f.key != nil || !sshkey.LooksLikeKey(txt) {
		return
	}
	f.password.SetText("")
	k, err := sshkey.ParseText(txt)
	if err != nil {
		a.showError("Cannot use the pasted key: " + err.Error())
		return
	}
	k.Name = "Pasted key"
	f.setKey(k)
	a.clearError()
}

// chooseKeyFile opens the file dialog and loads the chosen key.
func (a *App) chooseKeyFile() {
	f := a.form
	if f.picking {
		return
	}
	f.picking = true
	go func() {
		path, err := a.native.OpenKeyFile("Choose a private key (OpenSSH or PuTTY .ppk)")
		var k *sshkey.Key
		if err == nil {
			k, err = sshkey.LoadFile(path)
		}
		a.post(func() {
			f.picking = false
			switch {
			case errors.Is(err, native.ErrCancelled):
			case err != nil:
				a.showError("Cannot use this key file: " + err.Error())
			default:
				f.password.SetText("")
				f.setKey(k)
				a.clearError()
			}
		})
	}()
}

// layoutConnect draws the centered connect card. submit is called when the
// user asks to connect with complete input.
func (a *App) layoutConnect(gtx layout.Context) layout.Dimensions {
	if a.lock.mode != lockNone {
		return a.layoutLock(gtx)
	}
	f := a.form

	if !f.focusOnce && !a.settings.open {
		f.focusOnce = true
		if len(a.cfg.Connections) == 0 {
			gtx.Execute(keyFocus(&f.host))
		}
	}

	// Handle editor submits (Enter) and button clicks.
	submit := false
	for _, e := range f.editors() {
		for {
			ev, ok := e.Update(gtx)
			if !ok {
				break
			}
			switch ev.(type) {
			case widget.SubmitEvent:
				submit = true
			case widget.ChangeEvent:
				if e == &f.password {
					a.takePastedKey()
				}
			}
		}
	}
	if f.connect.Clicked(gtx) {
		submit = true
	}
	if f.pickKey.Clicked(gtx) {
		a.chooseKeyFile()
	}
	if f.clearKey.Clicked(gtx) {
		f.setKey(nil)
	}
	if idx, ok := f.saved.deleted(gtx); ok && idx < len(a.cfg.Connections) {
		c := a.cfg.Connections[idx]
		a.cfg.Delete(c.User, c.Host, c.Port)
		if err := a.saveConfig(); err != nil {
			a.showError("Cannot save the config file: " + err.Error())
		}
	}
	if idx, ok := f.saved.selected(gtx); ok && idx < len(a.cfg.Connections) {
		if err := f.fill(a.cfg.Connections[idx]); err != nil {
			a.showError(err.Error())
		} else {
			a.clearError()
		}
	}
	a.handleSettings(gtx)
	if f.focus != nil && !a.settings.open {
		gtx.Execute(keyFocus(f.focus))
		f.focus = nil
	}
	_, _, _, _, complete := f.values()
	if submit && complete && !a.connecting {
		a.connect()
	}

	paintBg(gtx, colBg)
	defer f.saved.layoutScrim(gtx)
	return layoutCard(gtx, &f.scroll, func(gtx layout.Context) layout.Dimensions {
		if a.settings.open {
			return a.settingsContent(gtx)
		}
		return a.formContent(gtx, complete)
	})
}

// layoutCard draws content on the centered card of the start screens.
func layoutCard(gtx layout.Context, scroll *layout.List, content layout.Widget) layout.Dimensions {
	card := func(gtx layout.Context) layout.Dimensions {
		margin, pad := gtx.Dp(32), unit.Dp(32)
		if mobile {
			margin, pad = gtx.Dp(16), 20
		}
		width := gtx.Dp(460)
		if width > gtx.Constraints.Max.X-margin {
			width = gtx.Constraints.Max.X - margin
		}
		gtx.Constraints.Min.X = width
		gtx.Constraints.Max.X = width
		gtx.Constraints.Min.Y = 0

		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(pad).Layout(gtx, content)
		call := m.Stop()
		shadow(gtx, dims.Size, 18)
		fillRRect(gtx, dims.Size, 18, colSurface)
		strokeRRect(gtx, dims.Size, 18, 1, colBorder)
		call.Add(gtx.Ops)
		return dims
	}
	return centerOrScroll(gtx, scroll, card)
}

func (a *App) formContent(gtx layout.Context, complete bool) layout.Dimensions {
	f := a.form
	th := a.th
	var children []layout.FlexChild

	children = append(children,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					l := label(th, 24, colText, "New SSH session")
					l.Font.Weight = font.Bold
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					// Settings need the config file to be kept in.
					if a.store == nil {
						return layout.Dimensions{}
					}
					return iconButton(gtx, &a.settings.gear, gearIcon)
				}),
			)
		}),
		vspace(4),
		layout.Rigid(label(th, 13, colMuted, "Connect with a password or an SSH key: paste the key, or pick a key file with the key button.").Layout),
		vspace(18),
	)

	if len(a.cfg.Connections) > 0 {
		items := make([]string, len(a.cfg.Connections))
		icons := make([]string, len(a.cfg.Connections))
		for i, c := range a.cfg.Connections {
			items[i], icons[i] = c.Name(), c.OS
		}
		f.saved.items, f.saved.icons = items, icons
		f.saved.deletable = true
		children = append(children,
			layout.Rigid(fieldLabel(th, "Saved connections")),
			vspace(fieldLabelGap),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return f.saved.layout(gtx, th, "Select a saved connection…")
			}),
			vspace(15),
			layout.Rigid(divider),
			vspace(15),
		)
	}

	children = append(children,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.End}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return field(gtx, th, &f.host, "Host", "IP address or FQDN", false)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Left: 8, Right: 8, Bottom: 7}.Layout(gtx,
						func(gtx layout.Context) layout.Dimensions {
							l := monoLabel(th, 20, colMuted, ":")
							l.Font.Weight = font.Bold
							return l.Layout(gtx)
						})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Dp(92)
					gtx.Constraints.Max.X = gtx.Dp(92)
					return field(gtx, th, &f.port, "Port", "22", true)
				}),
			)
		}),
		vspace(fieldGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.user, "Username", "root", false)
		}),
		vspace(fieldGap),
		layout.Rigid(a.authField),
	)
	if f.key != nil && f.key.Encrypted {
		children = append(children,
			vspace(fieldGap),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return field(gtx, th, &f.passphrase, "Key passphrase", "••••••••", false)
			}),
		)
	}
	children = append(children,
		vspace(fieldGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			// Only a stored connection has an alias. The field stays in place
			// without one, so the switch below does not move when clicked.
			if !f.store.Value {
				gtx = gtx.Disabled()
				defer paint.PushOpacity(gtx.Ops, 0.45).Pop()
			}
			return field(gtx, th, &f.alias, "Alias (optional)", "Name in the list of saved connections", false)
		}),
		vspace(14),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(label(th, 14, colText, "Store connection").Layout),
						layout.Rigid(label(th, 12, colMuted, "Saves login and pinned host key, encrypted").Layout),
					)
				}),
				hspace(12),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					sw := material.Switch(th, &f.store, "Store connection")
					sw.Color.Enabled = colAccent
					sw.Color.Disabled = colMuted
					sw.Color.Track = colSurface3
					return withPointer(gtx, sw.Layout)
				}),
			)
		}),
	)
	children = append(children, vspace(18))

	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		txt := "Connect"
		if a.connecting {
			txt = "Connecting…"
		}
		if !complete || a.connecting {
			gtx = gtx.Disabled()
		}
		return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
			return button(gtx, th, &f.connect, btnPrimary, txt)
		})
	}))

	// On phones the file sits in the app's sandbox, out of the user's reach.
	if a.cfgPath != "" && !mobile {
		children = append(children, vspace(14), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(th, 11, withAlpha(colMuted, 0xa0), a.cfgPath)
			l.MaxLines = 1
			l.Truncator = "…"
			return l.Layout(gtx)
		}))
	}

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// authField is the password field. It takes a password or pasted key text;
// a key shows as a chip instead. The key button on the right picks a key
// file.
func (a *App) authField(gtx layout.Context) layout.Dimensions {
	f := a.form
	th := a.th
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(fieldLabel(th, "Password or private key")),
		vspace(fieldLabelGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			border := colBorder
			if f.key == nil && gtx.Focused(&f.password) {
				border = colAccent
			}
			return fieldBox(gtx, colSurface2, border, 6,
				func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							if f.key != nil {
								return keyChip(gtx, th, f.key, &f.clearKey)
							}
							e := material.Editor(th, &f.password, "Password, or paste a private key")
							e.Color = colText
							e.HintColor = withAlpha(colMuted, 0x90)
							e.SelectionColor = withAlpha(colAccent, 0x60)
							e.TextSize = 15
							return e.Layout(gtx)
						}),
						hspace(6),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							if f.picking {
								gtx = gtx.Disabled()
							}
							return iconButton(gtx, &f.pickKey, keyIcon)
						}),
					)
				})
		}),
	)
}

// keyChip shows the chosen key: icon, name, type and comment, and a button
// to go back to the password.
func keyChip(gtx layout.Context, th *material.Theme, k *sshkey.Key, clear *widget.Clickable) layout.Dimensions {
	var detail []string
	if k.Type != "" {
		detail = append(detail, k.Type)
	}
	if k.Encrypted {
		detail = append(detail, "encrypted")
	}
	if k.Comment != "" {
		detail = append(detail, k.Comment)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			s := gtx.Dp(16)
			return icon(s, func(gtx layout.Context, s int) { keyIcon(gtx, s, colAccent) })(gtx)
		}),
		hspace(8),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(th, 15, colText, k.Name)
			l.MaxLines = 1
			l.Truncator = "…"
			return l.Layout(gtx)
		}),
		hspace(8),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			l := label(th, 13, colMuted, strings.Join(detail, " · "))
			l.MaxLines = 1
			l.Truncator = "…"
			return l.Layout(gtx)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return iconButton(gtx, clear, closeIcon)
		}),
	)
}

// Metrics of the input and select fields.
const (
	fieldHeight   = unit.Dp(36)
	fieldLabelGap = unit.Dp(4)  // between a label and its field
	fieldGap      = unit.Dp(11) // between a field and the next label
)

// fieldBox is the full-width frame of an input or select field, with w
// centered vertically. It grows when large text needs more than its height.
func fieldBox(gtx layout.Context, bg, border color.NRGBA, right unit.Dp, w layout.Widget) layout.Dimensions {
	const pad = 4 // the inset keeps the minimum height for its content
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(fieldHeight)-2*gtx.Dp(pad))
	return surface(gtx, bg, border, 10, layout.Inset{Top: pad, Bottom: pad, Left: 12, Right: right},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return w(gtx)
			})
		})
}

func fieldLabel(th *material.Theme, txt string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		l := label(th, 12, colMuted, strings.ToUpper(txt))
		l.Font.Weight = font.SemiBold
		return l.Layout(gtx)
	}
}

// field draws a labelled single-line editor with a focus ring.
func field(gtx layout.Context, th *material.Theme, ed *widget.Editor, title, hint string, mono bool) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(fieldLabel(th, title)),
		vspace(fieldLabelGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			border := colBorder
			if gtx.Focused(ed) {
				border = colAccent
			}
			return fieldBox(gtx, colSurface2, border, 12,
				func(gtx layout.Context) layout.Dimensions {
					e := material.Editor(th, ed, hint)
					e.Color = colText
					e.HintColor = withAlpha(colMuted, 0x90)
					e.SelectionColor = withAlpha(colAccent, 0x60)
					e.TextSize = 15
					if mono {
						e.Font = monoFont
					}
					return e.Layout(gtx)
				})
		}),
	)
}

func divider(gtx layout.Context) layout.Dimensions {
	sz := image.Pt(gtx.Constraints.Max.X, gtx.Dp(1))
	fillRRect(gtx, sz, 0, colBorder)
	return layout.Dimensions{Size: sz}
}
