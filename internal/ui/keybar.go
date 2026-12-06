package ui

import (
	"image"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

const (
	keyBarH    = unit.Dp(40)
	keyBarKeyW = unit.Dp(44)
)

type barKeyKind uint8

const (
	barKeyName  barKeyKind = iota // a named key, translated like a hardware one
	barKeyText                    // literal text
	barKeyCtrl                    // latches Ctrl for the next key
	barKeyPaste                   // pastes the clipboard
)

type barKey struct {
	label string
	kind  barKeyKind
	name  key.Name
	text  string
	down  bool // pressed and not yet released or cancelled
}

// keyBar is the row of keys above the on-screen keyboard that phone
// keyboards lack. It never takes the keyboard focus, so the on-screen
// keyboard stays up while it is used.
type keyBar struct {
	keys []barKey
	list layout.List
	// ctrl is latched by the Ctrl key and applies to the next key or
	// character typed, on the bar or on the keyboard.
	ctrl bool
}

func newKeyBar() *keyBar {
	return &keyBar{
		list: layout.List{Axis: layout.Horizontal},
		keys: []barKey{
			{label: "Esc", kind: barKeyName, name: key.NameEscape},
			{label: "Tab", kind: barKeyName, name: key.NameTab},
			{label: "Ctrl", kind: barKeyCtrl},
			{label: "←", kind: barKeyName, name: key.NameLeftArrow},
			{label: "↑", kind: barKeyName, name: key.NameUpArrow},
			{label: "↓", kind: barKeyName, name: key.NameDownArrow},
			{label: "→", kind: barKeyName, name: key.NameRightArrow},
			{label: "|", kind: barKeyText, text: "|"},
			{label: "~", kind: barKeyText, text: "~"},
			{label: "/", kind: barKeyText, text: "/"},
			{label: "-", kind: barKeyText, text: "-"},
			{label: "PgUp", kind: barKeyName, name: key.NamePageUp},
			{label: "PgDn", kind: barKeyName, name: key.NamePageDown},
			{label: "Paste", kind: barKeyPaste},
		},
	}
}

// update returns the keys released over themselves since the last frame.
// A key fires on release, so that swiping the bar sideways (which cancels
// the press) does not type anything.
func (b *keyBar) update(gtx layout.Context) []*barKey {
	var fired []*barKey
	for i := range b.keys {
		k := &b.keys[i]
		for {
			ev, ok := gtx.Event(pointer.Filter{Target: k, Kinds: pointer.Press | pointer.Release | pointer.Cancel})
			if !ok {
				break
			}
			e, ok := ev.(pointer.Event)
			if !ok {
				continue
			}
			switch e.Kind {
			case pointer.Press:
				k.down = true
			case pointer.Release:
				if k.down {
					fired = append(fired, k)
				}
				k.down = false
			case pointer.Cancel:
				k.down = false
			}
		}
	}
	return fired
}

// ctrlBytes maps the first character of s to its control character, the way
// Ctrl+key does on a hardware keyboard, and leaves the rest of s as is.
func ctrlBytes(s string) []byte {
	if s == "" {
		return nil
	}
	c := s[0]
	switch {
	case c >= 'a' && c <= 'z':
		c -= 'a' - 1
	case c >= '@' && c <= '_': // @, A-Z, [ \ ] ^ _
		c -= '@'
	case c == ' ':
		c = 0
	case c == '?':
		c = 0x7f
	default:
		return []byte(s)
	}
	return append([]byte{c}, s[1:]...)
}

func (b *keyBar) layout(gtx layout.Context, th *material.Theme) layout.Dimensions {
	h := gtx.Dp(keyBarH)
	w := gtx.Constraints.Max.X
	paint.FillShape(gtx.Ops, colSurface, clip.Rect{Max: image.Pt(w, h)}.Op())
	paint.FillShape(gtx.Ops, colBorder, clip.Rect{Max: image.Pt(w, max(1, gtx.Dp(1)))}.Op())
	// Keys share the width when they fit and scroll sideways when not.
	kw := max(gtx.Dp(keyBarKeyW), w/len(b.keys))
	gtx.Constraints = layout.Exact(image.Pt(w, h))
	b.list.Layout(gtx, len(b.keys), func(gtx layout.Context, i int) layout.Dimensions {
		k := &b.keys[i]
		sz := image.Pt(kw, h)
		pad := gtx.Dp(3)
		bg := colSurface2
		fg := colText
		switch {
		case k.down:
			bg = colSurface3
		case k.kind == barKeyCtrl && b.ctrl:
			bg, fg = colAccent, colOnAccent
		}
		r := image.Rect(pad, pad+gtx.Dp(1), sz.X-pad, sz.Y-pad)
		paint.FillShape(gtx.Ops, bg, clip.UniformRRect(r, gtx.Dp(5)).Op(gtx.Ops))
		lgtx := gtx
		lgtx.Constraints = layout.Exact(sz)
		layout.Center.Layout(lgtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min = image.Point{}
			l := label(th, 13, fg, k.label)
			l.MaxLines = 1
			return l.Layout(gtx)
		})
		area := clip.Rect{Max: sz}.Push(gtx.Ops)
		event.Op(gtx.Ops, k)
		area.Pop()
		return layout.Dimensions{Size: sz}
	})
	return layout.Dimensions{Size: image.Pt(w, h)}
}
