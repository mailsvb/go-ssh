[← Back to README](../README.md)

# Using go-ssh

## Connect screen

With **Store connection** on, a successful login is saved and shows up under
**Saved connections**. Enter an **Alias** to list it by that name instead of
`user@host:port`. To rename a saved connection, pick it, change the alias and
connect; an empty alias goes back to the address.

Errors, such as a failed login, show at the top of the window for a few
seconds. Where a setting can help, the message has a button that opens it.

The gear in the top right corner opens the settings:

- **Security**: the [encryption algorithms](configuration.md#encryption-algorithms)
  offered to servers, and the [app password](configuration.md#the-app-password)
- **Sync**: [syncing connections](sync.md) with other devices
- **MCP server**: letting [AI agents](mcp.md) use your open sessions (not on
  phones and tablets)

### Operating system icons

An icon in front of a saved connection shows what the server runs: Debian,
Ubuntu, SUSE, Arch and about 25 other distributions, plus FreeBSD and macOS.
The same icon is on the tab of an open session.

go-ssh looks this up in the background on every connect, by reading
`/etc/os-release` in a hidden session, and stores the result with the
connection. So a connection has no icon before its first connect, and the icon
follows when a server is reinstalled. If the server does not answer, the last
known icon stays.

- A distribution go-ssh does not know shows the one it is based on, or else
  the Linux penguin.
- Oracle Linux and Amazon Linux also show the penguin: their logos may not be
  passed on freely.

## Tabs

Once a session is open, a tab bar runs along the top of the window. Each tab
shows `user@host` (plus `:port` when it is not 22), with the
[icon of the server's operating system](#operating-system-icons) in front.

- Click a tab to switch to it. Hidden sessions stay connected.
- The **+** at the end of the tabs opens the connect screen for another
  connection; click a tab to go back without connecting.
- Hover a tab and click its **×** to disconnect that session.
- Right-click a tab for its menu:
  - **Setup SSH login** (password sessions only, see
    [SSH keys](ssh-keys.md#setup-ssh-login))
  - **Download history**: saves everything the session printed (the whole
    scrollback and the screen) as a plain text file; a save dialog asks
    where. Colors are dropped and lines that wrapped are joined again.
  - **Close session**: same as the **×**.

When a shell exits, its tab closes and a short note appears on the right of
the tab bar. Closing the last tab returns to the connect screen.

The [Files panel](files-panel.md) of a hidden tab pauses and catches up when
you switch back.

## Running in the background

On macOS and Windows, closing the window does not end go-ssh. Sessions,
transfers, sync and the [MCP server](mcp.md) go on, and the app stays
unlocked. While it runs, go-ssh has an icon in the menu bar (macOS) or the
notification area of the taskbar (Windows):

- Click the icon to open the window again.
- Right-click it (macOS: also Ctrl+click) for its menu:
  - **Open**: opens the window.
  - **Connect**: lists the saved connections. Picking one opens the window and
    connects in a new tab. If no password or key is saved, the connect screen
    asks for it. The list is there once go-ssh is unlocked.
  - **Exit**: ends go-ssh with all its sessions, without asking.

On macOS the Dock icon stays as well. Clicking it opens the window, and its
menu has **Open** and **Connect** too. ⌘Q ends go-ssh like **Exit**.

On Windows, starting go-ssh again opens the window of the running one. Windows
11 puts new icons behind the **^** of the taskbar; drag the icon next to the
clock to keep it in view.

## Scrollback

Everything that scrolls off the top of the screen is kept. Scroll back with
the mouse wheel or trackpad, the scrollbar, or Shift+PgUp/PgDn (Shift+Home
and Shift+End jump to the oldest line and back to the live screen). Long
histories are moved from memory to a temporary file, so they cost little
RAM. Full-screen programs such as `vim` or `less` (the alternate screen)
have no scrollback of their own.

When the window or the file panel changes the width of the terminal, the text
on the screen and in the scrollback wraps anew: long lines go on in the next
row when there is less room and are joined again when there is more. Output
that a command laid out in columns for a wider screen looks broken up while
the terminal is narrow. Full-screen programs redraw themselves instead.

## Keyboard

| Keys | Sent to the shell |
|---|---|
| Ctrl+A…Z | control characters (Ctrl+C = interrupt) |
| Arrows, Home/End, PgUp/PgDn, Del, F1–F12 | xterm sequences |
| Shift+PgUp/PgDn, Shift+Home/End | scroll the history (not sent) |
| Cmd+V (macOS) / Ctrl+Shift+V (Windows) | paste clipboard |
| Right-click | paste clipboard |

Pasted text never ends with Return: trailing line breaks are dropped, so a
command lands at the prompt and waits for you to press Return.

Pastes with more than one line open a **Review paste** window first. Long
lines are not wrapped; scroll sideways with the trackpad, Shift+wheel or the
scrollbar. Edit the text if needed, then **Send** (⌘↵ / Ctrl+↵) runs every
line one after another, or **Cancel** (Esc) discards it.

Option (macOS) and AltGr (Windows) compose characters as usual; dead keys work.

## Mouse

Click and drag to mark text. Double-click marks the word under the pointer,
up to the nearest space on either side, so a path or URL is marked whole.
Triple-click marks the whole line up to its last character; if the shell
marks its prompt (see below), the line starts right after the prompt.
A line that is longer than the window and wraps onto the next rows counts as
one line, and it is copied without line breaks where it wrapped.

To mark more than fits on the screen, keep the button pressed and move the
pointer above the first or below the last row: the terminal scrolls in that
direction and the selection grows with it, until you move back, release the
button or reach the end. The further out the pointer is, the faster it
scrolls. Scrolling with the wheel or trackpad while the button is pressed
extends the selection as well.

When you release the button, a **Copy selected** menu appears next to the
selection; click it to copy the text to the clipboard.

Hold Ctrl (Ctrl or Cmd on macOS) while dragging or clicking to add more
text to the selection. The menu opens again and copies all pieces, joined by
line breaks, in the order you marked them. The selection stays on its text
when you scroll, so the pieces can come from different parts of the history.
Clicking elsewhere, typing or resizing the terminal clears it.

### Leaving out the prompt

The server does not tell go-ssh where the prompt ends unless the shell sends
a marker for it (OSC 133;B). Without it, triple-click marks the line from its
first column, prompt included. To add the marker, put this line at the end of
the shell's startup file on the server:

- bash, in `~/.bashrc`: `PS1="\[\e]133;A\a\]$PS1\[\e]133;B\a\]"`
- zsh, in `~/.zshrc`: `PS1+=$'%{\e]133;B\a%}'`

(The bash line also marks the start of the prompt: without it, bash 3.2, the
version macOS ships, garbles typing after a prompt longer than the window is
wide.)

Shells and prompt themes that already send OSC 133 work without this. The
marker does not reach go-ssh from a shell inside tmux or screen, and a theme
that rebuilds `PS1` before every prompt drops a line added this way; add the
marker in the theme's own settings instead.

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
