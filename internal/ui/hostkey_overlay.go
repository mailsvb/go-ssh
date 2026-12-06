package ui

import (
	"fmt"
	"image"
	"image/color"
	"io"
	"strings"

	"gioui.org/font"
	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"go-ssh/internal/hostkey"
	"go-ssh/internal/sshclient"
)

var (
	iconShield, _  = widget.NewIcon(icons.ActionVerifiedUser)
	iconWarning, _ = widget.NewIcon(icons.AlertWarning)
)

// hostKeyOverlay asks the user to trust a host key.
type hostKeyOverlay struct {
	req    sshclient.HostKeyRequest
	reply  chan<- bool
	pinned *hostkey.Info // decoded pinned key, for mismatch display
	accept widget.Clickable
	reject widget.Clickable
	copyFP widget.Clickable
	block  widget.Clickable
	copied bool
	done   bool
	// shown is set after the first frame; scroll moves the card on short
	// screens.
	shown  bool
	scroll layout.List
}

func newHostKeyOverlay(req sshclient.HostKeyRequest, reply chan<- bool) *hostKeyOverlay {
	o := &hostKeyOverlay{req: req, reply: reply}
	if req.Pinned != nil {
		if inf, err := hostkey.DescribeAuthorized(req.Pinned.Key); err == nil {
			o.pinned = &inf
		}
	}
	return o
}

// answer sends the decision once.
func (o *hostKeyOverlay) answer(ok bool) {
	if o.done {
		return
	}
	o.done = true
	o.reply <- ok
}

// layout draws the overlay. It returns true once the user decided.
func (o *hostKeyOverlay) layout(gtx layout.Context, th *material.Theme) bool {
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			o.answer(false)
		}
	}
	if o.accept.Clicked(gtx) {
		o.answer(true)
	}
	if o.reject.Clicked(gtx) {
		o.answer(false)
	}
	if o.copyFP.Clicked(gtx) {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(o.req.Info.SHA256))})
		o.copied = true
	}
	if o.done {
		return true
	}
	if mobile && !o.shown {
		// The keyboard of the form below would hide the buttons.
		hideKeyboard(gtx)
	}
	o.shown = true

	// Scrim that swallows clicks to the UI below.
	paint.FillShape(gtx.Ops, colScrim, clip.Rect{Max: gtx.Constraints.Max}.Op())
	o.block.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: gtx.Constraints.Max}
	})

	centerOrScroll(gtx, &o.scroll, func(gtx layout.Context) layout.Dimensions {
		width := min(gtx.Dp(640), gtx.Constraints.Max.X-gtx.Dp(32))
		gtx.Constraints = layout.Exact(image.Pt(width, 0))
		gtx.Constraints.Max.Y = 1 << 20
		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(28).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return o.content(gtx, th)
		})
		call := m.Stop()
		shadow(gtx, dims.Size, 20)
		fillRRect(gtx, dims.Size, 20, colSurface)
		border := colBorder
		if o.req.Mismatch {
			border = withAlpha(colDanger, 0xa0)
		}
		strokeRRect(gtx, dims.Size, 20, 1, border)
		call.Add(gtx.Ops)
		return dims
	})
	return false
}

func (o *hostKeyOverlay) content(gtx layout.Context, th *material.Theme) layout.Dimensions {
	inf := o.req.Info
	narrow := gtx.Constraints.Max.X < gtx.Dp(480)
	accent := colAccent
	icon := iconShield
	title := "Verify host identity"
	sub := fmt.Sprintf("This is the first connection to %s. Make sure the fingerprint below matches the server's host key before you trust it.", o.req.Address)
	if o.req.Mismatch {
		accent = colDanger
		icon = iconWarning
		title = "Host key has changed!"
		sub = fmt.Sprintf("The key presented by %s does not match the pinned key. This can mean the server was reinstalled — or that someone is intercepting the connection.", o.req.Address)
	}

	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return badgeIcon(gtx, icon, accent)
				}),
				hspace(16),
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							l := label(th, 22, colText, title)
							l.Font.Weight = font.Bold
							return l.Layout(gtx)
						}),
						vspace(2),
						layout.Rigid(monoLabel(th, 14, colMuted, o.req.Address).Layout),
					)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return chip(gtx, th, fmt.Sprintf("%s · %d bit", inf.Label, inf.Bits), accent)
				}),
			)
		}),
		vspace(16),
		layout.Rigid(label(th, 14, colMuted, sub).Layout),
		vspace(22),
	}

	if o.req.Mismatch && o.pinned != nil {
		children = append(children,
			layout.Rigid(fieldLabel(th, "Pinned key (expected)")),
			vspace(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return fingerprintGrid(gtx, th, o.pinned.Groups(4), colMuted)
			}),
			vspace(18),
			layout.Rigid(fieldLabel(th, "Presented key (received)")),
			vspace(8),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return fingerprintGrid(gtx, th, inf.Groups(4), colDanger)
			}),
			vspace(22),
		)
	} else {
		details := func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(fieldLabel(th, "SHA256 fingerprint")),
				vspace(8),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return fingerprintGrid(gtx, th, inf.Groups(4), colAccentHi)
				}),
				vspace(14),
				layout.Rigid(fieldLabel(th, "MD5 (legacy)")),
				vspace(6),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := monoLabel(th, 12, colMuted, strings.TrimPrefix(inf.MD5, "MD5:"))
					return l.Layout(gtx)
				}),
				vspace(14),
				layout.Rigid(fieldLabel(th, "Check on the server with")),
				vspace(6),
				layout.Rigid(monoLabel(th, 12, colMuted, "ssh-keygen -lf /etc/ssh/ssh_host_"+keyFileHint(inf.Type)+"_key.pub").Layout),
			)
		}
		art := func(gtx layout.Context) layout.Dimensions {
			return surface(gtx, colBg, colBorder, 12, layout.UniformInset(12), func(gtx layout.Context) layout.Dimensions {
				return randomArt(gtx, th, inf.RandomArt)
			})
		}
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if narrow {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(details), vspace(18), layout.Rigid(art))
			}
			return layout.Flex{}.Layout(gtx,
				layout.Flexed(1, details), hspace(20), layout.Rigid(art))
		}), vspace(26))
	}

	children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		copyTxt := "Copy fingerprint"
		if o.copied {
			copyTxt = "Copied ✓"
		}
		acceptTxt, acceptKind := "Trust & connect", btnPrimary
		rejectTxt, rejectKind := "Reject", btnGhost
		if o.req.Mismatch {
			acceptTxt, acceptKind = "Replace pinned key", btnDanger
			rejectTxt, rejectKind = "Abort", btnPrimary
		}
		copyBtn := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return button(gtx, th, &o.copyFP, btnGhost, copyTxt)
		})
		answers := []layout.FlexChild{
			layout.Flexed(1, layout.Spacer{}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &o.reject, rejectKind, rejectTxt)
			}),
			hspace(10),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return button(gtx, th, &o.accept, acceptKind, acceptTxt)
			}),
		}
		if narrow { // the answers on a row of their own, copy below
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx, answers...)
				}),
				vspace(10),
				copyBtn,
			)
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, append([]layout.FlexChild{copyBtn}, answers...)...)
	}))

	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func keyFileHint(t string) string {
	switch {
	case strings.Contains(t, "ed25519"):
		return "ed25519"
	case strings.HasPrefix(t, "ecdsa"):
		return "ecdsa"
	case t == "ssh-rsa":
		return "rsa"
	}
	return "*"
}

