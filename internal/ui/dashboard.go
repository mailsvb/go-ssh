package ui

import (
	"errors"
	"image"
	"image/color"
	"strconv"
	"strings"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/config"
	"go-ssh/internal/osicon"
)

// Metrics of the dashboard.
const (
	// listBreakpoint is the window width below which the dashboard always
	// shows the list.
	listBreakpoint = unit.Dp(560)
	cardMinWidth   = unit.Dp(250)
	cardHeight     = unit.Dp(148)
	cardRadius     = unit.Dp(16)
	gridGap        = unit.Dp(16)
	rowHeight      = unit.Dp(64)
	rowGap         = unit.Dp(8)
)

// connItem holds the buttons of one stored connection's card or row.
type connItem struct {
	card, edit, trash, play widget.Clickable
	hover                   gesture.Hover
}

// dashboard is the start screen: the stored connections as cards or a
// list, a search field, and the buttons to add one and to switch the view.
type dashboard struct {
	search                    widget.Editor
	clearSearch, add, addTile widget.Clickable
	viewCards, viewList       widget.Clickable
	addHover                  gesture.Hover
	list                      layout.List
	items                     []connItem
	settingsScroll            layout.List
	initDone                  bool
	// connecting is the label of the stored connection being connected to, or
	// the serialKey of its device, whose card shows a spinner while App.connecting.
	connecting string
}

func (d *dashboard) init() {
	if d.initDone {
		return
	}
	d.initDone = true
	d.search.SingleLine = true
	d.search.MaxLen = 100
	d.list.Axis = layout.Vertical
}

// connTitle is what a card shows in large: the alias, or else the address,
// without the port when it is 22.
func connTitle(c config.Connection) string {
	switch {
	case c.Alias != "":
		return c.Alias
	case c.Port == 22 || c.Port == 0:
		return c.Host
	}
	return config.Address(c.Host, c.Port)
}

// filterConns returns the indexes of the connections whose alias, host or
// user contains q, ignoring case; all for an empty q.
func filterConns(list []config.Connection, q string) []int {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]int, 0, len(list))
	for i, c := range list {
		if q == "" || strings.Contains(strings.ToLower(c.Alias), q) ||
			strings.Contains(strings.ToLower(c.Label()), q) {
			out = append(out, i)
		}
	}
	return out
}

// connView is what the card or row of a stored connection shows.
type connView struct {
	item  int    // index in dashboard.items
	key   string // see dashboard.connecting
	title string
	sub   string
	icon  func(gtx layout.Context, size unit.Dp) layout.Dimensions
	badge layout.Widget
	// off is set while it cannot be connected to: its device is missing.
	off bool
}

// connViews are the stored connections that match the search q: the SSH
// connections, then those to serial devices.
func (a *App) connViews(q string) []connView {
	var out []connView
	for _, i := range filterConns(a.cfg.Connections, q) {
		c := a.cfg.Connections[i]
		out = append(out, connView{
			item: i, key: c.Label(), title: connTitle(c), sub: c.User,
			icon:  func(gtx layout.Context, size unit.Dp) layout.Dimensions { return osTile(gtx, c.OS, size) },
			badge: func(gtx layout.Context) layout.Dimensions { return authBadge(gtx, c) },
		})
	}
	serial := a.serialConns()
	for _, i := range filterSerial(serial, q) {
		out = append(out, a.serialView(len(a.cfg.Connections)+i, serial[i]))
	}
	return out
}

// gridColumns is how many cards of at least minW fit into width with gap
// between them; at least one.
func gridColumns(width, minW, gap int) int {
	return max(1, (width+gap)/(minW+gap))
}

// canToggle reports whether the window is wide enough to offer the cards.
func canToggle(gtx layout.Context) bool {
	return !mobile && gtx.Constraints.Max.X >= gtx.Dp(listBreakpoint)
}

// listMode reports whether the dashboard shows the list: on phones and
// narrow windows, or when chosen.
func (a *App) listMode(gtx layout.Context) bool {
	return !canToggle(gtx) || a.cfg.View == config.ViewList
}

