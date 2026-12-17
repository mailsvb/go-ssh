package ui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"go-ssh/internal/conn"
	"go-ssh/internal/transfer"
)

var iconEdit, _ = widget.NewIcon(icons.EditorModeEdit)

const (
	editMaxSize = 1 << 20          // larger files can only be downloaded
	editTimeout = 60 * time.Second // per load or save
)

// errNotText is returned for files that are not UTF-8 text.
var errNotText = errors.New("not a text file")

type editorState int

const (
	edLoading editorState = iota
	edReady
	edFailed
)

// editorAsk is the question shown in the editor's footer, if any.
type editorAsk int

const (
	askNone      editorAsk = iota
	askDiscard             // close with unsaved changes
	askOverwrite           // the file changed on the server since loading
)

// fileEditor is the overlay that edits one remote text file. It is owned
// by the UI goroutine; loading and saving run in the background and report
// back through post.
type fileEditor struct {
	codeEditor
	path, name string
	openFS     func(context.Context) (transfer.RemoteFS, error)
	asRoot     bool // works as root through sudo
	post       func(func())
	ctx        context.Context
	cancel     context.CancelFunc

	state   editorState
	loadErr string
	orig    string // text as last loaded or saved, "\n" line ends
	origRaw []byte // the file's bytes as last loaded or saved
	crlf    bool   // the file uses "\r\n" line ends
	txt     string // the editor's text, updated on changes
	lines   int

	saving    bool
	status    string
	statusErr bool
	ask       editorAsk
	focused   bool // focus was set for the current state

	saveBtn, closeBtn, yesBtn, noBtn, block widget.Clickable
}

// newFileEditor starts loading the remote file p through the file system
// openFS returns; asRoot marks that it works as root. Its work stops when
// parent is cancelled (the session closed) or the editor is closed. A lost
// connection does not close the editor; see fileEditor.rebind.
func newFileEditor(a *App, openFS func(context.Context) (transfer.RemoteFS, error), asRoot bool, parent context.Context, p string) *fileEditor {
	ctx, cancel := context.WithCancel(parent)
	fe := &fileEditor{path: p, name: path.Base(p), openFS: openFS, asRoot: asRoot, post: a.post, ctx: ctx, cancel: cancel}
	fe.editor.SingleLine = false
	fe.editor.Submit = false
	go fe.load(openFS)
	return fe
}

// rebind lets the editor save through a new connection.
func (fe *fileEditor) rebind(cn *conn.Conn) {
	fe.openFS = cn.FS
	if fe.asRoot {
		fe.openFS = cn.Root().FS
	}
}

func (fe *fileEditor) load(openFS func(context.Context) (transfer.RemoteFS, error)) {
	data, err := fe.fetch(openFS)
	var txt string
	var crlf bool
	if err == nil {
		txt, crlf, err = decodeEditable(data)
	}
	fe.post(func() {
		if fe.ctx.Err() != nil {
			return
		}
		if err != nil {
			fe.state, fe.loadErr = edFailed, describeEditError(err)
			return
		}
		fe.state, fe.orig, fe.origRaw, fe.crlf = edReady, txt, data, crlf
		fe.editor.SetText(txt)
		fe.setText(txt)
		fe.focused = false
	})
}

func (fe *fileEditor) fetch(openFS func(context.Context) (transfer.RemoteFS, error)) ([]byte, error) {
	ctx, cancel := context.WithTimeout(fe.ctx, editTimeout)
	defer cancel()
	fs, err := openFS(ctx)
	if err != nil {
		return nil, err
	}
	info, err := fs.Stat(ctx, fe.path)
	switch {
	case err != nil:
		return nil, err
	case !info.Exists:
		return nil, os.ErrNotExist
	case info.IsDir:
		return nil, errors.New("is a folder")
	case info.Size > editMaxSize:
		return nil, transfer.ErrTooLarge
	}
	return transfer.ReadFile(ctx, fs, fe.path, editMaxSize)
}

