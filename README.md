<img src="assets/logo.svg" alt="go-ssh logo" width="128">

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

Targets: macOS arm64 and Windows x86_64, plus iOS and Android (untested on
devices yet, see [Phones and tablets](#phones-and-tablets)).

```bash
make mac       # dist/go-ssh-darwin-arm64
make mac-app   # dist/go-ssh.app (bundle around the arm64 binary)
make windows   # dist/go-ssh-windows-amd64.exe (cross-compiles from macOS)
make ios-sim   # dist/ios-sim/go-ssh.app for the iOS Simulator (Apple Silicon)
make ios       # dist/ios/go-ssh.app + dist/go-ssh.ipa, signed for an iPhone
make ios-install DEVICE="<iPhone>"  # install and start it (see Sideloading)
make android   # dist/go-ssh.apk (needs ANDROID_HOME with an NDK)
make icons     # regenerate the app icons from assets/*.svg
make test
make run
```

Requires Go 1.27+. The macOS build needs Xcode command line tools (cgo).

### App icon

The logo lives in `assets/logo.svg` (desktop, rounded tile) and
`assets/logo-mobile.svg` (full-bleed; iOS and Android round the corners
themselves). `make icons` renders everything the builds use from them and
needs `rsvg-convert` (`brew install librsvg`) and macOS `iconutil`:

- `assets/appicon.png`, `assets/appicon-mobile.png`: 1024 px renders; gogio
  takes the mobile one for `make android`
- `packaging/macos/AppIcon.icns`: the icon of `go-ssh.app`
- `packaging/ios/Assets.xcassets`: the asset catalog for `make ios` and
  `make ios-sim`
- `rsrc_windows_amd64.syso`, `rsrc_windows_arm64.syso`: Windows icon and
  version resources, linked by `go build` on its own

The generated files are committed, so the builds themselves need none of
these tools. The bare `dist/go-ssh-darwin-arm64` binary carries no icon:
a plain macOS executable has no place for one, so use `make mac-app`.

### Sideloading onto an iPhone

The mobile bundle ID is `APPID` in the Makefile (`de.bsgl.gossh`). A free
Apple ID (Xcode's "Personal Team") is enough, with Apple's limits: its
profiles expire after 7 days, and a device takes at most 3 such apps.

Once:

1. Connect the iPhone to the Mac and trust the Mac on the phone. Turn on
   Settings › Privacy & Security › Developer Mode; the phone restarts. (The
   switch shows up only after the phone has been connected to Xcode.)
2. Get a provisioning profile for the bundle ID. In Xcode, create a
   throwaway project (File › New › Project › iOS › App) with Bundle
   Identifier `de.bsgl.gossh` and your Personal Team, choose the iPhone as
   run destination and press Run once. Xcode registers the phone and stores
   the profile in `~/Library/Developer/Xcode/UserData/Provisioning Profiles`.
   Keep the project for renewals.

Then:

```bash
make ios
xcrun devicectl list devices          # the iPhone's name or UDID
make ios-install DEVICE="<name or UDID>"
```

`make ios` signs with `packaging/ios/sign.sh`, which picks the newest
matching profile and prints when it expires. On the first start the phone
refuses the app: trust the developer under Settings › General › VPN & Device
Management, then start it again.

Every 7 days the app stops opening: press Run on the throwaway project to
renew the profile, then `make ios ios-install DEVICE=…` again. The app's
data (config, keys) stays across reinstalls.

`dist/go-ssh.ipa` holds the same signed app, for other sideloading tools.

## config.yaml

Lookup order:

1. `config.yaml` next to the executable, if it exists (portable mode; for the
   `.app` bundle that is `go-ssh.app/Contents/MacOS/`)
2. otherwise the user config dir:
   - macOS: `~/Library/Application Support/go-ssh/config.yaml`
   - Windows: `%AppData%\go-ssh\config.yaml`
   - iOS and Android: inside the app's own storage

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

## Syncing connections

The stored connections can be kept in step across devices through a file on a
[go-fs](https://github.com/mailsvb/go-fs) server. The file is encrypted on the
device with a passphrase (scrypt and XChaCha20-Poly1305), so the server only
ever holds ciphertext. Every device must use the same URL, token and
passphrase.

Setup:

1. On go-fs, enable HTTPS and create a token in the admin interface (TOKENS
   tab) that may reach `^/go-ssh/` and may create and overwrite files. go-fs
   must send `ETag` and honour `If-Match` on plain HTTP PUTs; an older go-fs
   is refused.
2. In go-ssh, press **Set up** at the foot of the connect screen. Enter the
   file URL (for example `https://fs.example/go-ssh/config.sync`), the token
   and a passphrase. For a self-signed certificate, enter its SHA-256
   fingerprint as well; the certificate is then checked by that fingerprint
   alone. Plain `http` is only accepted for `localhost`.

go-ssh syncs at startup and after every saved connection. **Sync now** pulls
changes made on other devices. Changes are merged per connection and per field.
For example, a host key pinned on one device and a password changed on another
both survive. If two devices changed the same field, this device's value is kept
and the status line says so. A connection deleted on one device (by editing
`config.yaml`) is deleted everywhere, unless another device changed it
meanwhile. Writes use `If-Match`, so two devices saving at once never overwrite
each other: the later one merges again and retries.

The settings are stored in `config.yaml` and are never uploaded:

```yaml
sync:
  url: https://fs.example/go-ssh/config.sync
  token: …                    # go-fs bearer token; plain text
  passphrase: …               # encrypts the synced file; plain text
  cert_sha256: …              # optional, for a self-signed certificate
```

Next to `config.yaml`, `sync-state.yaml` holds the connections as last synced
(with their secrets, mode `0600`). The next merge uses it to tell changes from
deletions. A wrong passphrase stops the sync with an error, and nothing is
uploaded. To change the passphrase, point every device at a new file URL.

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

## Phones and tablets

On iOS and Android:

- Tap the terminal to bring up the keyboard. A key bar above it adds Esc,
  Tab, Ctrl, arrows, `| ~ / -`, PgUp/PgDn and Paste. Ctrl stays on for the
  next key or letter (Ctrl, then `c` sends Ctrl+C).
- Drag a finger over the terminal to scroll back; hold a finger on a row to
  select it and get the **Copy selected** menu.
- Hold a finger on a tab for its menu.
- The files panel covers the terminal on narrow screens; close it to get
  back. Upload, download, key files and saved history go through the system
  file picker, one file at a time. There is no drag and drop.
- iOS suspends apps in the background, which ends their SSH sessions.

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

All hidden sessions of a tab (Files panel checks, SFTP, editors, transfers)
share one connection with the terminal. go-ssh keeps at most 8 of them open
at once, below OpenSSH's default limit of 10 sessions per connection
(`MaxSessions`). If a server allows fewer, go-ssh notices the refusal,
lowers its own limit and waits for a free session instead of failing.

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
in its hidden sessions. It follows the root shell's directory, every file
there can be edited, and uploads and downloads run as root too. The panel
header, the editor and root transfers show a **root** badge.

A hidden session cannot share the terminal's root rights: every SSH
session starts as the login user. So go-ssh becomes root on its own, with
`sudo`:

- It starts the server's `sftp-server` through `sudo` once and uses that
  root SFTP session for listing, editing and transfers. The program is
  taken from the `Subsystem sftp` line of `/etc/ssh/sshd_config` (and
  `sshd_config.d`), or from the usual places (`/usr/lib/openssh`,
  `/usr/libexec/openssh`, `/usr/lib/ssh`, `/usr/libexec`, …).
- Without an `sftp-server` program (for example `internal-sftp` only), it
  falls back to shell commands through `sudo` for each action.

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
- On Linux with root SFTP, the 2-second directory check needs no `sudo`:
  the root shell is found as the login user, and its directory is read
  from `/proc` over the root SFTP session. So `sudo` shows up in the
  server's auth log once, when root access starts. On other servers (macOS,
  BSD) or with the shell fallback, each check runs through `sudo` and shows
  up in the auth log.
- Uploading as root keeps the owner and group of a file you replace; a new
  file gets the owner and group of its folder, not root's.
- A short `sudo command` (not a shell) does not switch the panel to root.

## Layout

```
main.go                 window setup (starts maximized)
internal/config         config.yaml load/save/path resolution
internal/conn           one connection's services: shell, exec, file access,
                        root through sudo (root SFTP), channel budget
internal/hostkey        fingerprints and randomart
internal/keylogin       key login check, add/remove keys in authorized_keys
internal/native         native dialogs and file drag & drop (macOS, Windows),
                        document pickers (iOS, Android)
internal/remotefs       shell cwd detection and directory listing (files panel)
internal/sshclient      dial, auth, host key callback, PTY shell, pipes
internal/sshclient/sshtest  in-process SSH server for tests
internal/sshkey         private keys: pasted OpenSSH text, key files, PuTTY .ppk
internal/transfer       upload/download over SFTP, with a shell fallback
internal/term           VT emulator wrapper (vt10x) + color palette
internal/ui             Gio screens: connect form, host key overlay, terminal
```

## Known limits (v1)

No scrollback (selection covers the visible screen only).

Files panel:

- Only regular files can be transferred, not folders.
- Drag & drop needs macOS or Windows. Drag-out on Windows is built but has
  not been tested on a real machine yet.
- It needs `/bin/sh` and either `/proc` or `lsof` on the server. Otherwise it
  shows the home directory, with a note.
- Inside tmux/screen it shows the directory of your login shell.
- Root shells need `sudo` for the login user. A root shell entered with
  `su -` and the root password works only if the login user may also use
  `sudo`. Otherwise the panel lists as the login user.
- At most 5000 entries are listed.
