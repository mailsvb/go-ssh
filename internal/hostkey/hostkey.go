// Package hostkey turns an SSH host key into human-comparable forms:
// fingerprints, grouped chunks and OpenSSH-style randomart.
package hostkey

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Info describes a host key for display.
type Info struct {
	Type       string // ssh wire type, e.g. "ssh-ed25519"
	Label      string // short label, e.g. "ED25519"
	Bits       int
	SHA256     string // "SHA256:…" like ssh-keygen -l
	MD5        string // "MD5:aa:bb:…"
	Authorized string // authorized_keys form without trailing newline
	RandomArt  []string
}

// Describe computes all display forms of key.
func Describe(key ssh.PublicKey) Info {
	sum := sha256.Sum256(key.Marshal())
	label, bits := typeAndBits(key)
	inf := Info{
		Type:       key.Type(),
		Label:      label,
		Bits:       bits,
		SHA256:     ssh.FingerprintSHA256(key),
		MD5:        "MD5:" + ssh.FingerprintLegacyMD5(key),
		Authorized: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))),
	}
	inf.RandomArt = RandomArt(sum[:], fmt.Sprintf("%s %d", label, bits), "SHA256")
	return inf
}

// Groups splits the base64 part of the SHA256 fingerprint into chunks of n.
func (i Info) Groups(n int) []string {
	s := strings.TrimPrefix(i.SHA256, "SHA256:")
	var out []string
	for len(s) > n {
		out = append(out, s[:n])
		s = s[n:]
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}

func typeAndBits(key ssh.PublicKey) (string, int) {
	t := key.Type()
	label := strings.ToUpper(strings.TrimPrefix(t, "ssh-"))
	switch {
	case strings.HasPrefix(t, "ecdsa-"):
		label = "ECDSA"
	case t == "ssh-rsa":
		label = "RSA"
	case strings.HasPrefix(t, "sk-"):
		label = strings.ToUpper(strings.TrimSuffix(strings.TrimPrefix(t, "sk-"), "@openssh.com")) + "-SK"
	}
	bits := 0
	if ck, ok := key.(ssh.CryptoPublicKey); ok {
		switch k := ck.CryptoPublicKey().(type) {
		case *rsa.PublicKey:
			bits = k.N.BitLen()
		case *ecdsa.PublicKey:
			bits = k.Curve.Params().BitSize
		case ed25519.PublicKey:
			bits = 256
		}
	}
	return label, bits
}

const (
	artW = 17
	artH = 9
)

// RandomArt implements the "drunken bishop" visualisation used by
// ssh-keygen -lv. It returns artH+2 lines, each artW+2 runes wide.
func RandomArt(digest []byte, title, hash string) []string {
	const augment = " .o+=*BOX@%&#/^SE"
	var field [artW][artH]int
	x, y := artW/2, artH/2
	startX, startY := x, y
	for _, b := range digest {
		for s := 0; s < 4; s++ {
			if b&1 != 0 {
				x++
			} else {
				x--
			}
			if b&2 != 0 {
				y++
			} else {
				y--
			}
			x = clamp(x, 0, artW-1)
			y = clamp(y, 0, artH-1)
			if field[x][y] < len(augment)-3 {
				field[x][y]++
			}
			b >>= 2
		}
	}
	field[startX][startY] = len(augment) - 2 // 'S'
	field[x][y] = len(augment) - 1           // 'E'

	lines := make([]string, 0, artH+2)
	lines = append(lines, frame("["+title+"]"))
	for row := 0; row < artH; row++ {
		var sb strings.Builder
		sb.WriteByte('|')
		for col := 0; col < artW; col++ {
			sb.WriteByte(augment[field[col][row]])
		}
		sb.WriteByte('|')
		lines = append(lines, sb.String())
	}
	lines = append(lines, frame("["+hash+"]"))
	return lines
}

func frame(label string) string {
	if len(label) > artW {
		label = label[:artW]
	}
	pad := artW - len(label)
	left := pad / 2
	return "+" + strings.Repeat("-", left) + label + strings.Repeat("-", pad-left) + "+"
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// DescribeAuthorized parses an authorized_keys line and describes it.
func DescribeAuthorized(line string) (Info, error) {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return Info{}, err
	}
	return Describe(k), nil
}
