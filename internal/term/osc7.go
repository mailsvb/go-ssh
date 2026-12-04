package term

import "net/url"

// osc7Max bounds the payload kept while scanning.
const osc7Max = 4096

const (
	oscGround     = iota
	oscEsc        // saw ESC
	oscNum        // saw ESC ], reading the command number
	oscPayload    // inside "ESC ] 7 ;"
	oscPayloadEsc // saw ESC inside the payload
)

// osc7Scanner picks "ESC ] 7 ; file://host/path" working directory reports
// out of the host output, which vt10x ignores. Sequences may be split over
// several writes; they end with BEL or ST (ESC \).
type osc7Scanner struct {
	state int
	num   []byte
	buf   []byte
}

// feed scans p and returns the path of the last complete report in it.
func (s *osc7Scanner) feed(p []byte) (dir string, ok bool) {
	for _, c := range p {
		switch s.state {
		case oscGround:
			if c == 0x1b {
				s.state = oscEsc
			}
		case oscEsc:
			if c == ']' {
				s.state, s.num = oscNum, s.num[:0]
			} else if c != 0x1b {
				s.state = oscGround
			}
		case oscNum:
			switch {
			case c >= '0' && c <= '9' && len(s.num) < 4:
				s.num = append(s.num, c)
			case c == ';' && string(s.num) == "7":
				s.state, s.buf = oscPayload, s.buf[:0]
			case c == 0x1b:
				s.state = oscEsc
			default:
				s.state = oscGround
			}
		case oscPayload:
			switch {
			case c == 0x07:
				s.state = oscGround
				if d, good := parseOSC7(s.buf); good {
					dir, ok = d, true
				}
			case c == 0x1b:
				s.state = oscPayloadEsc
			case len(s.buf) >= osc7Max:
				s.state = oscGround
			default:
				s.buf = append(s.buf, c)
			}
		case oscPayloadEsc:
			s.state = oscGround
			if c == '\\' {
				if d, good := parseOSC7(s.buf); good {
					dir, ok = d, true
				}
			} else if c == ']' {
				s.state, s.num = oscNum, s.num[:0]
			}
		}
	}
	return dir, ok
}

func parseOSC7(b []byte) (string, bool) {
	u, err := url.Parse(string(b))
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return "", false
	}
	return u.Path, true
}
