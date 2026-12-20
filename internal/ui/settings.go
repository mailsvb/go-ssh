package ui

import (
	"image"
	"image/color"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// settingsSection is what the settings card shows.
type settingsSection int

const (
	settingsList settingsSection = iota // the buttons of the sections
	settingsSecurity
	settingsSync
	settingsMCP
)

// settingsCard is the settings menu behind the gear, shown in place of the
// connect form: a list of sections, or one of them.
type settingsCard struct {
	open    bool
	section settingsSection

	gear, close, back widget.Clickable
	entries           [3]widget.Clickable // one per settingsEntries
}

// settingsEntry is the button of a section in the list.
type settingsEntry struct {
	section     settingsSection
	title, text string
	icon        func(gtx layout.Context, s int, c color.NRGBA)
}

var settingsEntries = [...]settingsEntry{
	{settingsSecurity, "Security", "Algorithms and app password", shieldIcon},
	{settingsSync, "Sync", "Share between devices", refreshIcon},
	{settingsMCP, "MCP server", "Let AI agents use open sessions", plugIcon},
}

// openSettings shows the settings card at section, with the stored values.
// Settings need the config file to be kept in.
func (a *App) openSettings(section settingsSection) {
	if a.store == nil {
		return
	}
	switch section {
	case settingsSecurity:
		a.crypto.show(a.cfg.Crypto)
	case settingsSync:
		a.sync.form.show(a.cfg.Sync)
	case settingsMCP:
		a.mcp.form.show(a.cfg.MCP)
	}
	a.settings.open, a.settings.section = true, section
	a.dash.settingsScroll.Position = layout.Position{}
}

// closeSettings goes back to the connect form.
func (a *App) closeSettings() {
	a.settings.open = false
	a.dash.settingsScroll.Position = layout.Position{}
}

// handleSettings processes the settings card's input.
func (a *App) handleSettings(gtx layout.Context) {
	s := &a.settings
	if s.gear.Clicked(gtx) {
		a.openSettings(settingsList)
	}
	if s.close.Clicked(gtx) {
		a.closeSettings()
	}
	if s.back.Clicked(gtx) {
		a.openSettings(settingsList)
	}
	for i, e := range settingsEntries {
		if s.entries[i].Clicked(gtx) {
			a.openSettings(e.section)
		}
	}
	if !s.open {
		return
	}
	switch s.section {
	case settingsSecurity:
		a.handleCryptoForm(gtx)
	case settingsSync:
		a.handleSyncForm(gtx)
	case settingsMCP:
		a.handleMCPForm(gtx)
	}
}

// settingsContent is the content of the settings card.
func (a *App) settingsContent(gtx layout.Context) layout.Dimensions {
	s := &a.settings
	th := a.th
	title, content := "Settings", a.settingsList
	switch s.section {
	case settingsSecurity:
		title, content = "Security", a.cryptoContent
	case settingsSync:
		title, content = "Sync", a.syncContent
	case settingsMCP:
		title, content = "MCP server", a.mcpContent
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					if s.section == settingsList {
						return layout.Dimensions{}
					}
					return layout.Inset{Right: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return iconButton(gtx, &s.back, func(gtx layout.Context, s int, c color.NRGBA) {
							chevronIcon(gtx, s, c, true)
						})
					})
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					l := label(th, 24, colText, title)
					l.Font.Weight = font.Bold
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return iconButton(gtx, &s.close, closeIcon)
				}),
			)
		}),
		layout.Rigid(content),
	)
}

// settingsList shows a button for each section.
func (a *App) settingsList(gtx layout.Context) layout.Dimensions {
	children := []layout.FlexChild{vspace(8)}
	for i, e := range settingsEntries {
		if mobile && e.section == settingsMCP {
			continue // the system stops apps in the background
		}
		children = append(children, vspace(8), layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return entryButton(gtx, a.th, &a.settings.entries[i], e)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// entryButton is a full-width button with an icon, a title over a short
// description, and an arrow.
func entryButton(gtx layout.Context, th *material.Theme, c *widget.Clickable, e settingsEntry) layout.Dimensions {
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		pointer.CursorPointer.Add(gtx.Ops)
		bg, border := colSurface2, colBorder
		if c.Hovered() {
			bg = colSurface3
		}
		if gtx.Focused(c) {
			border = colAccent
		}
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return surface(gtx, bg, border, 10, layout.Inset{Top: 8, Bottom: 8, Left: 12, Right: 10},
			func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(icon(gtx.Dp(20), func(gtx layout.Context, s int) { e.icon(gtx, s, colAccent) })),
					hspace(12),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								l := label(th, 14, colText, e.title)
								l.Font.Weight = font.SemiBold
								return l.Layout(gtx)
							}),
							layout.Rigid(label(th, 12, colMuted, e.text).Layout),
						)
					}),
					layout.Rigid(icon(gtx.Dp(14), func(gtx layout.Context, s int) { chevronIcon(gtx, s, colMuted, false) })),
				)
			})
	})
}

// formMessage goes above a form's save button: a box with what is wrong with
// the input, or else a plain note such as "Saved.". It is nil when there is
// neither.
func formMessage(th *material.Theme, err, note string) []layout.FlexChild {
	switch {
	case err != "":
		return []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return fullWidth(gtx, func(gtx layout.Context) layout.Dimensions {
					return surface(gtx, colDangerBg, withAlpha(colDanger, 0x50), 10, layout.UniformInset(12),
						label(th, 13, colDanger, err).Layout)
				})
			}),
			vspace(16),
		}
	case note != "":
		return []layout.FlexChild{layout.Rigid(label(th, 13, colMuted, note).Layout), vspace(10)}
	}
	return nil
}

// recorded lays out w without drawing it; the caller adds the result.
func recorded(gtx layout.Context, w layout.Widget) (op.CallOp, image.Point) {
	m := op.Record(gtx.Ops)
	dims := w(gtx)
	return m.Stop(), dims.Size
}