// setView switches between cards and list and stores the choice, which
// syncs to the other devices.
func (a *App) setView(v string) {
	cur := a.cfg.View
	if cur == "" {
		cur = config.ViewCards
	}
	if v == cur {
		return
	}
	a.cfg.View = v
	if err := a.saveConfig(); err != nil && !errors.Is(err, errNoConfig) {
		a.showError("Cannot save the config file: " + err.Error())
	}
}

// handleDashboard processes the dashboard's input.
func (a *App) handleDashboard(gtx layout.Context) {
	d := &a.dash
	d.init()
	ssh, serial := a.cfg.Connections, a.serialConns()
	n := len(ssh) + len(serial)
	for len(d.items) < n {
		d.items = append(d.items, connItem{})
	}
	d.items = d.items[:n]
	for i := range d.items {
		it := &d.items[i]
		trash, edit := it.trash.Clicked(gtx), it.edit.Clicked(gtx)
		play := it.play.Clicked(gtx)
		card := it.card.Clicked(gtx)
		if i >= len(ssh) {
			c := serial[i-len(ssh)]
			switch {
			case trash:
				a.askDeleteSerial(c)
			case edit:
				a.openSerialEditor(c)
			case (play || card) && a.serialPresent(c.Device):
				a.connectSerial(c)
			}
			continue
		}
		c := ssh[i]
		switch {
		case trash:
			a.askDelete(c)
		case edit:
			a.openEditor(editChange, c, "")
		case play || card:
			a.connectTo(c)
		}
	}
	if d.add.Clicked(gtx) || d.addTile.Clicked(gtx) {
		a.openEditor(editAdd, config.Connection{}, "")
	}
	if d.viewCards.Clicked(gtx) {
		a.setView(config.ViewCards)
	}
	if d.viewList.Clicked(gtx) {
		a.setView(config.ViewList)
	}
	if d.clearSearch.Clicked(gtx) {
		d.search.SetText("")
		gtx.Execute(keyFocus(&d.search))
	}
}

// layoutDashboard draws the header and the cards or the list.
func (a *App) layoutDashboard(gtx layout.Context) layout.Dimensions {
	a.handleDashboard(gtx)
	d := &a.dash
	list := a.listMode(gtx)
	pad := unit.Dp(28)
	if !canToggle(gtx) {
		pad = 16
	}
	views := a.connViews(d.search.Text())
	gtx.Constraints.Min = gtx.Constraints.Max
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: pad, Left: pad, Right: pad, Bottom: 18}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return a.dashHeader(gtx, list, len(views))
			})
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = gtx.Constraints.Max
			if list {
				return a.layoutConnList(gtx, views, pad)
			}
			return a.layoutCardGrid(gtx, views, pad)
		}),
	)
}

// dashHeader is the title, the search field, the view switch, the add
// button (list only) and the gear. Narrow windows put the search field in
// a row of its own.
func (a *App) dashHeader(gtx layout.Context, list bool, shown int) layout.Dimensions {
	d := &a.dash
	th := a.th
	wide := canToggle(gtx)
	title := func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				l := label(th, 26, colText, "Connections")
				l.Font.Weight = font.Bold
				return l.Layout(gtx)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return label(th, 13, colMuted, a.dashSubtitle(shown)).Layout(gtx)
			}),
		)
	}
	buttons := func(gtx layout.Context) layout.Dimensions {
		var children []layout.FlexChild
		if wide {
			children = append(children, layout.Rigid(a.viewSwitch), hspace(8))
		}
		if list {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return headerButton(gtx, &d.add, plusIcon)
			}), hspace(4))
		}
		// Settings need the config file to be kept in.
		if a.store != nil {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return headerButton(gtx, &a.settings.gear, gearIcon)
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
	}
	search := func(gtx layout.Context) layout.Dimensions { return a.searchField(gtx) }
	if !wide {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, title),
					layout.Rigid(buttons),
				)
			}),
			vspace(14),
			layout.Rigid(search),
		)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, title),
		hspace(16),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			w := min(gtx.Dp(320), gtx.Constraints.Max.X/2)
			gtx.Constraints.Min.X, gtx.Constraints.Max.X = w, w
			return search(gtx)
		}),
		hspace(12),
		layout.Rigid(buttons),
	)
}

