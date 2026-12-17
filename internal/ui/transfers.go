package ui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"go-ssh/internal/remotefs"
	"go-ssh/internal/transfer"
)

const (
	xferTick        = 100 * time.Millisecond // repaint while a transfer runs
	xferDoneLinger  = 4 * time.Second        // finished rows stay this long
	xferStatTimeout = 20 * time.Second
)

type xferState int

const (
	xferQueued xferState = iota
	xferRunning
	xferDone
	xferSkipped
	xferFailed
)

// xferBatch groups the files of one drop or dialog, so "apply to all"
// answers the remaining conflicts of the same batch.
type xferBatch struct {
	choice  conflictChoice
	decided bool
	left    int // jobs not yet started
}

// xferJob is one file to copy. Fields below the line are owned by the job
// goroutine while it runs and read by the UI only after it reported back.
type xferJob struct {
	up     bool
	name   string    // file name shown, and the target name
	local  string    // upload: source path; download: target path
	remote string    // upload: target folder; download: source path
	ask    bool      // check the target for an existing file first
	w      io.Writer // download: stream here instead of to local
	root   bool      // runs as root: the panel was in a root shell when queued
	batch  *xferBatch
	// onEnd, if set, is called from the job goroutine with the outcome.
	onEnd func(error)

	prog   *transfer.Progress
	ctx    context.Context
	cancel context.CancelFunc

	state xferState
	lost  bool // ended by a lost connection
	err   string
	ended time.Time

	cancelBtn widget.Clickable
}

// transfers is the queue of one session. It runs one job at a time and is
// owned by the UI goroutine.
type transfers struct {
	app  *App
	p    *filePanel
	ctx  context.Context
	jobs []*xferJob
	busy bool
}

func newTransfers(a *App, p *filePanel) *transfers {
	return &transfers{app: a, p: p, ctx: p.ctx}
}

// stop cancels every job. The connection closes its SFTP sessions itself.
func (t *transfers) stop() {
	for _, j := range t.jobs {
		if j.cancel != nil {
			j.cancel()
		}
	}
}

const xferLost = "connection lost"

// lost fails every job that has not ended, because the connection was lost.
func (t *transfers) lost() {
	for _, j := range t.jobs {
		switch j.state {
		case xferQueued:
			j.cancel()
			j.batch.left--
			j.state, j.err = xferFailed, xferLost
			if j.onEnd != nil {
				go j.onEnd(errors.New(xferLost))
			}
		case xferRunning:
			j.lost = true
			j.cancel()
		}
	}
}

// uploadPaths queues local files for upload into the remote folder dir.
func (t *transfers) uploadPaths(paths []string, dir string) {
	var skipped []string
	b := &xferBatch{}
	for _, lp := range paths {
		fi, err := os.Stat(lp)
		if err != nil || !fi.Mode().IsRegular() {
			skipped = append(skipped, filepath.Base(lp))
			continue
		}
		t.add(&xferJob{up: true, name: filepath.Base(lp), local: lp, remote: dir, ask: true, batch: b})
	}
	if len(skipped) > 0 {
		msg := "Skipped " + skipped[0]
		if len(skipped) > 1 {
			msg += " and " + strconv.Itoa(len(skipped)-1) + " more"
		}
		t.p.note(msg + ": only regular files can be uploaded.")
	}
}

// stream queues the remote file src to be written into w (a drag to
// Explorer reads it from the other end of a pipe). onEnd gets the outcome.
func (t *transfers) stream(src, name string, w io.Writer, onEnd func(error)) {
	t.add(&xferJob{name: name, remote: src, w: w, batch: &xferBatch{}, onEnd: onEnd})
}

// download queues the remote file src to the local path dst. ask checks
// for an existing dst first (a save dialog already asked).
func (t *transfers) download(src, dst string, ask bool, onEnd func(error)) {
	t.add(&xferJob{name: filepath.Base(dst), local: dst, remote: src, ask: ask, batch: &xferBatch{}, onEnd: onEnd})
}

func (t *transfers) add(j *xferJob) {
	j.prog = transfer.NewProgress()
	j.root = t.p.useSudo()
	j.ctx, j.cancel = context.WithCancel(t.ctx)
	j.batch.left++
	t.jobs = append(t.jobs, j)
	t.next()
}

// next starts the first queued job unless one is running.
func (t *transfers) next() {
	if t.busy {
		return
	}
	for _, j := range t.jobs {
		if j.state == xferQueued {
			t.busy = true
			j.state = xferRunning
			j.batch.left--
			go t.run(j)
			break
		}
	}
	t.app.w.Invalidate()
}

func (t *transfers) run(j *xferJob) {
	skipped, err := t.copy(j)
	if j.onEnd != nil {
		if skipped && err == nil {
			err = context.Canceled
		}
		j.onEnd(err)
	}
	t.app.post(func() { t.finish(j, skipped, err) })
}

