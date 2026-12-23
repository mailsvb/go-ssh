<div align="center">

<img src="assets/logo.svg" alt="go-ssh logo" width="128">

# go-ssh

**A fast, native SSH client with a built-in file manager, for desktop and mobile.**<br>
Written in Go with [Gio](https://gioui.org).

![Go 1.27+](https://img.shields.io/badge/go-1.27%2B-00ADD8?logo=go&logoColor=white)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%C2%B7%20Windows%20%C2%B7%20iOS%20%C2%B7%20Android-7aa2f7)
![Version](https://img.shields.io/badge/version-0.1.0-9ece6a)

[Features](#what-it-can-do) · [Platforms](#where-it-runs) · [Use cases](#use-cases) · [Quick start](#quick-start) · [Docs](#documentation)

</div>

---

## Why go-ssh

- **Shell and files in one window.** A real terminal on the left, a Files
  panel on the right that follows your `cd`. No second app for SFTP.
- **Nothing to install on the server.** Plain SSH, plus SFTP or `/bin/sh`.
  No agents, no daemons, no plugins.
- **One app, every device.** The same client on your Mac, your Windows box,
  your iPhone and your Android phone, with connections synced between them.
- **Your secrets stay yours.** Stored connections are encrypted with your
  app password, on disk and in sync; the sync server only ever sees
  ciphertext.

## Where it runs

| Platform | Build | Status |
|---|---|---|
| 🍎 **macOS** (Apple Silicon) | `.app` bundle or bare binary | ✅ Primary platform |
| 🪟 **Windows** x64 | `.exe`, cross-compiled from macOS | ✅ Supported (drag-out untested) |
| 📱 **iPhone / iPad** (iOS 15+) | sideloaded `.ipa`, Simulator build | 🧪 Experimental |
| 🤖 **Android** (9+/API 28, arm64 & x86_64) | `.apk` | 🧪 Experimental |

**On the other end:** any SSH server. The Files panel works best on Linux
(`/proc`) and also on macOS and BSD (`lsof`). Linux desktops are not a build
target yet.

## What it can do

#### 🖥 A terminal that feels native
xterm-256color shell that follows window resizes · one tab per session, all
staying connected · lost connections keep their tab and reconnect by
themselves · scrollback with wheel, scrollbar and Shift+PgUp ·
click-drag, double-click for a word, triple-click for the line after the
prompt, with Ctrl/Cmd to collect several pieces · multi-line pastes open a
review window before anything runs ·
download a session's whole history as a text file · runs on in the menu bar
or notification area when you close the window, with a menu that connects to
any saved server.

#### 🔌 Serial consoles too
Open a terminal on a USB-to-serial converter, stored and started like an SSH
connection · connected devices are found by themselves · sessions go on after
replugging · on macOS also FTDI converters the system has no driver for.
macOS and Windows only.

#### 📁 A Files panel that follows your shell
Lists the shell's current directory and tracks every `cd`, without typing a
thing into your shell · drag files in to upload, drag rows out to download ·
Replace / Keep both / Skip on conflicts · SFTP, with a `cat`/`mv` fallback for
servers without it · cancelled transfers leave nothing behind.

#### ✏️ Edit remote files in place
Open text files up to 1 MB in a built-in editor and save with ⌘S / Ctrl+S.
Files are written in place, so owner, group, permissions, links and ACLs stay
exactly as they were. go-ssh warns if the file changed on the server meanwhile.

#### 🔐 Root without friction
Type `sudo -i` in the terminal and the Files panel becomes root too: listing,
editing and transfers run through a root SFTP session via `sudo`. The sudo
password lives in memory only, never on disk.

#### 🔑 Keys made easy
Log in with OpenSSH, PEM or PuTTY `.ppk` keys (Ed25519, RSA, ECDSA). Paste a
key or pick a file. On a password session, **Setup SSH login** generates an
Ed25519 key, installs it on the server, tests it, and switches the connection
over, all in one click.

#### 🛡 Trust on first use
A host-key overlay on first connect (SHA256 fingerprint grid, MD5, OpenSSH
randomart). Accepted keys are pinned, and a changed key raises a clear warning.

#### 🔄 Sync across devices
Keep saved connections in step through a file on a
[go-fs](https://github.com/mailsvb/go-fs) server. End-to-end encrypted
(scrypt + XChaCha20-Poly1305) and merged per connection and per field, so
edits on two devices both survive.

#### 🤖 Let AI agents help
An optional [MCP server](docs/mcp.md) lets agents run commands in your open
sessions, right in the terminal where you can watch, and upload or download
files. They do not get your stored passwords or keys. Off by default.

#### 📱 Built for touch, too
On phones and tablets a key bar adds Esc, Tab, Ctrl, arrows and Paste. Swipe
to scroll back, long-press to select, and use the system file picker for
uploads and downloads.

## Use cases

**🔧 Fix a config on a server.** `ssh` in, `sudo -i`, `cd /etc/nginx`. The Files
panel follows; click the pencil on `nginx.conf`, edit, save. The file keeps its
owner and mode, no `sudoedit` dance needed.

**📦 Ship a build to a box.** Drag the tarball from Finder or Explorer onto the
Files panel. It lands in whatever directory your shell is in. No `scp` command
to remember.

**🗝 Move a server from passwords to keys.** Log in once with the password,
right-click the tab, choose **Setup SSH login**. Next time, go-ssh uses the
key.

**🚨 On call from your phone.** Your connections are already there, synced from
the laptop. The key bar gives you Ctrl+C and arrows; the Files panel lets you
grab a log file.

**🗂 Juggle a fleet.** One tab per host, each with its own Files panel. Export
a session's history for your incident notes.

## Quick start

### Install on macOS

Download `go-ssh-<version>-macos-arm64.dmg` from
[Releases](https://github.com/mailsvb/go-ssh/releases), open it and drag
**go-ssh** onto **Applications**.

The app is signed with a self-signed certificate, not by Apple, so macOS
blocks it on the first launch: open **System Settings › Privacy & Security**
and click **Open Anyway** next to go-ssh. Or clear the download mark once:

```bash
xattr -dr com.apple.quarantine /Applications/go-ssh.app
```

Updates replace the app in place. Since every release carries the same
signature, macOS keeps its file and network permissions across updates.

### Install on Windows

Download `go-ssh-<version>-windows-amd64.exe` from
[Releases](https://github.com/mailsvb/go-ssh/releases) and run it; there is
no installer. The .exe is not code-signed, so SmartScreen may show "Windows
protected your PC" on the first start: click **More info › Run anyway**.
To update, put the new .exe in place of the old one.

### Build from source

Requires **Go 1.27+**. The macOS build also needs the Xcode command line tools.

```bash
git clone https://github.com/mailsvb/go-ssh.git && cd go-ssh
```

```bash
make mac-app   # → dist/go-ssh.app
```

```bash
make windows   # → dist/go-ssh-windows-amd64.exe
```

```bash
make run       # run straight from source
```

iOS, Android and the app icons are covered in the [build guide](docs/building.md).

## Documentation

| Guide | What's inside |
|---|---|
| [Building](docs/building.md) | All `make` targets, app icons, releases, sideloading onto an iPhone |
| [Using go-ssh](docs/usage.md) | Tabs, scrollback, keyboard, mouse, phones and tablets |
| [Files panel](docs/files-panel.md) | Directory tracking, transfers, the editor, root shells |
| [SSH keys](docs/ssh-keys.md) | Key formats, key login, Setup SSH login |
| [Configuration](docs/configuration.md) | Where the encrypted config lives, the app password, migration, encryption algorithms |
| [Sync](docs/sync.md) | Setting up encrypted sync through go-fs |
| [MCP server](docs/mcp.md) | Letting AI agents use your open sessions |

> [!NOTE]
> Passwords, keys and key passphrases are stored in `config.enc`, encrypted
> with an app password you enter at every start (scrypt +
> XChaCha20-Poly1305). The same password encrypts the synced file. It cannot
> be recovered if you forget it.

## Project layout

```
main.go                 window setup (starts maximized)
internal/config         encrypted config load/save, path resolution, migration
internal/configsync     encrypted sync of connections through go-fs
internal/seal           password-based file encryption (scrypt, XChaCha20)
internal/conn           one connection's services: shell, commands typed into
                        it, exec, file access, root through sudo (root SFTP),
                        channel budget; registry of the open connections
internal/hostkey        fingerprints and randomart
internal/serial         serial devices: finding and opening them, FTDI over USB
internal/keylogin       key login check, add/remove keys in authorized_keys
internal/mcpserver      MCP server over HTTP for AI agents
internal/native         native dialogs and file drag & drop (macOS, Windows),
                        document pickers (iOS, Android)
internal/osicon         OS vendor logos as single-colour icons, and their generator
internal/osinfo         finds out which operating system the server runs
internal/remotefs       shell cwd detection and directory listing (files panel)
internal/sshclient      dial, auth, host key callback, PTY shell, pipes
internal/sshkey         private keys: pasted OpenSSH text, key files, PuTTY .ppk
internal/transfer       upload/download over SFTP, with a shell fallback
internal/term           VT emulator (vt10x), scrollback history, color palette
internal/ui             Gio screens: connect form, terminal, files panel, editor
```

## Known limits

- Only regular files can be transferred, not folders.
- Drag & drop is desktop-only (macOS, Windows); phones use the system file picker.
- The Files panel needs `/bin/sh` plus `/proc` or `lsof` on the server, shows
  the login shell's directory inside tmux/screen, and lists at most 5000 entries.
- Root mode needs `sudo` for the login user.
- iOS ends SSH sessions when the app goes to the background.
- Not supported: SSH agents, FIDO/security keys, DSA keys.

See the [Files panel](docs/files-panel.md#limits) and
[SSH keys](docs/ssh-keys.md#supported-keys) guides for details.