// dashSubtitle is the line under the title.
func (a *App) dashSubtitle(shown int) string {
	n := len(a.cfg.Connections) + len(a.serialConns())
	switch {
	case n == 0:
		return "No stored connections yet: add your first server."
	case strings.TrimSpace(a.dash.search.Text()) != "":
		if shown == 0 {
			return "No connection matches the search."
		}
		return strconv.Itoa(shown) + " of " + strconv.Itoa(n) + " shown"
	case n == 1:
		return "1 stored connection"
	}
	return strconv.Itoa(n) + " stored connections"
}

// searchField filters the cards.
func (a *App) searchField(gtx layout.Context) layout.Dimensions {
	d := &a.dash
	th := a.th
	border := colBorder
	if gtx.Focused(&d.search) {
		border = colAccent
	}
	return fieldBox(gtx, colSurface2, border, 6, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return icon(gtx.Dp(15), func(gtx layout.Context, s int) { searchIcon(gtx, s, colMuted) })(gtx)
			}),
			hspace(8),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				e := material.Editor(th, &d.search, "Search connections")
				e.Color = colText
				e.HintColor = withAlpha(colMuted, 0x90)
				e.SelectionColor = withAlpha(colAccent, 0x60)
				e.TextSize = 14
				return e.Layout(gtx)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if d.search.Len() == 0 {
					// Keep the height of the button, so the field does not jump.
					return layout.Dimensions{Size: image.Pt(0, gtx.Dp(26))}
				}
				return iconButton(gtx, &d.clearSearch, closeIcon)
			}),
		)
	})
}

// viewSwitch is the segmented control for cards and list.
func (a *App) viewSwitch(gtx layout.Context) layout.Dimensions {
	d := &a.dash
	list := a.cfg.View == config.ViewList
	seg := func(c *widget.Clickable, active bool, draw func(gtx layout.Context, s int, c color.NRGBA)) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				sz := image.Pt(gtx.Dp(34), gtx.Dp(30))
				fg := colMuted
				switch {
				case active:
					fillRRect(gtx, sz, 7, colSurface3)
					fg = colAccent
				case c.Hovered():
					fg = colText
				}
				s := gtx.Dp(16)
				off := op.Offset(image.Pt((sz.X-s)/2, (sz.Y-s)/2)).Push(gtx.Ops)
				draw(gtx, s, fg)
				off.Pop()
				return layout.Dimensions{Size: sz}
			})
		}
	}
	return surface(gtx, colSurface2, colBorder, 10, layout.UniformInset(3), func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{}.Layout(gtx,
			layout.Rigid(seg(&d.viewCards, !list, gridIcon)),
			hspace(2),
			layout.Rigid(seg(&d.viewList, list, listIcon)),
		)
	})
}

// headerButton is a framed icon button of the header.
func headerButton(gtx layout.Context, c *widget.Clickable, draw func(gtx layout.Context, s int, c color.NRGBA)) layout.Dimensions {
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		pointer.CursorPointer.Add(gtx.Ops)
		sz := image.Pt(gtx.Dp(38), gtx.Dp(38))
		bg, fg := colSurface2, colMuted
		if c.Hovered() {
			bg, fg = colSurface3, colText
		}
		fillRRect(gtx, sz, 10, bg)
		strokeRRect(gtx, sz, 10, 1, colBorder)
		s := gtx.Dp(18)
		off := op.Offset(image.Pt((sz.X-s)/2, (sz.Y-s)/2)).Push(gtx.Ops)
		draw(gtx, s, fg)
		off.Pop()
		return layout.Dimensions{Size: sz}
	})
}

