package hostkey

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// TestMatchesSSHKeygen compares fingerprint and randomart with ssh-keygen.
func TestMatchesSSHKeygen(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen not available")
	}
	for _, typ := range []string{"ed25519", "ecdsa", "rsa"} {
		t.Run(typ, func(t *testing.T) {
			dir := t.TempDir()
			kp := filepath.Join(dir, "k")
			if out, err := exec.Command(keygen, "-q", "-t", typ, "-N", "", "-f", kp).CombinedOutput(); err != nil {
				t.Fatalf("keygen: %v %s", err, out)
			}
			pubBytes, _ := os.ReadFile(kp + ".pub")
			pub, _, _, _, err := ssh.ParseAuthorizedKey(pubBytes)
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(keygen, "-lv", "-E", "sha256", "-f", kp+".pub").Output()
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			inf := Describe(pub)
			if !strings.Contains(lines[0], inf.SHA256) {
				t.Errorf("fingerprint %q not in %q", inf.SHA256, lines[0])
			}
			if got, want := strings.Join(inf.RandomArt, "\n"), strings.Join(lines[1:], "\n"); got != want {
				t.Errorf("randomart mismatch:\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestGroups(t *testing.T) {
	i := Info{SHA256: "SHA256:abcdefghij"}
	g := i.Groups(4)
	if strings.Join(g, " ") != "abcd efgh ij" {
		t.Fatal(g)
	}
}
