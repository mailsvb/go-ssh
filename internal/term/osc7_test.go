package term

import "testing"

func TestOSC7Scanner(t *testing.T) {
	tests := []struct {
		name   string
		chunks []string
		want   string
		ok     bool
	}{
		{"bel", []string{"x\x1b]7;file://host/home/al\x07y"}, "/home/al", true},
		{"st", []string{"\x1b]7;file://host/tmp\x1b\\"}, "/tmp", true},
		{"split", []string{"ab\x1b", "]7;file://h/va", "r/log\x07"}, "/var/log", true},
		{"escaped", []string{"\x1b]7;file://h/my%20dir/%C3%BC\x07"}, "/my dir/ü", true},
		{"last wins", []string{"\x1b]7;file://h/a\x07\x1b]7;file://h/b\x07"}, "/b", true},
		{"title ignored", []string{"\x1b]0;user@h: ~\x07"}, "", false},
		{"osc 77 ignored", []string{"\x1b]77;file://h/x\x07"}, "", false},
		{"not file", []string{"\x1b]7;http://h/x\x07"}, "", false},
		{"unterminated", []string{"\x1b]7;file://h/x"}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s osc7Scanner
			var got string
			var ok bool
			for _, c := range tt.chunks {
				if d, k := s.feed([]byte(c)); k {
					got, ok = d, true
				}
			}
			if got != tt.want || ok != tt.ok {
				t.Errorf("got %q,%v want %q,%v", got, ok, tt.want, tt.ok)
			}
		})
	}
}
