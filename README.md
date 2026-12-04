# go-ssh

A lean, modern SSH client written in Go with the [Gio](https://gioui.org) UI toolkit.

v1 features:

- Password login (with keyboard-interactive fallback) to `host:port`
- SSH key login: paste an OpenSSH private key into the password field, or
  pick a key file (OpenSSH or PuTTY `.ppk`) with the key button
- Saved connections in a single, hand-editable `config.yaml`
- Host key verification overlay on first connect (SHA256 fingerprint grid, MD5, OpenSSH randomart); the accepted key is pinned for stored connections
- Clear warning when a pinned host key changes
- Full-window xterm-256color shell that follows window resizes
- Mouse selection (drag, double-click a line, Ctrl/Cmd to add) with a "Copy selected" menu; right-click paste with a review window for multi-line pastes
- Files side panel that lists the shell's current directory and follows `cd`
- File transfer from the Files panel: drop files on it to upload, drag a file
  out to Finder or Explorer to download, or use the Upload/Download buttons
- Several sessions at once, one tab each
- Tab context menu (right-click): close the session, download its history
  as a text file, and set up SSH key login for password sessions
- Key login preferred: a connection with a stored key and password tries
  the key first and falls back to the password

## Build

Targets: macOS arm64 and Windows x86_64.

```bash
make mac       # dist/go-ssh-darwin-arm64
make mac-app   # dist/go-ssh.app (bundle around the arm64 binary)
make windows   # dist/go-ssh-windows-amd64.exe (cross-compiles from macOS)
make test
make run
```

Requires Go 1.24+. The macOS build needs Xcode command line tools (cgo).

## config.yaml

Lookup order:

1. `config.yaml` next to the executable, if it exists (portable mode; for the
   `.app` bundle that is `go-ssh.app/Contents/MacOS/`)
2. otherwise the user config dir:
   - macOS: `~/Library/Application Support/go-ssh/config.yaml`
   - Windows: `%AppData%\go-ssh\config.yaml`

The file is created on the first stored connection with permissions `0600`.

```yaml
connections:
  - host: server.example.com
    port: 22
    user: alice
    password: secret          # stored in plain text
    host_key:                 # pinned on first accepted connect
      type: ssh-ed25519
      fingerprint: SHA256:…
      key: ssh-ed25519 AAAAC3Nz…
```

A connection made with a key stores the key itself instead of a password (a
PuTTY key is converted to OpenSSH form, still encrypted if it was):

```yaml
  - host: server.example.com
    port: 22
    user: alice
    private_key: |
      -----BEGIN OPENSSH PRIVATE KEY-----
      b3BlbnNzaC1rZXktdjEAAAAACmFlczI1Ni1jdHIAAAAGYmNyeXB0AAAAGAAAABA…
      -----END OPENSSH PRIVATE KEY-----
    key_passphrase: secret    # only for encrypted keys; plain text
```

After **Setup SSH login** (see Tabs), an entry holds both: `private_key` for
the generated key and the old `password`, kept for backward compatibility.
Such an entry logs in with the key and only falls back to the password if
the server refuses the key.

Entries are identified by `user` + `host` + `port`. Remove `host_key` to re-verify a server.

> Passwords, keys and key passphrases are stored in plain text. Keep the file private.

## SSH keys

The password field also takes a private key:

- **Paste** the key text. Pasted keys must be OpenSSH-style text: the
  `-----BEGIN OPENSSH PRIVATE KEY-----` format, or the PEM forms ssh-keygen
  also reads (`BEGIN RSA PRIVATE KEY`, `BEGIN EC PRIVATE KEY`,
  `BEGIN PRIVATE KEY`). For a PuTTY key, open the file instead.
- **Pick a file** with the key button at the right end of the field. It opens
  in `~/.ssh` and takes OpenSSH/PEM key files and PuTTY `.ppk` files
  (format 2 and 3).

The field then shows the key (name, type, comment) instead of the password;
its **×** goes back to password login. An encrypted key adds a **Key
passphrase** field.

Key login is always preferred. If the stored connection has a key and you
type its password, go-ssh tries the stored key first; if it uses a key and a
password is stored as well, the password is the fallback when the server
refuses the key (the tab bar says so). A key with no stored password does
not fall back.

Supported key types: Ed25519, RSA, ECDSA (P-256/384/521). Not supported:
DSA and FIDO/security keys, SSH agents, PuTTY keys protected with Argon2d
(re-save them with Argon2id in PuTTYgen), and PEM EC keys with explicit
curve parameters (convert them with `ssh-keygen -p -f <file>`).

## Keyboard

| Keys | Sent to the shell |
|---|---|
| Ctrl+A…Z | control characters (Ctrl+C = interrupt) |
| Arrows, Home/End, PgUp/PgDn, Del, F1–F12 | xterm sequences |
| Cmd+V (macOS) / Ctrl+Shift+V (Windows) | paste clipboard |
| Right-click | paste clipboard |

Pasted text never ends with Return: trailing line breaks are dropped, so a
command lands at the prompt and waits for you to press Return.

Pastes with more than one line open a **Review paste** window first. Long
lines are not wrapped; scroll sideways with the trackpad, Shift+wheel or the
scrollbar. Edit the text if needed, then **Send** (⌘↵ / Ctrl+↵) runs every line one after another,
or **Cancel** (Esc) discards it.

## Mouse

Click and drag to mark text, or double-click a row to mark the whole line.
When you release the button, a **Copy selected** menu appears next to the
selection; click it to copy the text to the clipboard.

Hold Ctrl (Ctrl or Cmd on macOS) while dragging or double-clicking to add more
text to the selection. The menu opens again and copies all pieces, joined by
line breaks, in the order you marked them. Clicking elsewhere or typing clears
the selection.

Option (macOS) and AltGr (Windows) compose characters as usual; dead keys work.

## Tabs

Once a session is open, a tab bar runs along the top of the window. Each tab
shows `user@host` (plus `:port` when it is not 22).

- Click a tab to switch to it. Hidden sessions stay connected.
- The **+** at the end of the tabs opens the connect screen for another
  connection; click a tab to go back without connecting.
- Hover a tab and click its **×** to disconnect that session.
- Right-click a tab for its menu:
  - **Setup SSH login** (password sessions only, see below)
  - **Download history**: saves everything the session printed (the whole
    scrollback and the screen) as a plain text file; a save dialog asks
    where. Colors are dropped and lines that wrapped are joined again.
  - **Close session**: same as the **×**.

When a shell exits, its tab closes and a short note appears on the right of
the tab bar. Closing the last tab returns to the connect screen.

The Files panel of a hidden tab pauses and catches up when you switch back.

### Setup SSH login

After a password login, go-ssh checks in the background whether key login
could work: the server must offer `publickey` login, and `~/.ssh/authorized_keys`
must be creatable or writable (checked with `/bin/sh` in a hidden session).
If so, the tab menu offers **Setup SSH login**, which

1. creates a new Ed25519 key pair for this connection,
2. appends the public key to `~/.ssh/authorized_keys` on the server (the
   directory and file are created `700`/`600` if missing, group and other
   write access is removed, like `ssh-copy-id`); its comment is
   `go-ssh@<this computer> <date>`,
3. logs in once with the new key on a separate connection to make sure it
   works, and removes the key from the server again if it does not,
4. stores the private key (unencrypted) as `private_key` in config.yaml,
   next to the kept `password`. The entry is created if the connection was
   not stored.

The next connect uses the key. Servers whose `AuthorizedKeysFile` points
elsewhere fail step 3 and are left unchanged.

## Files panel

The slim rail on the right edge of a session opens the **Files** panel. It
lists the shell's current directory like `ls -A`: folders first, then files,
with dot files dimmed. The panel is closed when a session starts.

When you `cd`, the panel follows. go-ssh does not type anything into your
shell. It opens a hidden second session on the same connection and asks the
server for the shell's working directory: `/proc` on Linux, `lsof` on macOS
and BSD. If the shell reports its directory itself (OSC 7), that is used as a
fallback.

The panel refreshes:

- when it opens, or when you click the refresh button
- shortly after you press Return
- every 2 seconds, with a cheap directory check that re-lists only when the
  directory changed

A spinner shows while a listing is on its way. A closed panel causes no
traffic.

### Transferring files

- **Upload:** drop files from Finder or Explorer on the panel. They go into
  the shown folder, or into a folder row you drop them on. Dropping on the
  closed rail opens the panel and uploads into the shell's directory. The
  upload button in the panel header opens a file dialog instead.
- **Download:** drag a file row out of the window onto the desktop or a
  folder. Or hover a row and click its download button to pick a place in a
  save dialog.

Transfers run one at a time per session. They show in the panel with a
progress bar and a cancel button. If the target already exists, go-ssh asks:
Replace, Keep both (`name (1).ext`) or Skip, with an option to apply the
answer to the rest of a multi-file drop. When you drag a file out, Finder or
Explorer handles existing names itself.

go-ssh uses SFTP over the existing connection. If the server has no SFTP
subsystem, it falls back to `cat`, `mv` and `rm` in a hidden shell session.
Files are written to a temporary `.name.gossh-part` file first and renamed
when complete, so a cancelled transfer leaves nothing behind. Replacing a
file keeps its permissions.

### Editing files

Files you may write show a pencil button. It opens text files up to 1 MB
in an editor (⌘S / Ctrl+S saves). Saving writes the file in place (SFTP
truncate and write, or `cat > file`), never as a new file renamed over the
old one. So the file keeps its owner, group, permission bits, hard and
symbolic links, and ACLs. If the file changed on the server since it was
opened, go-ssh asks before overwriting it.

### Root shells

When the terminal is in a root shell you started (`sudo su`, `sudo -i`,
`sudo -s`, `su -`), the panel notices it and works as root through `sudo`
in its hidden sessions. It follows the root shell's directory, and every
file there can be edited. The panel header and the editor show a **root**
badge.

- go-ssh first tries `sudo -n` (no password), then the password you logged
  in with. If neither works, the panel asks for the sudo password. It is
  kept in memory for that session only, never written to `config.yaml`.
  **Not now** keeps listing as the login user until you leave the root shell.
- Saving as root writes the file in place too, so a file owned by
  `www-data:www-data 0640` stays exactly that. The password is sent to
  `sudo -S` on stdin, ahead of a random marker line, and the root side skips
  everything up to the marker. So the password can never end up in a file,
  even when `sudo` had cached credentials and did not read it.
- Once you `exit` the root shell, the panel goes back to the login user.
- While the panel is open in a root shell, its 2-second directory check runs
  through `sudo`, and each check shows up in the server's auth log.
- A short `sudo command` (not a shell) does not switch the panel to root.

## Layout

```
main.go                 window setup (starts maximized)
internal/config         config.yaml load/save/path resolution
internal/hostkey        fingerprints and randomart
internal/keylogin       key login check, add/remove keys in authorized_keys
internal/native         native dialogs and file drag & drop (macOS, Windows)
internal/remotefs       shell cwd detection and directory listing (files panel)
internal/sshclient      dial, auth, host key callback, PTY shell
internal/sshkey         private keys: pasted OpenSSH text, key files, PuTTY .ppk
internal/transfer       upload/download over SFTP, with a shell fallback
internal/term           VT emulator wrapper (vt10x) + color palette
internal/ui             Gio screens: connect form, host key overlay, terminal
```

## Known limits (v1)

No scrollback (selection covers the visible screen only).

Files panel:

- Only regular files can be transferred, not folders.
- Uploads and downloads run as the SSH login user, also in a root shell.
  Only listing and editing work as root.
- Drag & drop needs macOS or Windows. Drag-out on Windows is built but has
  not been tested on a real machine yet.
- It needs `/bin/sh` and either `/proc` or `lsof` on the server. Otherwise it
  shows the home directory, with a note.
- Inside tmux/screen it shows the directory of your login shell.
- Root shells need `sudo` for the login user. A root shell entered with
  `su -` and the root password works only if the login user may also use
  `sudo`. Otherwise the panel lists as the login user.
- At most 5000 entries are listed.
