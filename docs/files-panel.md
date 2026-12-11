[← Back to README](../README.md)

# Files panel

The slim rail on the right edge of a session opens the **Files** panel. It
lists the shell's current directory like `ls -A`: folders first, then files,
with dot files dimmed. The panel is closed when a session starts.

## Following your shell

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

## Transferring files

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

## Editing files

Files you may write show a pencil button. It opens text files up to 1 MB
in an editor (⌘S / Ctrl+S saves). Saving writes the file in place (SFTP
truncate and write, or `cat > file`), never as a new file renamed over the
old one. So the file keeps its owner, group, permission bits, hard and
symbolic links, and ACLs. If the file changed on the server since it was
opened, go-ssh asks before overwriting it.

## Root shells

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

Details:

- go-ssh first tries `sudo -n` (no password), then the password you logged
  in with. If neither works, the panel asks for the sudo password. It is
  kept in memory for that session only, never written to the config file.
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

## Limits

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
