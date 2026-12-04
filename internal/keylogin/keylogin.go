// Package keylogin checks whether a server could take key logins for the
// logged-in user, and adds or removes a public key in the user's
// ~/.ssh/authorized_keys. Everything runs as non-interactive commands on an
// existing connection, so nothing shows up in the user's shell.
package keylogin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Execer runs a command on the server; *sshclient.Client implements it.
type Execer interface {
	Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error
}

// The scripts run with /bin/sh whatever the login shell is. They are put in
// single quotes, so they must not contain any. Reasons for a failure go to
// stderr, which Exec puts into its error.

const probeScript = `
h=$HOME
if [ -z "$h" ] || [ ! -d "$h" ]; then echo "no home directory" >&2; exit 1; fi
d=$h/.ssh
f=$d/authorized_keys
if [ -d "$d" ]; then
	if [ ! -w "$d" ] || [ ! -x "$d" ]; then echo "~/.ssh is not writable" >&2; exit 1; fi
	if [ -e "$f" ] && { [ ! -f "$f" ] || [ ! -w "$f" ]; }; then echo "~/.ssh/authorized_keys is not writable" >&2; exit 1; fi
elif [ -e "$d" ]; then
	echo "~/.ssh is not a directory" >&2; exit 1
elif [ ! -w "$h" ]; then
	echo "the home directory is not writable" >&2; exit 1
fi
echo ok
`

// installScript appends the key on stdin, like ssh-copy-id: the directory
// and file are created private, and group/other write access, which sshd
// refuses, is removed.
const installScript = `
k=$(cat)
if [ -z "$HOME" ]; then echo "no home directory" >&2; exit 1; fi
umask 077
d=$HOME/.ssh
f=$d/authorized_keys
mkdir -p "$d" || exit 1
touch "$f" || exit 1
chmod go-w "$d" "$f" || exit 1
if grep -qxF "$k" "$f"; then exit 0; fi
if [ -s "$f" ] && [ -n "$(tail -c 1 "$f")" ]; then echo >> "$f" || exit 1; fi
printf "%s\n" "$k" >> "$f" || exit 1
if command -v restorecon >/dev/null 2>&1; then restorecon -F "$d" "$f" >/dev/null 2>&1; fi
exit 0
`

// removeScript deletes the key on stdin. The file is rewritten in place,
// so it keeps its owner and permissions.
const removeScript = `
k=$(cat)
f=$HOME/.ssh/authorized_keys
[ -f "$f" ] || exit 0
t=$f.go-ssh-tmp
grep -vxF "$k" "$f" > "$t"
if [ $? -gt 1 ]; then rm -f "$t"; exit 1; fi
cat "$t" > "$f" || { rm -f "$t"; exit 1; }
rm -f "$t"
`

func command(script string) string {
	return "/bin/sh -c '" + script + "'"
}

// Probe reports, with a nil error, that the user's authorized_keys can be
// created or appended to. The error explains why not otherwise.
func Probe(ctx context.Context, ex Execer) error {
	var out strings.Builder
	if err := ex.Exec(ctx, command(probeScript), nil, &out); err != nil {
		return err
	}
	if strings.TrimSpace(out.String()) != "ok" {
		return errors.New("unexpected answer from the server")
	}
	return nil
}

// Install adds the authorized_keys line to the user's authorized_keys,
// unless it is already there.
func Install(ctx context.Context, ex Execer, line string) error {
	line, err := checkLine(line)
	if err != nil {
		return err
	}
	return ex.Exec(ctx, command(installScript), strings.NewReader(line+"\n"), io.Discard)
}

// Remove deletes the authorized_keys line from the user's authorized_keys.
func Remove(ctx context.Context, ex Execer, line string) error {
	line, err := checkLine(line)
	if err != nil {
		return err
	}
	return ex.Exec(ctx, command(removeScript), strings.NewReader(line+"\n"), io.Discard)
}

func checkLine(line string) (string, error) {
	line = strings.TrimSpace(line)
	if line == "" || strings.ContainsAny(line, "\r\n") {
		return "", fmt.Errorf("invalid authorized_keys line")
	}
	return line, nil
}
