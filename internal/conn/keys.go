package conn

import (
	"fmt"
	"strings"
)

// namedKeys are the keys SendKeys knows by name, as a terminal sends them.
// Cursor keys are separate: they depend on the cursor key mode.
var namedKeys = map[string]string{
	"enter": "\r", "tab": "\t", "escape": "\x1b", "backspace": "\x7f", "space": " ",
	"delete": "\x1b[3~", "page_up": "\x1b[5~", "page_down": "\x1b[6~",
	"f1": "\x1bOP", "f2": "\x1bOQ", "f3": "\x1bOR", "f4": "\x1bOS",
	"f5": "\x1b[15~", "f6": "\x1b[17~", "f7": "\x1b[18~", "f8": "\x1b[19~",
	"f9": "\x1b[20~", "f10": "\x1b[21~", "f11": "\x1b[23~", "f12": "\x1b[24~",
}

var cursorKeys = map[string]byte{"up": 'A', "down": 'B', "right": 'C', "left": 'D', "home": 'H', "end": 'F'}

// KeyNames lists the names SendKeys takes, for help texts.
const KeyNames = "enter, tab, escape, backspace, space, delete, up, down, left, right, home, end, page_up, page_down, f1 to f12, ctrl-a to ctrl-z"

// encodeKeys returns the bytes a terminal sends when text is typed and then
// keys are pressed. Line breaks in text are Enter. appCursor is the cursor
// key mode that a program such as less or vim turns on.
func encodeKeys(text string, keys []string, appCursor bool) ([]byte, error) {
	if strings.ContainsRune(text, 0) {
		return nil, fmt.Errorf("the text contains a NUL byte")
	}
	text = strings.ReplaceAll(text, "\r\n", "\r")
	out := []byte(strings.ReplaceAll(text, "\n", "\r"))
	for _, k := range keys {
		name := strings.ToLower(strings.TrimSpace(k))
		name = strings.NewReplacer("+", "-", "_", "-").Replace(name)
		if s, ok := namedKeys[strings.ReplaceAll(name, "-", "_")]; ok {
			out = append(out, s...)
			continue
		}
		if c, ok := cursorKeys[name]; ok {
			if appCursor {
				out = append(out, '\x1b', 'O', c)
			} else {
				out = append(out, '\x1b', '[', c)
			}
			continue
		}
		if l, ok := strings.CutPrefix(name, "ctrl-"); ok && len(l) == 1 && l[0] >= 'a' && l[0] <= 'z' {
			out = append(out, l[0]-'a'+1)
			continue
		}
		return nil, fmt.Errorf("unknown key %q; known are %s", k, KeyNames)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("give text or keys to send")
	}
	return out, nil
}