// layoutCardGrid draws the cards in as many columns as fit, then the add
// card.
func (a *App) layoutCardGrid(gtx layout.Context, views []connView, pad unit.Dp) layout.Dimensions {
	d := &a.dash
	gap := gtx.Dp(gridGap)
	width := gtx.Constraints.Max.X - 2*gtx.Dp(pad)
	cols := gridColumns(width, gtx.Dp(cardMinWidth), gap)
	cardW := max(1, (width-(cols-1)*gap)/cols)
	cardH := gtx.Dp(cardHeight)
	count := len(views) + 1 // the add card
	rows := (count + cols - 1) / cols
	return d.list.Layout(gtx, rows, func(gtx layout.Context, row int) layout.Dimensions {
		bottom := gridGap
		if row == rows-1 {
			bottom = pad
		}
		return layout.Inset{Left: pad, Right: pad, Bottom: bottom}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			children := make([]layout.FlexChild, 0, 2*cols)
			for col := range cols {
				k := row*cols + col
				if k >= count {
					break
				}
				if col > 0 {
					children = append(children, hspace(gridGap))
				}
				children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints = layout.Exact(image.Pt(cardW, cardH))
					if k == len(views) {
						return a.layoutAddCard(gtx)
					}
					return a.layoutConnCard(gtx, &d.items[views[k].item], views[k])
				}))
			}
			return layout.Flex{}.Layout(gtx, children...)
		})
	})
}

// layoutConnList draws one row per connection, then the add row.
func (a *App) layoutConnList(gtx layout.Context, views []connView, pad unit.Dp) layout.Dimensions {
	d := &a.dash
	count := len(views) + 1
	return d.list.Layout(gtx, count, func(gtx layout.Context, k int) layout.Dimensions {
		bottom := rowGap
		if k == count-1 {
			bottom = pad
		}
		return layout.Inset{Left: pad, Right: pad, Bottom: bottom}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints = layout.Exact(image.Pt(gtx.Constraints.Max.X, gtx.Dp(rowHeight)))
			if k == len(views) {
				return a.layoutAddRow(gtx)
			}
			return a.layoutConnRow(gtx, &d.items[views[k].item], views[k])
		})
	})
}

// tileKind is how a card or row looks and whether it can be clicked.
type tileKind int

const (
	tileNormal tileKind = iota
	tileDashed          // adds a connection
	tileOff             // not clickable; the buttons in it still are
)

func tileStyle(off bool) tileKind {
	if off {
		return tileOff
	}
	return tileNormal
}

// tile draws the background of a card or row: the click area of body,
// under content. The hover is seen through the buttons in content.
func tile(gtx layout.Context, body *widget.Clickable, hover *gesture.Hover, radius unit.Dp, kind tileKind, content layout.Widget) layout.Dimensions {
	sz := gtx.Constraints.Min
	hovered := hover.Update(gtx.Source)
	bgtx := gtx
	if kind == tileOff {
		bgtx = gtx.Disabled()
	}
	body.Layout(bgtx, func(gtx layout.Context) layout.Dimensions {
		if kind != tileOff {
			pointer.CursorPointer.Add(gtx.Ops)
		}
		focused := gtx.Focused(body)
		switch kind {
		case tileOff:
			fillRRect(gtx, sz, radius, withAlpha(colSurface, 0x80))
			strokeRRect(gtx, sz, radius, 1, colBorder)
		case tileDashed:
			bg, border := color.NRGBA{}, colBorder
			if hovered || focused {
				bg, border = withAlpha(colAccent, 0x10), colAccent
			}
			fillRRect(gtx, sz, radius, bg)
			dashedRRect(gtx, sz, radius, 1.5, border)
		default:
			bg, border := colSurface, colBorder
			if hovered {
				bg, border = colSurface2, withAlpha(colAccent, 0x70)
			}
			if focused {
				border = colAccent
			}
			fillRRect(gtx, sz, radius, bg)
			strokeRRect(gtx, sz, radius, 1, border)
		}
		return layout.Dimensions{Size: sz}
	})
	cgtx := gtx
	cgtx.Constraints = layout.Exact(sz)
	content(cgtx)
	// Watch the hover over the whole tile, buttons included.
	area := clip.Rect{Max: sz}.Push(gtx.Ops)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	hover.Add(gtx.Ops)
	pass.Pop()
	area.Pop()
	return layout.Dimensions{Size: sz}
}

