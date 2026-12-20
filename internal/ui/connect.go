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
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/config"
	"go-ssh/internal/native"
	"go-ssh/internal/sshkey"
)

// connectForm holds the fields of the connection editor: the address, the
// login and the alias of one connection.
type connectForm struct {
	host, port, user, password, passphrase, alias widget.Editor
	pickKey, clearKey                             widget.Clickable

	// key is the private key to log in with, shown as a chip in place of
	// the password; nil means password login.
	key *sshkey.Key
	// keptPassword is a password stored next to the key, the fallback when
	// the key is not accepted. It goes back into the field when the key is
	// taken off.
	keptPassword string
	// picking is set while the key file dialog is open.
	picking bool
	// focus, if set, gets the keyboard focus on the next frame.
	focus *widget.Editor
	// err is the error of the last key the form was given; the editor
	// shows it.
	err string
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
	return f
}

func (f *connectForm) editors() []*widget.Editor {
	return []*widget.Editor{&f.host, &f.port, &f.user, &f.password, &f.passphrase, &f.alias}
}

// fill loads a stored connection into the form.
func (f *connectForm) fill(c config.Connection) error {
	defer func() { f.focus = nil }() // leave the focus where it is
	f.host.SetText(c.Host)
	f.port.SetText(strconv.Itoa(c.Port))
	f.user.SetText(c.User)
	f.alias.SetText(c.Alias)
	f.setKey(nil)
	f.keptPassword = ""
	f.password.SetText(c.Password)
	if c.PrivateKey == "" {
		return nil
	}
	k, err := sshkey.ParseText(c.PrivateKey)
	if err != nil {
		return errors.New("The stored key cannot be used: " + err.Error())
	}
	k.Name = "Stored key"
	f.password.SetText("")
	f.keptPassword = c.Password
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

// takeKey uses k in place of what the password field holds. A typed
// password stays as the fallback.
func (f *connectForm) takeKey(k *sshkey.Key) {
	if pw := f.password.Text(); pw != "" && !sshkey.LooksLikeKey(pw) {
		f.keptPassword = pw
	}
	f.password.SetText("")
	f.setKey(k)
	f.err = ""
}

// dropKey goes back to the password, with the one kept next to the key.
func (f *connectForm) dropKey() {
	f.setKey(nil)
	f.password.SetText(f.keptPassword)
	f.keptPassword = ""
}

// address returns the trimmed address fields and whether they are
// complete.
func (f *connectForm) address() (host string, port int, user string, ok bool) {
	host = strings.TrimSpace(f.host.Text())
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	user = strings.TrimSpace(f.user.Text())
	port, err := strconv.Atoi(strings.TrimSpace(f.port.Text()))
	ok = host != "" && user != "" && err == nil && port > 0 && port < 65536
	return
}

// values returns the trimmed inputs and whether they are complete for a
// login.
func (f *connectForm) values() (host string, port int, user string, cred credentials, ok bool) {
	host, port, user, ok = f.address()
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
		f.err = "Cannot use the pasted key: " + err.Error()
		return
	}
	k.Name = "Pasted key"
	f.takeKey(k)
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
				f.err = "Cannot use this key file: " + err.Error()
			default:
				f.takeKey(k)
			}
		})
	}()
}

// layoutConnect draws the connect screen: the password card while the
// app is locked, else the settings card or the dashboard of the stored
// connections, with the editor over it when it is open.
func (a *App) layoutConnect(gtx layout.Context) layout.Dimensions {
	if a.lock.mode != lockNone {
		return a.layoutLock(gtx)
	}
	a.handleSettings(gtx)
	paintBg(gtx, colBg)
	if a.settings.open {
		return layoutCard(gtx, &a.dash.settingsScroll, a.settingsContent)
	}
	dims := a.layoutDashboard(gtx)
	a.layoutEditor(gtx)
	a.layoutDeleteConfirm(gtx)
	return dims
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

// formFields lays out the fields of the form.
func (a *App) formFields(gtx layout.Context) layout.Dimensions {
	f := a.form
	th := a.th
	children := []layout.FlexChild{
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
	}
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
			return field(gtx, th, &f.alias, "Name (optional)", "Shown instead of the address", false)
		}),
	)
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
