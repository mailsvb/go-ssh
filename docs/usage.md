[← Back to README](../README.md)

# Using go-ssh

The gear in the top right corner of the connect screen chooses the
encryption algorithms offered to servers; see
[Configuration](configuration.md#encryption-algorithms).

## Tabs

Once a session is open, a tab bar runs along the top of the window. Each tab
shows `user@host` (plus `:port` when it is not 22).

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

## Scrollback

Everything that scrolls off the top of the screen is kept. Scroll back with
the mouse wheel or trackpad, the scrollbar, or Shift+PgUp/PgDn (Shift+Home
and Shift+End jump to the oldest line and back to the live screen). Long
histories are moved from memory to a temporary file, so they cost little
RAM. Full-screen programs such as `vim` or `less` (the alternate screen)
have no scrollback of their own.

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

Click and drag to mark text, double-click a row to mark its text, or
triple-click to mark it with its indentation. When you release the button, a
**Copy selected** menu appears next to the selection; click it to copy the
text to the clipboard.

Hold Ctrl (Ctrl or Cmd on macOS) while dragging or double-clicking to add more
text to the selection. The menu opens again and copies all pieces, joined by
line breaks, in the order you marked them. Clicking elsewhere, typing or
scrolling clears the selection, so scroll to the text first, then mark it.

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