func (t *transfers) copy(j *xferJob) (skipped bool, err error) {
	open := t.p.cn.FS
	if j.root {
		open = t.p.cn.Root().FS
	}
	fs, err := open(j.ctx)
	if err != nil {
		return false, err
	}
	if j.up {
		dst := path.Join(j.remote, j.name)
		if j.ask {
			sctx, cancel := context.WithTimeout(j.ctx, xferStatTimeout)
			info, err := fs.Stat(sctx, dst)
			cancel()
			if err != nil {
				return false, err
			}
			if info.Exists {
				exists := func(n string) bool {
					i, err := fs.Stat(j.ctx, path.Join(j.remote, n))
					return err != nil || i.Exists
				}
				name, ok := t.resolve(j, info.IsDir, exists)
				if !ok {
					return true, j.ctx.Err()
				}
				dst = path.Join(j.remote, name)
				t.app.post(func() { j.name = name })
			}
		}
		f, err := os.Open(j.local)
		if err != nil {
			return false, err
		}
		defer f.Close()
		size := int64(-1)
		if fi, err := f.Stat(); err == nil {
			size = fi.Size()
		}
		if j.root {
			return false, transfer.UploadKeepOwner(j.ctx, fs, f, size, dst, j.prog)
		}
		return false, transfer.Upload(j.ctx, fs, f, size, dst, j.prog)
	}

	if j.w != nil {
		err := transfer.Download(j.ctx, fs, j.remote, j.w, j.prog)
		if errors.Is(err, io.ErrClosedPipe) {
			err = context.Canceled // the reader went away: the drop was cancelled
		}
		return false, err
	}
	dst := j.local
	if j.ask {
		if fi, err := os.Lstat(dst); err == nil {
			dir := filepath.Dir(dst)
			exists := func(n string) bool {
				_, err := os.Lstat(filepath.Join(dir, n))
				return !errors.Is(err, os.ErrNotExist)
			}
			name, ok := t.resolve(j, fi.IsDir(), exists)
			if !ok {
				return true, j.ctx.Err()
			}
			dst = filepath.Join(dir, name)
			t.app.post(func() { j.name = name })
		}
	}
	return false, transfer.DownloadFile(j.ctx, fs, j.remote, dst, j.prog)
}

// resolve settles an existing target, asking the user unless the batch
// already has an answer for all. It returns the name to write to, or false
// to skip the file.
func (t *transfers) resolve(j *xferJob, isDir bool, exists func(string) bool) (string, bool) {
	where := j.remote
	if !j.up {
		where = filepath.Dir(j.local)
	}
	var choice conflictChoice
	done := make(chan struct{})
	t.app.post(func() {
		if j.batch.decided && !(isDir && j.batch.choice == conflictReplace) {
			choice = j.batch.choice
			close(done)
			return
		}
		t.app.askConflict(&conflictReq{
			name:   j.name,
			where:  where,
			upload: j.up,
			isDir:  isDir,
			more:   j.batch.left,
			ctx:    j.ctx,
			reply: func(c conflictChoice, all bool) {
				if all {
					j.batch.choice, j.batch.decided = c, true
				}
				choice = c
				close(done)
			},
		})
	})
	select {
	case <-done:
	case <-j.ctx.Done():
		return "", false
	}
	switch choice {
	case conflictReplace:
		return j.name, true
	case conflictKeepBoth:
		return transfer.UniqueName(j.name, exists), true
	}
	return "", false
}

func (t *transfers) finish(j *xferJob, skipped bool, err error) {
	t.busy = false
	j.ended = time.Now()
	switch {
	case j.lost && err != nil:
		j.state, j.err = xferFailed, xferLost
	case skipped || errors.Is(err, context.Canceled):
		j.state = xferSkipped
	case err != nil:
		j.state, j.err = xferFailed, transfer.Describe(err)
	default:
		j.state = xferDone
		if j.up && j.remote == t.p.dir && t.p.open {
			t.p.refresh(remotefs.ModeList)
		}
	}
	if t.ctx.Err() == nil {
		t.next()
	}
}

// update handles cancel clicks and drops finished rows.
func (t *transfers) update(gtx layout.Context) (clicked bool) {
	keep := t.jobs[:0]
	var next time.Time
	for _, j := range t.jobs {
		if j.cancelBtn.Clicked(gtx) {
			clicked = true
			switch j.state {
			case xferQueued:
				j.cancel()
				j.batch.left--
				if j.onEnd != nil {
					go j.onEnd(context.Canceled)
				}
				continue
			case xferRunning:
				j.cancel()
			default:
				continue // dismissed
			}
		}
		if j.state == xferDone || j.state == xferSkipped {
			at := j.ended.Add(xferDoneLinger)
			if !gtx.Now.Before(at) {
				continue
			}
			if next.IsZero() || at.Before(next) {
				next = at
			}
		}
		keep = append(keep, j)
	}
	clear(t.jobs[len(keep):])
	t.jobs = keep
	if t.busy {
		next = gtx.Now.Add(xferTick)
	}
	if !next.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: next})
	}
	return clicked
}

