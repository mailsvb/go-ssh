package ui

import (
	"fmt"
	"image"
	"io"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"go-ssh/internal/term"
)

func TestEdgeOverrun(t *testing.T) {
	cases := []struct {
		y, over float32
		out     bool
	}{
		{-20, -30, true}, {9, -1, true}, {10, 0, false}, {50, 0, false},
		{99, 0, false}, {100, 0, true}, {130, 30, true},
	}
	for _, c := range cases {
		if over, out := edgeOverrun(c.y, 10, 100); over != c.over || out != c.out {
			t.Errorf("edgeOverrun(%v) = %v %v, want %v %v", c.y, over, out, c.over, c.out)
		}
	}
}

func TestAutoScrollSpeed(t *testing.T) {
	if got := autoScrollSpeed(0, 20); got != autoScrollBase {
		t.Errorf("at the edge: %v", got)
	}
	if a, b := autoScrollSpeed(10, 20), autoScrollSpeed(40, 20); a <= autoScrollBase || b <= a {
		t.Errorf("speed does not rise with distance: %v, %v", a, b)
	}
	if got := autoScrollSpeed(1e6, 20); got != autoScrollMax {
		t.Errorf("far away: %v", got)
	}
}

// dragRig drives a terminal view of 10x5 cells, each 10x20 pixels with 8
// pixels of padding, without a window.
type dragRig struct {
	t   *testing.T
	tv  *terminalView
	gtx layout.Context
}

