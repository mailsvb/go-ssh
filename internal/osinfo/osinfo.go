// Package osinfo finds out which operating system vendor an SSH server runs.
// The check is a non-interactive command on an existing connection, so
// nothing shows up in the user's shell.
package osinfo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// Execer runs a command on the server; *conn.Conn implements it.
type Execer interface {
	Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error
}

// Generic is the vendor of a Linux system that is none of the known ones.
const Generic = "linux"

// script prints what the vendor is told from: the kernel name, a mark for
// the systems that call themselves Debian but are not plain Debian, and the
// os-release file. It is put in single quotes, so it must not contain any.
const script = `
echo "@uname $(uname -s 2>/dev/null)"
[ -e /etc/rpi-issue ] && echo "@mark raspberrypi"
[ -d /etc/pve ] && echo "@mark proxmox"
if [ -r /etc/os-release ]; then cat /etc/os-release
elif [ -r /usr/lib/os-release ]; then cat /usr/lib/os-release
fi
exit 0
`

const command = "/bin/sh -c '" + script + "'"

// maxOutput is how much of the answer is looked at.
const maxOutput = 64 << 10

// ids maps the ID of an os-release file to the vendor. The vendors are the
// names of the icons in package osicon, and are stored in the config file.
var ids = map[string]string{
	"almalinux":   "almalinux",
	"alpine":      "alpine",
	"amzn":        "amazon",
	"arch":        "arch",
	"archarm":     "arch",
	"centos":      "centos",
	"debian":      "debian",
	"deepin":      "deepin",
	"devuan":      "devuan",
	"elementary":  "elementary",
	"endeavouros": "endeavouros",
	"fedora":      "fedora",
	"freebsd":     "freebsd",
	"gentoo":      "gentoo",
	"kali":        "kali",
	"linuxmint":   "linuxmint",
	"manjaro":     "manjaro",
	"manjaro-arm": "manjaro",
	"nixos":       "nixos",
	"ol":          "oracle",
	"opensuse":    "opensuse",
	"openwrt":     "openwrt",
	"pop":         "popos",
	"proxmox":     "proxmox",
	"raspbian":    "raspberrypi",
	"rhel":        "redhat",
	"rocky":       "rocky",
	"slackware":   "slackware",
	"solus":       "solus",
	"suse":        "suse",
	"ubuntu":      "ubuntu",
	"void":        "void",
	"zorin":       "zorin",
	// SUSE names its enterprise products one by one.
	"sled":      "suse",
	"sles":      "suse",
	"sles_sap":  "suse",
	"sle_hpc":   "suse",
	"sle-micro": "suse",
	"sl-micro":  "suse",
}

// Vendors returns every vendor Detect can report, sorted.
func Vendors() []string {
	set := map[string]bool{Generic: true, "macos": true}
	for _, v := range ids {
		set[v] = true
	}
	return slices.Sorted(maps.Keys(set))
}

// Detect returns the vendor of the server's operating system. It is empty
// if the server answered with a system none of the vendors stands for. An
// error means the server did not say, so nothing is known.
func Detect(ctx context.Context, ex Execer) (string, error) {
	out := &limitedBuffer{}
	if err := ex.Exec(ctx, command, nil, out); err != nil {
		return "", fmt.Errorf("cannot detect the operating system: %w", err)
	}
	return parse(string(out.b))
}

// parse picks the vendor from the output of script.
func parse(out string) (string, error) {
	var uname, mark, id, like string
	answered := false
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "@uname"); ok {
			uname, answered = strings.TrimSpace(v), true
		} else if v, ok := strings.CutPrefix(line, "@mark "); ok {
			mark = v
		} else if v, ok := strings.CutPrefix(line, "ID="); ok {
			id = unquote(v)
		} else if v, ok := strings.CutPrefix(line, "ID_LIKE="); ok {
			like = unquote(v)
		}
	}
	if !answered {
		return "", errors.New("cannot detect the operating system: unexpected answer from the server")
	}
	if mark != "" {
		return mark, nil
	}
	// A derivative this package does not know shows its closest parent.
	for _, name := range append([]string{id}, strings.Fields(like)...) {
		if v, ok := vendor(name); ok {
			return v, nil
		}
	}
	switch uname {
	case "Linux":
		return Generic, nil
	case "Darwin":
		return "macos", nil
	case "FreeBSD":
		return "freebsd", nil
	}
	return "", nil
}

func vendor(id string) (string, bool) {
	id = strings.ToLower(id)
	if v, ok := ids[id]; ok {
		return v, true
	}
	if strings.HasPrefix(id, "opensuse-") { // -leap, -tumbleweed, -microos …
		return "opensuse", true
	}
	return "", false
}

// unquote removes the shell quotes an os-release value may have.
func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		s = s[1 : len(s)-1]
	}
	return strings.TrimSpace(s)
}

// limitedBuffer keeps the first maxOutput bytes written to it.
type limitedBuffer struct{ b []byte }

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := maxOutput - len(l.b); room > 0 {
		l.b = append(l.b, p[:min(len(p), room)]...)
	}
	return len(p), nil
}