// save writes the editor's text to the file. Unless force is set it first
// checks that the file was not changed on the server since it was loaded.
func (fe *fileEditor) save(force bool) {
	if fe.saving || fe.state != edReady {
		return
	}
	txt := fe.txt
	data := encodeEditable(txt, fe.crlf)
	base, openFS := fe.origRaw, fe.openFS
	fe.saving, fe.status, fe.statusErr, fe.ask = true, "", false, askNone
	go func() {
		ctx, cancel := context.WithTimeout(fe.ctx, editTimeout)
		defer cancel()
		changed := false
		fs, err := openFS(ctx)
		if err == nil && !force {
			cur, rerr := transfer.ReadFile(ctx, fs, fe.path, editMaxSize)
			switch {
			case rerr == nil:
				changed = !bytes.Equal(cur, base)
			case errors.Is(rerr, transfer.ErrTooLarge), errors.Is(rerr, os.ErrNotExist):
				changed = true
			default:
				err = rerr
			}
		}
		if err == nil && !changed {
			err = transfer.WriteFile(ctx, fs, fe.path, data)
		}
		fe.post(func() {
			fe.saving = false
			if fe.ctx.Err() != nil {
				return
			}
			switch {
			case fe.asRoot && errors.Is(err, conn.ErrSudoPassword):
				fe.status, fe.statusErr = "Saving failed: sudo is locked. Copy your text, open a root shell again and reopen the file.", true
			case err != nil:
				fe.status, fe.statusErr = "Saving failed: "+transfer.Describe(err), true
			case changed:
				fe.ask = askOverwrite
			default:
				fe.orig, fe.origRaw = txt, data
				fe.status = "Saved"
			}
		})
	}()
}

func (fe *fileEditor) close() { fe.cancel() }

func (fe *fileEditor) setText(txt string) {
	fe.txt, fe.lines = txt, strings.Count(txt, "\n")+1
}

func (fe *fileEditor) modified() bool { return fe.state == edReady && fe.txt != fe.orig }

// requestClose closes the editor unless there are unsaved changes, which
// it asks about first. It reports whether the editor is done.
func (fe *fileEditor) requestClose() bool {
	if fe.modified() {
		fe.ask = askDiscard
		return false
	}
	return true
}

// layout draws the editor over the whole area and reports whether it was
// closed.
func (fe *fileEditor) layout(gtx layout.Context, th *material.Theme) (done bool) {
	for {
		ev, ok := gtx.Event(
			key.Filter{Name: key.NameEscape},
			key.Filter{Name: "S", Required: key.ModShortcut},
			key.Filter{Focus: &fe.editor, Name: key.NameTab, Optional: key.ModShift},
		)
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		switch e.Name {
		case key.NameEscape:
			if fe.ask != askNone {
				fe.ask = askNone
			} else if fe.requestClose() {
				return true
			}
		case "S":
			fe.save(false)
		case key.NameTab:
			if !e.Modifiers.Contain(key.ModShift) {
				fe.editor.Insert("\t")
			}
		}
	}
	switch fe.ask {
	case askDiscard:
		if fe.yesBtn.Clicked(gtx) {
			return true
		}
	case askOverwrite:
		if fe.yesBtn.Clicked(gtx) {
			fe.save(true)
		}
	}
	if fe.noBtn.Clicked(gtx) {
		fe.ask = askNone
	}
	if fe.closeBtn.Clicked(gtx) && fe.requestClose() {
		return true
	}
	if fe.saveBtn.Clicked(gtx) {
		fe.save(false)
	}
	for {
		ev, ok := fe.editor.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.ChangeEvent); ok {
			fe.setText(fe.editor.Text())
			if !fe.statusErr {
				fe.status = ""
			}
		}
	}
	if !fe.focused {
		fe.focused = true
		// While loading, nothing takes the keyboard: keys must not reach
		// the shell behind the overlay.
		var tag any
		if fe.state == edReady {
			tag = &fe.editor
		}
		gtx.Execute(key.FocusCmd{Tag: tag})
	}

	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, colScrim, clip.Rect{Max: size}.Op())
	fe.block.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: size}
	})
	layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		margin := gtx.Dp(32)
		width := max(min(gtx.Dp(1400), size.X-2*margin), 1)
		height := max(min(gtx.Dp(1000), size.Y-2*margin), 1)
		gtx.Constraints = layout.Exact(image.Pt(width, height))
		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(28).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return fe.content(gtx, th)
		})
		call := m.Stop()
		shadow(gtx, dims.Size, 20)
		fillRRect(gtx, dims.Size, 20, colSurface)
		strokeRRect(gtx, dims.Size, 20, 1, colBorder)
		call.Add(gtx.Ops)
		return dims
	})
	return false
}

func (fe *fileEditor) content(gtx layout.Context, th *material.Theme) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return fe.layoutHeader(gtx, th) }),
		vspace(18),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			border := colBorder
			if gtx.Focused(&fe.editor) {
				border = colAccent
			}
			gtx.Constraints.Min = gtx.Constraints.Max
			return surface(gtx, colBg, border, 12, layout.Inset{Top: 12, Bottom: 6, Left: 12, Right: 12},
				func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min = gtx.Constraints.Max
					return fe.layoutBody(gtx, th)
				})
		}),
		vspace(22),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return fe.layoutFooter(gtx, th) }),
	)
}

