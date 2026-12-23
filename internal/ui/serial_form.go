package ui

import (
	"errors"
	"image"
	"slices"
	"strconv"
	"strings"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/config"
	"go-ssh/internal/serial"
)

// The choices the serial form offers. Any other baud rate can be typed.
var (
	baudRates     = []int{9600, 19200, 38400, 57600, 115200, 230400, 460800, 921600}
	baudRatesFew  = []int{9600, 57600, 115200, 921600} // on narrow windows
	dataBits      = []int{7, 8}
	parities      = []string{serial.ParityNone, serial.ParityEven, serial.ParityOdd}
	parityNames   = []string{"None", "Even", "Odd"}
	stopBits      = []int{1, 2}
	narrowEditorW = unit.Dp(400)
)

// serialForm holds the fields of the connection editor for a serial device.
// The zero value is an empty form.
type serialForm struct {
	// device is the ID of the chosen device, product its name.
	device, product string
	// orig is the device of the edited connection, origName its name.
	orig, origName string

	baud, alias  widget.Editor
	dataBits     int
	parity       string
	stopBits     int
	rows         []widget.Clickable // of the devices
	baudBtns     [8]widget.Clickable
	dataBitsBtns [2]widget.Clickable
	parityBtns   [3]widget.Clickable
	stopBitsBtns [2]widget.Clickable
	initDone     bool
}

func (f *serialForm) init() {
	if f.initDone {
		return
	}
	f.initDone = true
	for _, e := range []*widget.Editor{&f.baud, &f.alias} {
		e.SingleLine, e.Submit = true, true
	}
	f.baud.Filter = "0123456789"
	f.baud.MaxLen = 8
	f.alias.MaxLen = 64
	f.set(serial.Defaults)
}

func (f *serialForm) set(s serial.Settings) {
	f.baud.SetText(strconv.Itoa(s.Baud))
	f.dataBits, f.parity, f.stopBits = s.DataBits, s.Parity, s.StopBits
}

// entry returns the connection the form describes.
func (f *serialForm) entry() (config.SerialConnection, error) {
	f.init()
	c := config.SerialConnection{Alias: strings.TrimSpace(f.alias.Text()), Device: f.device, Product: f.product,
		DataBits: f.dataBits, Parity: f.parity, StopBits: f.stopBits}
	c.Baud, _ = strconv.Atoi(f.baud.Text())
	if c.Device == "" {
		return c, errors.New("Connect a serial device and choose it.")
	}
	if err := serialSettings(c).Check(); err != nil {
		return c, errors.New(sentence(err.Error()))
	}
	return c, nil
}

// openSerialEditor shows the editor with the stored connection c.
func (a *App) openSerialEditor(c config.SerialConnection) {
	if a.edit.saving {
		return
	}
	a.openEditor(editAdd, config.Connection{}, "")
	a.form.focus = nil
	e := &a.edit
	e.mode, e.onSerial = editChange, true
	f := &e.serial
	f.init()
	f.orig, f.origName = c.Device, c.Name()
	f.device, f.product = c.Device, c.Product
	f.alias.SetText(c.Alias)
	f.set(serialSettings(c))
}

// serialRow is a device to choose in the form.
type serialRow struct {
	id, name, detail string
	stored, missing  bool
}

// serialRows are the connected devices, and the chosen one if it is not
// connected.
func (a *App) serialRows() []serialRow {
	f := &a.edit.serial
	var rows []serialRow
	for _, d := range a.serial.devices {
		rows = append(rows, serialRow{id: d.ID, name: d.Name, detail: d.Detail,
			stored: d.ID != f.orig && a.cfg.SerialIndex(d.ID) >= 0})
	}
	if f.device != "" && !a.serialPresent(f.device) {
		name := f.product
		if name == "" {
			name = f.device
		}
		rows = append(rows, serialRow{id: f.device, name: name, detail: "Not connected", missing: true})
	}
	return rows
}