func (t *transfers) layout(gtx layout.Context, th *material.Theme) layout.Dimensions {
	if len(t.jobs) == 0 {
		return layout.Dimensions{}
	}
	children := []layout.FlexChild{layout.Rigid(divider)}
	for _, j := range t.jobs {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return t.layoutJob(gtx, th, j)
		}))
	}
	children = append(children, vspace(4))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (t *transfers) layoutJob(gtx layout.Context, th *material.Theme, j *xferJob) layout.Dimensions {
	var status string
	statusCol := colMuted
	done, total := j.prog.Done(), j.prog.Total()
	switch j.state {
	case xferQueued:
		status = "Waiting"
	case xferRunning:
		status = formatBytes(done)
		if total >= 0 {
			status += " of " + formatBytes(total)
		}
	case xferDone:
		status, statusCol = "Done", colSuccess
		if total >= 0 {
			status += " · " + formatBytes(total)
		}
	case xferSkipped:
		status = "Skipped"
		if j.ctx.Err() != nil {
			status = "Cancelled"
		}
	case xferFailed:
		status, statusCol = j.err, colDanger
	}
	return layout.Inset{Top: 6, Bottom: 4, Left: 14, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(icon(gtx.Dp(16), func(gtx layout.Context, s int) {
				c := colAccent
				if j.state == xferFailed {
					c = colDanger
				}
				arrowIcon(gtx, s, c, j.up)
			})),
			hspace(10),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
								l := label(th, 12, colText, printable(j.name))
								l.Font.Weight = font.Medium
								l.MaxLines = 1
								l.Truncator = "…"
								l.WrapPolicy = text.WrapGraphemes
								return l.Layout(gtx)
							}),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								if !j.root {
									return layout.Dimensions{}
								}
								return layout.Inset{Left: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
									return rootChip(gtx, th)
								})
							}),
						)
					}),
					vspace(3),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if j.state != xferRunning {
							return layout.Dimensions{}
						}
						frac := float32(-1)
						if total > 0 {
							frac = float32(done) / float32(total)
						} else if total == 0 {
							frac = 1
						}
						return progressBar(gtx, frac)
					}),
					vspace(2),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						l := label(th, 11, statusCol, status)
						l.MaxLines = 2
						l.Truncator = "…"
						return l.Layout(gtx)
					}),
				)
			}),
			hspace(4),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if j.state == xferDone || j.state == xferSkipped {
					return layout.Dimensions{}
				}
				return iconButton(gtx, &j.cancelBtn, closeIcon)
			}),
		)
	})
}

// progressBar draws a thin bar filled to frac (0..1); a negative frac
// draws a moving segment for an unknown total.
func progressBar(gtx layout.Context, frac float32) layout.Dimensions {
	sz := image.Pt(gtx.Constraints.Max.X, gtx.Dp(3))
	fillRRect(gtx, sz, 2, colSurface3)
	var r image.Rectangle
	if frac < 0 {
		w := sz.X / 4
		period := int64(1200 * time.Millisecond)
		x := int(gtx.Now.UnixNano()%period) * (sz.X + w) / int(period)
		r = image.Rect(max(0, x-w), 0, min(sz.X, x), sz.Y)
	} else {
		r = image.Rect(0, 0, int(float32(sz.X)*min(frac, 1)), sz.Y)
	}
	if !r.Empty() {
		off := op.Offset(r.Min).Push(gtx.Ops)
		fillRRect(gtx, r.Size(), 2, colAccent)
		off.Pop()
	}
	return layout.Dimensions{Size: sz}
}

// formatBytes writes n in B, KB, MB, GB (powers of 1000, like Finder).
func formatBytes(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(n, 10) + " B"
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	f := float64(n) / 1000
	i := 0
	for f >= 1000 && i < len(units)-1 {
		f /= 1000
		i++
	}
	prec := 1
	if f >= 100 {
		prec = 0
	}
	return strconv.FormatFloat(f, 'f', prec, 64) + " " + units[i]
}

// arrowIcon is an arrow up (upload) or down (download) onto a tray.
func arrowIcon(gtx layout.Context, s int, c color.NRGBA, up bool) {
	f := float32(s)
	w := iconStroke(gtx)
	y0, y1 := f*0.12, f*0.62
	if up {
		y0, y1 = y1, y0
	}
	tip := float32(0.2)
	if up {
		tip = -tip
	}
	strokePath(gtx, w, c, func(p *clip.Path) {
		p.MoveTo(f32.Pt(f*0.5, y0))
		p.LineTo(f32.Pt(f*0.5, y1))
		p.MoveTo(f32.Pt(f*0.3, y1-f*tip))
		p.LineTo(f32.Pt(f*0.5, y1))
		p.LineTo(f32.Pt(f*0.7, y1-f*tip))
		p.MoveTo(f32.Pt(f*0.15, f*0.68))
		p.LineTo(f32.Pt(f*0.15, f*0.88))
		p.LineTo(f32.Pt(f*0.85, f*0.88))
		p.LineTo(f32.Pt(f*0.85, f*0.68))
	})
}
