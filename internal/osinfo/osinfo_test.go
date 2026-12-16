package osinfo

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	linux := "@uname Linux\n"
	for _, tc := range []struct{ name, out, want string }{
		{"debian", linux + "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nNAME=\"Debian GNU/Linux\"\nVERSION_ID=\"13\"\nID=debian\nHOME_URL=\"https://www.debian.org/\"\n", "debian"},
		{"ubuntu", linux + "NAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\nUBUNTU_CODENAME=noble\n", "ubuntu"},
		{"sles", linux + "NAME=\"SLES\"\nID=\"sles\"\nID_LIKE=\"suse\"\n", "suse"},
		{"sl micro", linux + "ID=\"sl-micro\"\nID_LIKE=\"suse\"\n", "suse"},
		{"leap", linux + "NAME=\"openSUSE Leap\"\nID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n", "opensuse"},
		{"tumbleweed", linux + "ID=\"opensuse-tumbleweed\"\nID_LIKE=\"opensuse suse\"\n", "opensuse"},
		{"arch", linux + "NAME=\"Arch Linux\"\nID=arch\nBUILD_ID=rolling\n", "arch"},
		{"rocky", linux + "ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n", "rocky"},
		{"rhel", linux + "ID=\"rhel\"\nID_LIKE=\"fedora\"\n", "redhat"},
		{"amazon", linux + "NAME=\"Amazon Linux\"\nID=\"amzn\"\nID_LIKE=\"fedora\"\n", "amazon"},
		{"oracle", linux + "ID=\"ol\"\nID_LIKE=\"fedora\"\n", "oracle"},
		{"raspberry pi os", linux + "@mark raspberrypi\nID=debian\n", "raspberrypi"},
		{"proxmox", linux + "@mark proxmox\nID=debian\n", "proxmox"},
		{"derivative", linux + "ID=neon\nID_LIKE=\"ubuntu debian\"\n", "ubuntu"},
		{"like falls through", linux + "ID=foo\nID_LIKE=\"bar rhel\"\n", "redhat"},
		{"unknown linux", linux + "ID=foo\n", Generic},
		{"no os-release", linux, Generic},
		{"single quotes, CRLF", "@uname Linux\r\nID='Alpine'\r\n", "alpine"},
		{"VERSION_ID is not ID", linux + "VERSION_ID=debian\n", Generic},
		{"macos", "@uname Darwin\n", "macos"},
		{"freebsd", "@uname FreeBSD\nID=freebsd\n", "freebsd"},
		{"other system", "@uname SunOS\n", ""},
		{"no uname", "@uname \nID=debian\n", "debian"},
	} {
		got, err := parse(tc.out)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	for _, out := range []string{"", "Welcome!\n", "ID=debian\n"} {
		if got, err := parse(out); err == nil {
			t.Errorf("parse(%q) = %q, want an error", out, got)
		}
	}
}

// Every vendor parse can name must be one of Vendors.
func TestMarksAreVendors(t *testing.T) {
	all := strings.Join(Vendors(), " ") + " "
	for line := range strings.Lines(script) {
		if _, after, ok := strings.Cut(line, "@mark "); ok {
			v, _, _ := strings.Cut(after, `"`)
			if !strings.Contains(all, v+" ") {
				t.Errorf("mark %q is no vendor", v)
			}
		}
	}
	if strings.Contains(script, "'") {
		t.Error("the script must not contain single quotes")
	}
}

type fakeExec func(stdout io.Writer) error

func (f fakeExec) Exec(_ context.Context, _ string, _ io.Reader, stdout io.Writer) error {
	return f(stdout)
}

func TestDetect(t *testing.T) {
	ctx := context.Background()
	if v, err := Detect(ctx, fakeExec(func(io.Writer) error { return errors.New("refused") })); err == nil {
		t.Errorf("a failed command gave %q", v)
	}
	// Endless output is cut off, not collected.
	v, err := Detect(ctx, fakeExec(func(w io.Writer) error {
		io.WriteString(w, "@uname Linux\nID=debian\n")
		junk := strings.Repeat("x", 4096)
		for range 1000 {
			if n, err := io.WriteString(w, junk); n != len(junk) || err != nil {
				return errors.New("short write")
			}
		}
		return nil
	}))
	if err != nil || v != "debian" {
		t.Errorf("got %q, %v", v, err)
	}
	l := &limitedBuffer{}
	for range 100 {
		l.Write(make([]byte, 4096))
	}
	if len(l.b) != maxOutput {
		t.Errorf("kept %d bytes", len(l.b))
	}
}