// layoutConnCard draws the card of the stored connection v.
func (a *App) layoutConnCard(gtx layout.Context, it *connItem, v connView) layout.Dimensions {
	th := a.th
	return tile(gtx, &it.card, &it.hover, cardRadius, tileStyle(v.off), func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(16).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = gtx.Constraints.Max
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Start}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions { return v.icon(gtx, 40) }),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return layout.Dimensions{Size: image.Pt(gtx.Constraints.Min.X, 0)}
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return actionButton(gtx, &it.trash, trashIcon, true)
						}),
						hspace(2),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return actionButton(gtx, &it.edit, pencilIcon, false)
						}),
					)
				}),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.Dimensions{Size: image.Pt(0, gtx.Constraints.Min.Y)}
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.End}.Layout(gtx,
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return connText(gtx, th, v, 17)
						}),
						hspace(12),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return a.playButton(gtx, &it.play, v, 44)
						}),
					)
				}),
			)
		})
	})
}

// layoutConnRow draws the list row of the stored connection v.
func (a *App) layoutConnRow(gtx layout.Context, it *connItem, v connView) layout.Dimensions {
	th := a.th
	return tile(gtx, &it.card, &it.hover, 12, tileStyle(v.off), func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = gtx.Constraints.Max
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return v.icon(gtx, 38) }),
				hspace(12),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.Y = 0 // centered in the row
					return connText(gtx, th, v, 15)
				}),
				hspace(8),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return actionButton(gtx, &it.trash, trashIcon, true)
				}),
				hspace(2),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return actionButton(gtx, &it.edit, pencilIcon, false)
				}),
				hspace(10),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return a.playButton(gtx, &it.play, v, 38)
				}),
			)
		})
	})
}

// layoutAddCard is the dashed card with the large plus.
func (a *App) layoutAddCard(gtx layout.Context) layout.Dimensions {
	d := &a.dash
	th := a.th
	return tile(gtx, &d.addTile, &d.addHover, cardRadius, tileDashed, func(gtx layout.Context) layout.Dimensions {
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					s := gtx.Dp(52)
					paint.FillShape(gtx.Ops, withAlpha(colAccent, 0x22), clip.Ellipse(image.Rectangle{Max: image.Pt(s, s)}).Op(gtx.Ops))
					is := gtx.Dp(28)
					off := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
					plusIcon(gtx, is, colAccent)
					off.Pop()
					return layout.Dimensions{Size: image.Pt(s, s)}
				}),
				vspace(10),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := label(th, 14, colMuted, "New connection")
					l.Font.Weight = font.Medium
					return l.Layout(gtx)
				}),
			)
		})
	})
}

// layoutAddRow is the dashed row that adds a connection.
func (a *App) layoutAddRow(gtx layout.Context) layout.Dimensions {
	d := &a.dash
	th := a.th
	return tile(gtx, &d.addTile, &d.addHover, 12, tileDashed, func(gtx layout.Context) layout.Dimensions {
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return icon(gtx.Dp(18), func(gtx layout.Context, s int) { plusIcon(gtx, s, colAccent) })(gtx)
				}),
				hspace(8),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := label(th, 14, colMuted, "New connection")
					l.Font.Weight = font.Medium
					return l.Layout(gtx)
				}),
			)
		})
	})
}

// osTile is the server's OS icon on a rounded square of size dp; without a
// known OS a terminal prompt sign.
func osTile(gtx layout.Context, vendor string, size unit.Dp) layout.Dimensions {
	return iconTile(gtx, size, func(gtx layout.Context, s int) {
		if osicon.Has(vendor) {
			osicon.Draw(gtx, vendor, s, colText)
		} else {
			promptIcon(gtx, s, colMuted)
		}
	})
}

// iconTile draws an icon on a rounded square of size dp.
func iconTile(gtx layout.Context, size unit.Dp, draw func(gtx layout.Context, s int)) layout.Dimensions {
	s := gtx.Dp(size)
	sz := image.Pt(s, s)
	fillRRect(gtx, sz, 10, colSurface2)
	strokeRRect(gtx, sz, 10, 1, colBorder)
	is := s * 11 / 20
	off := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
	draw(gtx, is)
	off.Pop()
	return layout.Dimensions{Size: sz}
}

