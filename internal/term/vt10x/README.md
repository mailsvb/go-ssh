Vendored copy of github.com/hinshun/vt10x (commit 5011da428d02, MIT, see LICENSE).

Local changes:

- No platform-specific files: the pty `ResizePty` helpers are dropped and
  `terminal.go` (from `vt_posix.go`) builds everywhere.
- Character width (`width.go`): wide runes (emoji, CJK) take two cells, a
  lead cell with `Width 2` and a continuation cell with `Width 0`; zero-width
  runes (combining marks, U+FE0F, U+200D) attach to the previous cell's
  `Comb` instead of taking a cell.
- Shell prompts (`width.go`, `str.go`): OSC 133;B flags the last cell of the
  prompt (`Glyph.PromptEnd`), so a selection can start after it. The other
  OSC 133 markers are ignored.
- Resizing (`reflow.go`): the main screen's text is wrapped anew instead of
  cut, and lines can be taken back from the scrollback (`WithScrollBack`).
  Upstream also set no tab stops beyond the original width.