// handleSerialForm processes the input of the editor's serial form.
func (a *App) handleSerialForm(gtx layout.Context) {
	e, f := &a.edit, &a.edit.serial
	f.init()
	submit := false
	for _, ed := range []*widget.Editor{&f.baud, &f.alias} {
		for {
			ev, ok := ed.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok {
				submit = true
			}
		}
	}

	rows := a.serialRows()
	if len(f.rows) < len(rows) {
		f.rows = make([]widget.Clickable, len(rows))
	}
	for i, r := range rows {
		// The first device that is not stored yet is most likely the one to
		// add.
		if f.rows[i].Clicked(gtx) || (f.device == "" && !r.stored) {
			f.device, f.product = r.id, r.name
		}
	}
	for i := range f.baudBtns {
		if f.baudBtns[i].Clicked(gtx) {
			f.baud.SetText(strconv.Itoa(baudRates[i]))
		}
	}
	for i := range f.dataBitsBtns {
		if f.dataBitsBtns[i].Clicked(gtx) {
			f.dataBits = dataBits[i]
		}
	}
	for i := range f.parityBtns {
		if f.parityBtns[i].Clicked(gtx) {
			f.parity = parities[i]
		}
	}
	for i := range f.stopBitsBtns {
		if f.stopBitsBtns[i].Clicked(gtx) {
			f.stopBits = stopBits[i]
		}
	}

	if e.del.Clicked(gtx) {
		if i := a.cfg.SerialIndex(f.orig); i >= 0 {
			a.askDeleteSerial(a.cfg.Serial[i])
		}
	}
	ready := a.serialPresent(f.device) && !a.connecting
	switch {
	case e.saveConnect.Clicked(gtx) || (submit && ready):
		a.saveSerial(true)
	case e.save.Clicked(gtx) || submit:
		a.saveSerial(false)
	case e.once.Clicked(gtx):
		c, err := f.entry()
		if err != nil {
			e.err = err.Error()
			return
		}
		a.closeEditor()
		a.connectSerial(c)
	}
}

// saveSerial stores the connection in the serial form, and then connects to
// it if connect is set.
func (a *App) saveSerial(connect bool) {
	e, f := &a.edit, &a.edit.serial
	c, err := f.entry()
	if err != nil {
		e.err = err.Error()
		return
	}
	at := -1
	if e.mode == editChange {
		at = a.cfg.SerialIndex(f.orig)
	}
	if i := a.cfg.SerialIndex(c.Device); i >= 0 && i != at {
		e.err = "A connection for this device is already stored, as " + a.cfg.Serial[i].Name() + "."
		return
	}
	if at >= 0 {
		a.cfg.Serial[at] = c
	} else {
		a.cfg.Serial = append(a.cfg.Serial, c)
	}
	if err := a.saveConfig(); err != nil && !errors.Is(err, errNoConfig) {
		e.err = "Cannot save the config file: " + err.Error()
		return
	}
	a.closeEditor()
	if connect {
		a.connectSerial(c)
	}
}

// askDeleteSerial asks whether to delete the stored connection c.
func (a *App) askDeleteSerial(c config.SerialConnection) {
	a.delConf = deleteConfirm{open: true, serial: &c}
	a.w.Invalidate()
}

// deleteSerial deletes the stored connection c, and closes the editor if it
// shows c.
func (a *App) deleteSerial(c config.SerialConnection) {
	if a.edit.open && a.edit.onSerial && a.edit.serial.orig == c.Device {
		a.closeEditor()
	}
	i := a.cfg.SerialIndex(c.Device)
	if i < 0 {
		return
	}
	a.cfg.Serial = slices.Delete(a.cfg.Serial, i, i+1)
	if err := a.saveConfig(); err != nil && !errors.Is(err, errNoConfig) {
		a.showError("Cannot save the config file: " + err.Error())
	}
}

// serialView is what the card of the stored connection c shows; item is its
// index in dashboard.items.
func (a *App) serialView(item int, c config.SerialConnection) connView {
	v := connView{
		item: item, key: serialKey(c.Device), title: c.Name(), sub: serialSettings(c).String(),
		off:   !a.serialPresent(c.Device),
		badge: func(layout.Context) layout.Dimensions { return layout.Dimensions{} },
	}
	fg := colText
	if v.off {
		v.sub, fg = "Not connected", colMuted
	}
	v.icon = func(gtx layout.Context, size unit.Dp) layout.Dimensions {
		return iconTile(gtx, size, func(gtx layout.Context, s int) { serialIcon(gtx, s, fg) })
	}
	return v
}