// fingerprintGrid lays out fingerprint chunks as monospace chips, six per row.
func fingerprintGrid(gtx layout.Context, th *material.Theme, groups []string, c color.NRGBA) layout.Dimensions {
	cell := func(gtx layout.Context, g string) layout.Dimensions {
		return surface(gtx, colSurface2, colBorder, 7, layout.Inset{Top: 6, Bottom: 6, Left: 8, Right: 8},
			func(gtx layout.Context) layout.Dimensions {
				l := monoLabel(th, 16, c, fmt.Sprintf("%-4s", g))
				l.Font = monoFontBold
				return l.Layout(gtx)
			})
	}
	if len(groups) == 0 {
		return layout.Dimensions{}
	}
	// Up to 6 groups a row, fewer when the width is short (phones), with
	// the rows filled evenly.
	m := op.Record(gtx.Ops)
	mgtx := gtx
	mgtx.Constraints.Min = image.Point{}
	cw := cell(mgtx, groups[0]).Size.X
	m.Stop()
	gap := gtx.Dp(6)
	perRow := 6
	if cw > 0 {
		perRow = min(perRow, max(1, (gtx.Constraints.Max.X+gap)/(cw+gap)))
	}
	nRows := (len(groups) + perRow - 1) / perRow
	perRow = (len(groups) + nRows - 1) / nRows

	var rows []layout.FlexChild
	for start := 0; start < len(groups); start += perRow {
		end := min(start+perRow, len(groups))
		row := groups[start:end]
		if start > 0 {
			rows = append(rows, vspace(6))
		}
		rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			var cells []layout.FlexChild
			for i, g := range row {
				if i > 0 {
					cells = append(cells, hspace(6))
				}
				cells = append(cells, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return cell(gtx, g)
				}))
			}
			return layout.Flex{}.Layout(gtx, cells...)
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

func randomArt(gtx layout.Context, th *material.Theme, lines []string) layout.Dimensions {
	var children []layout.FlexChild
	for i, ln := range lines {
		c := colAccent
		if i == 0 || i == len(lines)-1 {
			c = colMuted
		}
		children = append(children, layout.Rigid(monoLabel(th, 13, c, ln).Layout))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func badgeIcon(gtx layout.Context, ic *widget.Icon, c color.NRGBA) layout.Dimensions {
	sz := gtx.Dp(48)
	paint.FillShape(gtx.Ops, withAlpha(c, 0x26), clip.Ellipse{Max: image.Pt(sz, sz)}.Op(gtx.Ops))
	isz := gtx.Dp(26)
	off := op.Offset(image.Pt((sz-isz)/2, (sz-isz)/2)).Push(gtx.Ops)
	igtx := gtx
	igtx.Constraints = layout.Exact(image.Pt(isz, isz))
	ic.Layout(igtx, c)
	off.Pop()
	return layout.Dimensions{Size: image.Pt(sz, sz)}
}

func chip(gtx layout.Context, th *material.Theme, txt string, c color.NRGBA) layout.Dimensions {
	return surface(gtx, withAlpha(c, 0x22), withAlpha(c, 0x60), 999, layout.Inset{Top: 5, Bottom: 5, Left: 10, Right: 10},
		func(gtx layout.Context) layout.Dimensions {
			l := label(th, 12, c, txt)
			l.Font.Weight = font.SemiBold
			return l.Layout(gtx)
		})
}