// promptIcon is a shell prompt, "›_".
func promptIcon(gtx layout.Context, s int, c color.NRGBA) {
	f := float32(s)
	strokePath(gtx, iconStroke(gtx)*1.2, c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.14, f*0.26))
		p.LineTo(f32.Pt(f*0.42, f*0.5))
		p.LineTo(f32.Pt(f*0.14, f*0.74))
		p.MoveTo(f32.Pt(f*0.5, f*0.78))
		p.LineTo(f32.Pt(f*0.86, f*0.78))
	})
}

// connText is the name of v over its user or line settings, with the badge.
func connText(gtx layout.Context, th *material.Theme, v connView, size unit.Sp) layout.Dimensions {
	fg := colText
	if v.off {
		fg = colMuted
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			l := label(th, size, fg, v.title)
			l.Font.Weight = font.SemiBold
			l.MaxLines = 1
			l.Truncator = "…"
			return l.Layout(gtx)
		}),
		vspace(3),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(v.badge),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					l := label(th, 13, colMuted, v.sub)
					l.MaxLines = 1
					l.Truncator = "…"
					return l.Layout(gtx)
				}),
			)
		}),
	)
}

// authBadge shows how c logs in: a key, a padlock for a password, or
// nothing when no login is stored.
func authBadge(gtx layout.Context, c config.Connection) layout.Dimensions {
	var draw func(gtx layout.Context, s int, c color.NRGBA)
	switch {
	case c.PrivateKey != "":
		draw = keyIcon
	case c.Password != "":
		draw = lockIcon
	default:
		return layout.Dimensions{}
	}
	s := gtx.Dp(13)
	draw(gtx, s, colAccent)
	return layout.Dimensions{Size: image.Pt(s+gtx.Dp(6), s)}
}

// actionButton is a small icon button on a card; danger turns it red on
// hover.
func actionButton(gtx layout.Context, c *widget.Clickable, draw func(gtx layout.Context, s int, col color.NRGBA), danger bool) layout.Dimensions {
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		pointer.CursorPointer.Add(gtx.Ops)
		box := unit.Dp(30)
		if mobile {
			box = 38
		}
		sz := image.Pt(gtx.Dp(box), gtx.Dp(box))
		fg := colMuted
		if c.Hovered() {
			bg := colSurface3
			fg = colText
			if danger {
				bg, fg = colDangerBg, colDanger
			}
			fillRRect(gtx, sz, 8, bg)
		}
		s := gtx.Dp(15)
		off := op.Offset(image.Pt((sz.X-s)/2, (sz.Y-s)/2)).Push(gtx.Ops)
		draw(gtx, s, fg)
		off.Pop()
		return layout.Dimensions{Size: sz}
	})
}

// playButton is the round connect button of v, a spinner while it
// connects.
func (a *App) playButton(gtx layout.Context, c *widget.Clickable, v connView, size unit.Dp) layout.Dimensions {
	s := gtx.Dp(size)
	sz := image.Pt(s, s)
	if a.connecting && a.dash.connecting == v.key {
		paint.FillShape(gtx.Ops, withAlpha(colAccent, 0x22), clip.Ellipse(image.Rectangle{Max: sz}).Op(gtx.Ops))
		is := s * 11 / 20
		off := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
		spinner(gtx, is, colAccent)
		off.Pop()
		return layout.Dimensions{Size: sz}
	}
	if a.connecting || v.off {
		gtx = gtx.Disabled()
	}
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		bg, fg := colAccent, colOnAccent
		switch {
		case !gtx.Enabled():
			bg, fg = colSurface3, colMuted
		case c.Hovered():
			bg = colAccentHi
		}
		if gtx.Enabled() {
			pointer.CursorPointer.Add(gtx.Ops)
		}
		paint.FillShape(gtx.Ops, bg, clip.Ellipse(image.Rectangle{Max: sz}).Op(gtx.Ops))
		is := s * 9 / 20
		// The triangle's weight sits left of its box: nudge it right.
		off := op.Offset(image.Pt((s-is)/2+s/40, (s-is)/2)).Push(gtx.Ops)
		playIcon(gtx, is, fg)
		off.Pop()
		return layout.Dimensions{Size: sz}
	})
}
