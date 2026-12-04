package ui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"gioui.org/io/key"
)

// keyAction is what a key press means for the terminal.
type keyAction struct {
	Bytes []byte // bytes to send to the remote side
	Paste bool   // read clipboard and send it
}

var fnKeys = map[key.Name]string{
	key.NameF1: "\x1bOP", key.NameF2: "\x1bOQ", key.NameF3: "\x1bOR", key.NameF4: "\x1bOS",
	key.NameF5: "\x1b[15~", key.NameF6: "\x1b[17~", key.NameF7: "\x1b[18~", key.NameF8: "\x1b[19~",
	key.NameF9: "\x1b[20~", key.NameF10: "\x1b[21~", key.NameF11: "\x1b[23~", key.NameF12: "\x1b[24~",
}

var cursorKeys = map[key.Name]byte{
	key.NameUpArrow: 'A', key.NameDownArrow: 'B', key.NameRightArrow: 'C', key.NameLeftArrow: 'D',
	key.NameHome: 'H', key.NameEnd: 'F',
}

var tildeKeys = map[key.Name]int{
	key.NameDeleteForward: 3, key.NamePageUp: 5, key.NamePageDown: 6,
}

// xtermMod returns the xterm modifier parameter (1 = none).
func xtermMod(m key.Modifiers) int {
	n := 1
	if m.Contain(key.ModShift) {
		n += 1
	}
	if m.Contain(key.ModAlt) {
		n += 2
	}
	if m.Contain(key.ModCtrl) {
		n += 4
	}
	return n
}

// translateKey maps a key press to terminal input. Printable keys without
// control modifiers return nothing: their text arrives as an EditEvent, which
// also honours keyboard layouts, dead keys and AltGr / Option characters.
func translateKey(e key.Event, appCursor bool, goos string) keyAction {
	if e.State != key.Press {
		return keyAction{}
	}
	mods := e.Modifiers
	mac := goos == "darwin"

	// Paste shortcuts.
	if mac && e.Name == "V" && mods == key.ModCommand {
		return keyAction{Paste: true}
	}
	if !mac && e.Name == "V" && mods == key.ModCtrl|key.ModShift {
		return keyAction{Paste: true}
	}
	if mods.Contain(key.ModCommand) || mods.Contain(key.ModSuper) {
		return keyAction{} // leave app/OS shortcuts alone
	}

	b := func(s string) keyAction { return keyAction{Bytes: []byte(s)} }
	alt := func(s string) keyAction {
		if mods.Contain(key.ModAlt) {
			return b("\x1b" + s)
		}
		return b(s)
	}

	switch e.Name {
	case key.NameReturn, key.NameEnter:
		return alt("\r")
	case key.NameDeleteBackward:
		if mods.Contain(key.ModCtrl) {
			return alt("\x08")
		}
		return alt("\x7f")
	case key.NameTab:
		if mods.Contain(key.ModShift) {
			return b("\x1b[Z")
		}
		return b("\t")
	case key.NameEscape:
		return b("\x1b")
	case key.NameSpace:
		if mods.Contain(key.ModCtrl) {
			return b("\x00")
		}
		return keyAction{}
	}
	if s, ok := fnKeys[e.Name]; ok {
		return b(s)
	}
	if c, ok := cursorKeys[e.Name]; ok {
		if m := xtermMod(mods); m > 1 {
			return b(fmt.Sprintf("\x1b[1;%d%c", m, c))
		}
		if appCursor {
			return b("\x1bO" + string(c))
		}
		return b("\x1b[" + string(c))
	}
	if n, ok := tildeKeys[e.Name]; ok {
		if m := xtermMod(mods); m > 1 {
			return b(fmt.Sprintf("\x1b[%d;%d~", n, m))
		}
		return b(fmt.Sprintf("\x1b[%d~", n))
	}

	// Single-character key names: letters, digits, punctuation.
	r, size := utf8.DecodeRuneInString(string(e.Name))
	if size == 0 || size != len(e.Name) {
		return keyAction{}
	}
	ctrl := mods.Contain(key.ModCtrl)
	altMod := mods.Contain(key.ModAlt)
	switch {
	case ctrl && altMod:
		// Windows reports AltGr as Ctrl+Alt; the character arrives as text.
		return keyAction{}
	case ctrl:
		if c, ok := ctrlChar(r); ok {
			return keyAction{Bytes: []byte{c}}
		}
	case altMod && !mac:
		// Alt as Meta on Windows. On macOS Option composes characters.
		ch := r
		if !mods.Contain(key.ModShift) && ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		return b("\x1b" + string(ch))
	}
	return keyAction{}
}

func ctrlChar(r rune) (byte, bool) {
	switch {
	case r >= 'A' && r <= 'Z':
		return byte(r-'A') + 1, true
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1, true
	}
	switch r {
	case '@', '2':
		return 0x00, true
	case '[', '3':
		return 0x1b, true
	case '\\', '4':
		return 0x1c, true
	case ']', '5':
		return 0x1d, true
	case '^', '6':
		return 0x1e, true
	case '_', '-', '7', '/':
		return 0x1f, true
	case '8':
		return 0x7f, true
	}
	return 0, false
}

// sanitizeText drops control characters from IME text; control input is
// produced from key events instead.
func sanitizeText(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		out = utf8.AppendRune(out, r)
	}
	return out
}

// pasteBytes prepares clipboard text for the shell. Trailing line breaks are
// dropped so a paste never acts as Return; inner line breaks become CR, as
// if typed.
func pasteBytes(s string) []byte {
	s = strings.TrimRight(s, "\r\n")
	s = strings.ReplaceAll(s, "\r\n", "\r")
	s = strings.ReplaceAll(s, "\n", "\r")
	return []byte(s)
}

// pasteNeedsReview reports whether clipboard text still spans several lines
// once trailing line breaks are dropped; such pastes are reviewed first.
func pasteNeedsReview(s string) bool {
	return strings.ContainsAny(strings.TrimRight(s, "\r\n"), "\r\n")
}

// sendAllBytes prepares reviewed text so that every line, the last one
// included, is followed by Return and runs.
func sendAllBytes(s string) []byte {
	b := pasteBytes(s)
	if len(b) == 0 {
		return nil
	}
	return append(b, '\r')
}