// serialFields lays out the fields of the serial form.
func (a *App) serialFields(gtx layout.Context) layout.Dimensions {
	f := &a.edit.serial
	f.init()
	th := a.th
	narrow := gtx.Constraints.Max.X < gtx.Dp(narrowEditorW)

	rows := a.serialRows()
	devices := func(gtx layout.Context) layout.Dimensions {
		if len(rows) == 0 {
			return fieldBox(gtx, colSurface2, colBorder, 12,
				label(th, 13, colMuted, "No serial device found. Connect one, it shows up here.").Layout)
		}
		var children []layout.FlexChild
		for i, r := range rows {
			if i >= len(f.rows) {
				break // handled on the next frame
			}
			if i > 0 {
				children = append(children, vspace(6))
			}
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layoutSerialRow(gtx, th, &f.rows[i], r, r.id == f.device)
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	}

	rates := baudRates
	if narrow {
		rates = baudRatesFew
	}
	baudBtns := make([]*widget.Clickable, len(rates))
	baudNames := make([]string, len(rates))
	activeBaud := -1
	for i, r := range rates {
		baudBtns[i], baudNames[i] = &f.baudBtns[slices.Index(baudRates, r)], strconv.Itoa(r)
		if f.baud.Text() == baudNames[i] {
			activeBaud = i
		}
	}

	choice := func(title string, w layout.Widget) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(fieldLabel(th, title)), vspace(fieldLabelGap), layout.Rigid(w))
		}
	}
	data := choice("Data bits", func(gtx layout.Context) layout.Dimensions {
		return segmented(gtx, th, f.dataBitsBtns[:], []string{"7", "8"}, slices.Index(dataBits, f.dataBits))
	})
	parity := choice("Parity", func(gtx layout.Context) layout.Dimensions {
		return segmented(gtx, th, f.parityBtns[:], parityNames, slices.Index(parities, f.parity))
	})
	stop := choice("Stop bits", func(gtx layout.Context) layout.Dimensions {
		return segmented(gtx, th, f.stopBitsBtns[:], []string{"1", "2"}, slices.Index(stopBits, f.stopBits))
	})

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(fieldLabel(th, "Device")),
		vspace(fieldLabelGap),
		layout.Rigid(devices),
		vspace(fieldGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.baud, "Baud rate", "115200", true)
		}),
		vspace(6),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return segments(gtx, th, baudBtns, baudNames, activeBaud)
		}),
		vspace(fieldGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{}.Layout(gtx,
				layout.Flexed(2, data), hspace(10), layout.Flexed(4, parity), hspace(10), layout.Flexed(2, stop))
		}),
		vspace(fieldGap),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return field(gtx, th, &f.alias, "Name (optional)", "Shown instead of the device's name", false)
		}),
	)
}

// layoutSerialRow draws a device to choose.
func layoutSerialRow(gtx layout.Context, th *material.Theme, c *widget.Clickable, r serialRow, chosen bool) layout.Dimensions {
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		pointer.CursorPointer.Add(gtx.Ops)
		bg, border := colSurface2, colBorder
		if c.Hovered() {
			bg = colSurface3
		}
		if chosen {
			border = colAccent
		}
		fg, iconC := colText, colMuted
		if r.missing {
			fg = colMuted
		} else if chosen {
			iconC = colAccent
		}
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return surface(gtx, bg, border, 10, layout.Inset{Top: 8, Bottom: 8, Left: 12, Right: 12},
			func(gtx layout.Context) layout.Dimensions {
				line := func(size unit.Sp, col int, txt string) layout.Widget {
					l := label(th, size, fg, txt)
					if col == 1 {
						l.Color = colMuted
					}
					l.MaxLines, l.Truncator = 1, "…"
					return l.Layout
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(icon(gtx.Dp(18), func(gtx layout.Context, s int) { serialIcon(gtx, s, iconC) })),
					hspace(12),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(line(14, 0, r.name)),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								if r.detail == "" {
									return layout.Dimensions{}
								}
								return line(12, 1, r.detail)(gtx)
							}),
						)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if !r.stored {
							return layout.Dimensions{}
						}
						return layout.Inset{Left: 8}.Layout(gtx, line(12, 1, "stored"))
					}),
				)
			})
	})
}

// segmented is a control of equally wide segments across the full width,
// one of which is active (-1 for none).
func segmented(gtx layout.Context, th *material.Theme, btns []widget.Clickable, names []string, active int) layout.Dimensions {
	list := make([]*widget.Clickable, len(btns))
	for i := range btns {
		list[i] = &btns[i]
	}
	return segments(gtx, th, list, names, active)
}

func segments(gtx layout.Context, th *material.Theme, btns []*widget.Clickable, names []string, active int) layout.Dimensions {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return surface(gtx, colSurface2, colBorder, 10, layout.UniformInset(3), func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, len(btns))
		for i, c := range btns {
			children[i] = layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					sz := image.Pt(gtx.Constraints.Max.X, gtx.Dp(28))
					defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
					pointer.CursorPointer.Add(gtx.Ops)
					fg := colMuted
					switch {
					case i == active:
						fillRRect(gtx, sz, 7, colSurface3)
						fg = colAccent
					case c.Hovered() || gtx.Focused(c):
						fg = colText
					}
					gtx.Constraints = layout.Exact(sz)
					layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						l := label(th, 13, fg, names[i])
						l.Font.Weight = font.Medium
						l.MaxLines = 1
						return l.Layout(gtx)
					})
					return layout.Dimensions{Size: sz}
				})
			})
		}
		return layout.Flex{}.Layout(gtx, children...)
	})
}