func newDragRig(t *testing.T, lines int) *dragRig {
	tm := term.New(io.Discard, 10, 5)
	t.Cleanup(tm.Close)
	r := &dragRig{t: t, tv: &terminalView{term: tm, adv: 10, cellH: 20, cols: 10, rows: 5}}
	r.gtx = layout.Context{Ops: new(op.Ops), Now: time.Unix(1000, 0), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	r.print(0, lines)
	r.frame(0)
	return r
}

// print writes the lines "n<from>" up to "n<to-1>".
func (r *dragRig) print(from, to int) {
	for i := from; i < to; i++ {
		if i > 0 {
			r.tv.term.Write([]byte("\r\n"))
		}
		fmt.Fprintf(r.tv.term, "n%d", i)
	}
}

// frame advances the clock and takes a new snapshot.
func (r *dragRig) frame(d time.Duration) {
	r.gtx.Now = r.gtx.Now.Add(d)
	r.tv.updateView(r.gtx)
}

// hold runs frames for d with the pointer held still.
func (r *dragRig) hold(d time.Duration) {
	for ; d > 0; d -= 16 * time.Millisecond {
		r.frame(16 * time.Millisecond)
	}
}

func (r *dragRig) pointer(k pointer.Kind, x, y float32, mods key.Modifiers) {
	e := pointer.Event{Kind: k, Source: pointer.Mouse, Position: f32.Pt(x, y), Modifiers: mods}
	if k != pointer.Release {
		e.Buttons = pointer.ButtonPrimary
	}
	r.tv.handlePointer(r.gtx, e)
}

// row returns the pixel position in the middle of row y.
func row(y int) float32 { return 8 + 20*float32(y) + 10 }

func numbered(from, to int) string {
	var l []string
	for i := from; i <= to; i++ {
		l = append(l, fmt.Sprintf("n%d", i))
	}
	return strings.Join(l, "\n")
}

func (r *dragRig) wantText(want string) {
	r.t.Helper()
	if got := r.tv.sel.text(); got != want {
		r.t.Errorf("selected %q\nwant %q", got, want)
	}
}

func TestDragScrollsUp(t *testing.T) {
	// More lines than one chunk, so that the text is read in pieces.
	r := newDragRig(t, 1000)
	r.pointer(pointer.Press, 95, row(2), 0) // n997
	r.pointer(pointer.Drag, 9, -500, 0)
	r.frame(0)
	if r.tv.scroll != 0 {
		t.Errorf("scrolled %d lines at once", r.tv.scroll)
	}
	r.hold(5 * time.Second)
	if r.tv.scroll < 500 || r.tv.scroll > 620 {
		t.Errorf("scrolled %d lines in 5 s, want up to %d", r.tv.scroll, 5*autoScrollMax)
	}
	top := r.tv.snap.Top()
	r.pointer(pointer.Release, 9, -500, 0)
	r.wantText(numbered(top, 997))
	// Released: the view stays, and so does the selection when scrolling.
	scroll := r.tv.scroll
	r.hold(time.Second)
	if r.tv.scroll != scroll {
		t.Error("scrolled after the release")
	}
	r.tv.setScroll(0)
	r.frame(0)
	r.wantText(numbered(top, 997))
	if sp := r.tv.sel.rowSpans(r.tv.snap.Top()+2, 10, nil); len(sp) != 1 {
		t.Errorf("last line not highlighted: %v", sp)
	}
	if sp := r.tv.sel.rowSpans(r.tv.snap.Top()+3, 10, nil); len(sp) != 0 {
		t.Errorf("line below highlighted: %v", sp)
	}
}

func TestDragStopsAtOldestLine(t *testing.T) {
	r := newDragRig(t, 30)
	r.pointer(pointer.Press, 95, row(0), 0) // n25
	// Straight up from the first row: still the pressed cell when clamped.
	r.pointer(pointer.Drag, 95, 2, 0)
	r.hold(10 * time.Second)
	if r.tv.snap.Top() != 0 || !r.tv.drag.at.IsZero() {
		t.Errorf("top %d, still scrolling %v", r.tv.snap.Top(), !r.tv.drag.at.IsZero())
	}
	r.pointer(pointer.Release, 9, 2, 0)
	r.wantText(numbered(0, 25))
}

func TestDragScrollsDown(t *testing.T) {
	r := newDragRig(t, 100)
	r.tv.setScroll(50)
	r.frame(0)
	r.pointer(pointer.Press, 9, row(1), 0) // n46
	r.pointer(pointer.Drag, 95, row(5), 0)
	r.hold(10 * time.Second)
	if r.tv.scroll != 0 {
		t.Errorf("scroll = %d, want the live screen", r.tv.scroll)
	}
	r.pointer(pointer.Release, 95, row(5), 0)
	r.wantText(numbered(46, 99))
}

func TestDragInsideDoesNotScroll(t *testing.T) {
	r := newDragRig(t, 100)
	r.tv.setScroll(50)
	r.frame(0)
	r.pointer(pointer.Press, 9, row(1), 0)
	r.pointer(pointer.Drag, 95, row(4), 0)
	r.hold(time.Second)
	if r.tv.scroll != 50 {
		t.Errorf("scroll = %d", r.tv.scroll)
	}
	// Leaving the text and coming back stops again.
	r.pointer(pointer.Drag, 95, -40, 0)
	r.hold(200 * time.Millisecond)
	r.pointer(pointer.Drag, 95, row(0), 0)
	scroll := r.tv.scroll
	if scroll <= 50 {
		t.Error("did not scroll outside")
	}
	r.hold(time.Second)
	if r.tv.scroll != scroll {
		t.Error("kept scrolling inside")
	}
}

func TestDragOnAltScreenDoesNotScroll(t *testing.T) {
	r := newDragRig(t, 100)
	r.tv.term.Write([]byte("\x1b[?1049h\x1b[Hvim"))
	r.frame(0)
	r.pointer(pointer.Press, 95, row(1), 0)
	r.pointer(pointer.Drag, 9, -100, 0)
	r.hold(time.Second)
	if r.tv.scroll != 0 {
		t.Errorf("scroll = %d", r.tv.scroll)
	}
	r.pointer(pointer.Release, 9, -100, 0)
	if got := r.tv.sel.text(); !strings.HasPrefix(got, "vim") {
		t.Errorf("selected %q", got)
	}
}

func TestClickDuringOutputSelectsNothing(t *testing.T) {
	r := newDragRig(t, 100)
	r.pointer(pointer.Press, 15, row(2), 0)
	r.print(100, 110)
	r.hold(100 * time.Millisecond)
	r.pointer(pointer.Release, 15, row(2), 0)
	if r.tv.sel.active() {
		t.Errorf("selected %q", r.tv.sel.text())
	}
}

func TestSelectionStaysOnTextDuringOutput(t *testing.T) {
	r := newDragRig(t, 100)
	r.pointer(pointer.Press, 9, row(1), 0) // n96
	r.pointer(pointer.Drag, 95, row(2), 0)
	r.print(100, 102)
	r.frame(16 * time.Millisecond) // row 2 now shows n99
	r.pointer(pointer.Release, 95, row(2), 0)
	r.wantText(numbered(96, 99))
}

func TestWheelExtendsDragAndKeepsPieces(t *testing.T) {
	r := newDragRig(t, 100)
	r.pointer(pointer.Press, 9, row(4), 0) // n99
	r.pointer(pointer.Drag, 95, row(4), 0)
	r.pointer(pointer.Release, 95, row(4), 0)
	r.wantText("n99")

	// Add a second piece from further up, scrolling with the wheel while
	// the button is held still.
	r.tv.handleScroll(-20 * 50)
	r.frame(0)
	r.pointer(pointer.Press, 95, row(4), key.ModCtrl) // n49
	r.tv.handleScroll(-20 * 10)
	r.frame(16 * time.Millisecond)
	r.pointer(pointer.Release, 9, row(4), key.ModCtrl)
	r.wantText("n99\n" + numbered(39, 49))
}

func TestDoubleClickInHistory(t *testing.T) {
	r := newDragRig(t, 100)
	r.tv.setScroll(50)
	r.frame(0)
	for range 2 {
		r.pointer(pointer.Press, 15, row(1), 0)
		r.pointer(pointer.Release, 15, row(1), 0)
	}
	r.wantText("n46")
	if sp := r.tv.sel.rowSpans(46, 10, nil); len(sp) != 1 || sp[0] != (colSpan{0, 2}) {
		t.Errorf("highlight on line 46: %v", sp)
	}
}

// TestDragOutsideWindow sends the events through Gio's router: it must keep
// delivering them outside the terminal, and wake up for a still pointer.
func TestDragOutsideWindow(t *testing.T) {
	r := newDragRig(t, 100)
	var router input.Router
	r.gtx.Source = router.Source()
	frame := func() {
		r.gtx.Ops.Reset()
		r.tv.handleEvents(r.gtx)
		area := clip.Rect{Max: image.Pt(116, 116)}.Push(r.gtx.Ops)
		event.Op(r.gtx.Ops, r.tv)
		area.Pop()
		r.tv.updateView(r.gtx)
		router.Frame(r.gtx.Ops)
	}
	queue := func(k pointer.Kind, y float32, b pointer.Buttons) {
		router.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Position: f32.Pt(9, y), Buttons: b})
		frame()
	}
	frame()
	frame()
	queue(pointer.Press, row(2), pointer.ButtonPrimary) // n97
	queue(pointer.Move, -60, pointer.ButtonPrimary)
	for range 10 {
		at, ok := router.WakeupTime()
		if !ok || !at.After(r.gtx.Now) {
			t.Fatalf("no wakeup for the next step: %v %v", at, ok)
		}
		r.gtx.Now = at.Add(time.Millisecond)
		frame()
	}
	if r.tv.scroll < 9 {
		t.Errorf("scrolled %d lines in 10 steps", r.tv.scroll)
	}
	top := r.tv.snap.Top()
	queue(pointer.Release, -60, 0)
	r.wantText(numbered(top, 96) + "\nn")
}
