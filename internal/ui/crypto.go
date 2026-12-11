package ui

import (
	"slices"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/widget"

	"go-ssh/internal/config"
	"go-ssh/internal/sshclient"
)

// cryptoForm is the encryption settings card: which algorithms are offered
// to servers.
type cryptoForm struct {
	open bool
	// checks holds one box per algorithm of each category.
	checks map[sshclient.Category]map[string]*widget.Bool
	// fields are the dropdowns of the categories; one is open at a time.
	fields map[sshclient.Category]*multiSelect

	gear, fromStatus             widget.Clickable
	modern, defaults, save, back widget.Clickable
	err                          string
}

// show opens the form with s, or the defaults when s is nil, with every
// dropdown closed.
func (f *cryptoForm) show(s *config.CryptoSettings) {
	f.set(s)
	for _, m := range f.fields {
		m.open = false
	}
	f.err = ""
	f.open = true
}

// set ticks the boxes of the algorithms s allows.
func (f *cryptoForm) set(s *config.CryptoSettings) {
	if s == nil {
		s = sshclient.Defaults()
	}
	if f.checks == nil {
		f.checks = map[sshclient.Category]map[string]*widget.Bool{}
		f.fields = map[sshclient.Category]*multiSelect{}
	}
	for _, c := range sshclient.Categories {
		if f.fields[c] == nil {
			f.fields[c] = new(multiSelect)
		}
		if f.checks[c] == nil {
			f.checks[c] = map[string]*widget.Bool{}
		}
		allowed := sshclient.Get(s, c)
		for _, a := range sshclient.Catalog(c) {
			b := f.checks[c][a.Name]
			if b == nil {
				b = new(widget.Bool)
				f.checks[c][a.Name] = b
			}
			b.Value = slices.Contains(allowed, a.Name)
		}
	}
}

// items lists every algorithm of c for its dropdown, in catalog order.
// Legacy algorithms are always there, tagged as such.
func (f *cryptoForm) items(c sshclient.Category) []msItem {
	var items []msItem
	for _, alg := range sshclient.Catalog(c) {
		it := msItem{name: alg.Name, tag: alg.Tag, value: f.checks[c][alg.Name]}
		if alg.Legacy {
			it.tag, it.danger = "legacy, insecure", true
		}
		items = append(items, it)
	}
	return items
}

// values returns the ticked algorithms, in catalog order.
func (f *cryptoForm) values() *config.CryptoSettings {
	v := &config.CryptoSettings{}
	for _, c := range sshclient.Categories {
		var names []string
		for _, a := range sshclient.Catalog(c) {
			if b := f.checks[c][a.Name]; b != nil && b.Value {
				names = append(names, a.Name)
			}
		}
		sshclient.Set(v, c, names)
	}
	return v
}

// cryptoToStore checks v and returns what the config file keeps: nil for
// the defaults, so a newer library's defaults apply to them. An empty
// category is refused: x/crypto would quietly use its defaults for it.
func cryptoToStore(v *config.CryptoSettings) (*config.CryptoSettings, string) {
	for _, c := range sshclient.Categories {
		if len(sshclient.Get(v, c)) == 0 {
			return nil, "Allow at least one " + c.Noun() + "."
		}
	}
	if sshclient.SameSet(v, sshclient.Defaults()) {
		return nil, ""
	}
	return v, ""
}

// handleCryptoForm processes the encryption settings buttons.
func (a *App) handleCryptoForm(gtx layout.Context) {
	f := &a.crypto
	if f.gear.Clicked(gtx) || f.fromStatus.Clicked(gtx) {
		f.show(a.cfg.Crypto)
	}
	if !f.open {
		return
	}
	// A changed box makes an earlier complaint stale.
	for _, boxes := range f.checks {
		for _, b := range boxes {
			if b.Update(gtx) {
				f.err = ""
			}
		}
	}
	for _, c := range sshclient.Categories {
		if m := f.fields[c]; m.update(gtx) && m.open {
			for _, o := range f.fields {
				o.open = o == m
			}
		}
	}
	if f.modern.Clicked(gtx) {
		f.set(sshclient.Modern())
		f.err = ""
	}
	if f.defaults.Clicked(gtx) {
		f.set(nil)
		f.err = ""
	}
	if f.back.Clicked(gtx) {
		f.open = false
	}
	if f.save.Clicked(gtx) {
		v, msg := cryptoToStore(f.values())
		if msg != "" {
			f.err = msg
			return
		}
		old := a.cfg.Crypto
		a.cfg.Crypto = v
		if err := a.storeConfig(); err != nil {
			a.cfg.Crypto = old
			f.err = "Cannot save the config file: " + err.Error()
			return
		}
		f.open = false
		a.setStatus("Encryption settings saved.", false)
	}
}

// cryptoContent is the encryption settings card, shown in place of the
// connect form.
func (a *App) cryptoContent(gtx layout.Context) layout.Dimensions {
	f := &a.crypto
	th := a.th
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(th, 24, colText, "Encryption")
			l.Font.Weight = font.Bold
			return l.Layout(gtx)
		}),
		vspace(4),
		layout.Rigid(label(th, 13, colMuted, "The algorithms go-ssh offers to servers, most preferred first. "+
			"A connection fails if a server supports none of them. These settings stay on this device.").Layout),
		vspace(16),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return smallButton(gtx, th, &f.modern, btnGhost, "Modern only")
				}),
				hspace(8),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return smallButton(gtx, th, &f.defaults, btnGhost, "Defaults")
				}),
			)
		}),
	}
	for _, c := range sshclient.Categories {
		children = append(children, vspace(18), layout.Rigid(fieldLabel(th, c.Title())))
		if c == sshclient.MAC {
			children = append(children, vspace(2),
				layout.Rigid(label(th, 11, colMuted, "Only used with ciphers that are not AEAD.").Layout))
		}
		children = append(children, vspace(4), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return f.fields[c].layout(gtx, th, f.items(c))
		}))
	}
	children = append(children, vspace(20))
	if f.err != "" {
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return surface(gtx, colDangerBg, withAlpha(colDanger, 0x50), 10, layout.UniformInset(12),
						label(th, 13, colDanger, f.err).Layout)
				})
			}),
			vspace(16),
		)
	}
	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return button(gtx, th, &f.save, btnPrimary, "Save")
				})
			}),
			hspace(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &f.back, btnGhost, "Cancel")
			}),
		)
	}))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}
