package term

import (
	"image/color"

	"go-ssh/internal/term/vt10x"
)

// Palette maps terminal colors to RGB.
type Palette struct {
	FG, BG, Cursor color.NRGBA
	ANSI           [16]color.NRGBA
}

func rgb(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

// DefaultPalette is a calm dark theme matching the app UI.
func DefaultPalette() *Palette {
	return &Palette{
		FG:     rgb(0xd8dee9),
		BG:     rgb(0x0f1117),
		Cursor: rgb(0x7aa2f7),
		ANSI: [16]color.NRGBA{
			rgb(0x1d202f), rgb(0xf7768e), rgb(0x9ece6a), rgb(0xe0af68),
			rgb(0x7aa2f7), rgb(0xbb9af7), rgb(0x7dcfff), rgb(0xa9b1d6),
			rgb(0x414868), rgb(0xff899d), rgb(0xb9f27c), rgb(0xffc777),
			rgb(0x8db0ff), rgb(0xc7a9ff), rgb(0xa4daff), rgb(0xe6e9f2),
		},
	}
}

// Resolve converts a vt10x color to RGB. Bold text in one of the eight
// base colors is shown in its bright variant, like most terminals do.
func (p *Palette) Resolve(c vt10x.Color, fg, bold bool) color.NRGBA {
	switch {
	case c == vt10x.DefaultFG:
		return p.FG
	case c == vt10x.DefaultBG:
		return p.BG
	case c == vt10x.DefaultCursor:
		return p.Cursor
	case c < 8 && fg && bold:
		return p.ANSI[c+8]
	case c < 16:
		return p.ANSI[c]
	case c < 232:
		i := uint32(c) - 16
		level := func(v uint32) uint8 {
			if v == 0 {
				return 0
			}
			return uint8(55 + v*40)
		}
		return color.NRGBA{R: level(i / 36), G: level(i / 6 % 6), B: level(i % 6), A: 0xff}
	case c < 256:
		v := uint8(8 + (uint32(c)-232)*10)
		return color.NRGBA{R: v, G: v, B: v, A: 0xff}
	case c < 1<<24:
		return rgb(uint32(c))
	}
	if fg {
		return p.FG
	}
	return p.BG
}