func (fe *fileEditor) layoutHeader(gtx layout.Context, th *material.Theme) layout.Dimensions {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return badgeIcon(gtx, iconEdit, colAccent)
		}),
		hspace(16),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := label(th, 22, colText, printable(fe.name))
					l.Font.Weight = font.Bold
					l.MaxLines = 1
					l.Truncator = "…"
					return l.Layout(gtx)
				}),
				vspace(2),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					l := monoLabel(th, 14, colMuted, printable(fe.path))
					l.MaxLines = 1
					l.Truncator = "…"
					return l.Layout(gtx)
				}),
			)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if !fe.asRoot {
				return layout.Dimensions{}
			}
			return layout.Inset{Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return chip(gtx, th, "root", colDanger)
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			switch {
			case fe.state != edReady:
				return layout.Dimensions{}
			case fe.modified():
				return chip(gtx, th, "Modified", colAccent)
			}
			n := strconv.Itoa(fe.lines) + " lines"
			if fe.lines == 1 {
				n = "1 line"
			}
			return chip(gtx, th, n, colMuted)
		}),
	)
}

func (fe *fileEditor) layoutBody(gtx layout.Context, th *material.Theme) layout.Dimensions {
	switch fe.state {
	case edLoading:
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions { return spinner(gtx, gtx.Dp(24), colAccent) }),
				vspace(10),
				layout.Rigid(label(th, 13, colMuted, "Loading …").Layout),
			)
		})
	case edFailed:
		return layout.Inset{Top: 8, Left: 4, Right: 4}.Layout(gtx, label(th, 14, colDanger, fe.loadErr).Layout)
	}
	return fe.codeEditor.layout(gtx, th, fe.txt, "Empty file")
}

func (fe *fileEditor) layoutFooter(gtx layout.Context, th *material.Theme) layout.Dimensions {
	shortcut := "Ctrl+S"
	if runtime.GOOS == "darwin" {
		shortcut = "⌘S"
	}
	msg, msgCol := shortcut+" save  ·  Esc close", colMuted
	switch {
	case fe.ask == askDiscard:
		msg, msgCol = "Discard your unsaved changes?", colText
	case fe.ask == askOverwrite:
		msg, msgCol = "The file was changed on the server since it was opened.", colText
	case fe.saving:
		msg = "Saving …"
	case fe.status != "":
		msg, msgCol = fe.status, colSuccess
		if fe.statusErr {
			msgCol = colDanger
		}
	case fe.state != edReady:
		msg = "Esc close"
	}
	children := []layout.FlexChild{
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			l := label(th, 13, msgCol, msg)
			l.MaxLines = 2
			l.Truncator = "…"
			return l.Layout(gtx)
		}),
		hspace(16),
	}
	btn := func(c *widget.Clickable, kind buttonKind, txt string, enabled bool) layout.FlexChild {
		return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if !enabled {
				gtx = gtx.Disabled()
			}
			return button(gtx, th, c, kind, txt)
		})
	}
	switch fe.ask {
	case askDiscard:
		children = append(children, btn(&fe.noBtn, btnGhost, "Keep editing", true), hspace(10),
			btn(&fe.yesBtn, btnDanger, "Discard", true))
	case askOverwrite:
		children = append(children, btn(&fe.noBtn, btnGhost, "Cancel", true), hspace(10),
			btn(&fe.yesBtn, btnDanger, "Overwrite", true))
	default:
		children = append(children, btn(&fe.closeBtn, btnGhost, "Close", true))
		if fe.state == edReady {
			children = append(children, hspace(10), btn(&fe.saveBtn, btnPrimary, "Save", fe.modified() && !fe.saving))
		}
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

// decodeEditable checks that data is UTF-8 text and returns it with "\n"
// line ends; crlf reports that most lines ended in "\r\n".
func decodeEditable(data []byte) (txt string, crlf bool, err error) {
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", false, errNotText
	}
	n, rn := bytes.Count(data, []byte("\n")), bytes.Count(data, []byte("\r\n"))
	if rn > 0 && 2*rn >= n {
		return strings.ReplaceAll(string(data), "\r\n", "\n"), true, nil
	}
	return string(data), false, nil
}

// encodeEditable turns the editor's text back into file content.
func encodeEditable(txt string, crlf bool) []byte {
	if crlf {
		txt = strings.ReplaceAll(txt, "\n", "\r\n")
	}
	return []byte(txt)
}

func describeEditError(err error) string {
	switch {
	case errors.Is(err, transfer.ErrTooLarge):
		return "This file is larger than 1 MB and cannot be edited here. Download it instead."
	case errors.Is(err, errNotText):
		return "This is not a UTF-8 text file and cannot be edited here. Download it instead."
	}
	return "Cannot open the file: " + transfer.Describe(err)
}
