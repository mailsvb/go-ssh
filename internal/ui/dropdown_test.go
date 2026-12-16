package ui

import (
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"go-ssh/internal/config"
)

// frame lays out the dropdown inside a 600x600 window and returns its
// toggle dimensions.
func dropdownFrame(r *input.Router, d *dropdown, picked *int) layout.Dimensions {
	th := newTheme()
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(600, 600)),
		Source:      r.Source(),
	}
	if i, ok := d.selected(gtx); ok {
		*picked = i
	}
	gtx.Constraints = layout.Constraints{Max: image.Pt(400, 600)}
	dims := d.layout(gtx, th, "pick")
	r.Frame(&ops)
	return dims
}

func click(r *input.Router, p f32.Point) {
	r.Queue(
		pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p},
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p},
	)
}

func TestDropdownPick(t *testing.T) {
	r := new(input.Router)
	d := &dropdown{items: []string{"a@h:22", "b@h:22"}}
	picked := -1
	dims := dropdownFrame(r, d, &picked)
	click(r, f32.Pt(50, float32(dims.Size.Y/2)))
	dropdownFrame(r, d, &picked)
	if !d.open {
		t.Fatal("menu did not open")
	}
	dropdownFrame(r, d, &picked)
	// Second item: below toggle + 6 gap + 6 inset + one row (~40px).
	click(r, f32.Pt(50, float32(dims.Size.Y+6+6+40+15)))
	dropdownFrame(r, d, &picked)
	dropdownFrame(r, d, &picked)
	if picked != 1 || d.current != 1 || d.open {
		t.Fatalf("picked=%d current=%d open=%v", picked, d.current, d.open)
	}
}

// Icons must not move the rows or take clicks away from them.
func TestDropdownIcons(t *testing.T) {
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(400, 600)}}
	th := newTheme()
	row := func(icons ...string) layout.Dimensions {
		d := &dropdown{items: []string{"a@h:22", "b@h:22"}, icons: icons, confirm: -1, options: make([]widget.Clickable, 2)}
		return d.layoutItem(gtx, th, 0)
	}
	if plain, with := row().Size, row("debian", "").Size; plain != with {
		t.Errorf("row is %v, with an icon %v", plain, with)
	}
	d := &dropdown{icons: []string{"", ""}}
	if w := d.layoutIcon(gtx, 0).Size.X; w != 0 {
		t.Errorf("no icons at all, but %d px left free", w)
	}
	d.icons[1] = "arch"
	if a, b := d.layoutIcon(gtx, 0), d.layoutIcon(gtx, 1); a != b || a.Size.X == 0 {
		t.Errorf("names do not line up: %v and %v", a, b)
	}

	r := new(input.Router)
	d = &dropdown{items: []string{"a@h:22", "b@h:22"}, icons: []string{"debian", ""}}
	picked := -1
	dims := dropdownFrame(r, d, &picked)
	click(r, f32.Pt(50, float32(dims.Size.Y/2)))
	dropdownFrame(r, d, &picked)
	dropdownFrame(r, d, &picked)
	click(r, f32.Pt(6+10+8, float32(dims.Size.Y+6+6+15))) // on the icon
	dropdownFrame(r, d, &picked)
	dropdownFrame(r, d, &picked)
	if picked != 0 || d.open {
		t.Fatalf("click on the icon: picked=%d open=%v", picked, d.open)
	}
	dropdownFrame(r, d, &picked) // the field shows the picked icon
}

func TestDropdownDelete(t *testing.T) {
	r := new(input.Router)
	d := &dropdown{items: []string{"a@h:22", "b@h:22"}, deletable: true}
	picked := -1
	dims := dropdownFrame(r, d, &picked)
	click(r, f32.Pt(50, float32(dims.Size.Y/2)))
	dropdownFrame(r, d, &picked)
	dropdownFrame(r, d, &picked)
	rowY := float32(dims.Size.Y + 6 + 6 + 15)
	// The trash button sits at the right end of the first row; probe for it
	// from the right, where nothing else is.
	for x := float32(399); x > 300 && d.confirm != 0; x -= 2 {
		click(r, f32.Pt(x, rowY))
		dropdownFrame(r, d, &picked)
		dropdownFrame(r, d, &picked)
	}
	if d.confirm != 0 || picked != -1 || !d.open {
		t.Fatalf("confirm=%d picked=%d open=%v", d.confirm, picked, d.open)
	}
	// Probe from the left for the Delete button, which comes before Keep.
	for x := float32(150); x < 400; x += 4 {
		click(r, f32.Pt(x, rowY))
		dropdownFrame(r, d, &picked)
		if i, ok := d.deleted(layout.Context{Source: r.Source()}); ok {
			if i != 0 || picked != -1 {
				t.Fatalf("deleted %d, picked %d", i, picked)
			}
			return
		}
		if d.confirm != 0 {
			t.Fatalf("question closed at x=%v without deleting", x)
		}
	}
	t.Fatal("no delete button found")
}

func TestConnectFormPickSaved(t *testing.T) {
	r := new(input.Router)
	a := &App{th: newTheme(), form: newConnectForm(), cfg: &config.Config{Connections: []config.Connection{
		{Host: "h1", Port: 22, User: "u1", Password: "p1"},
		{Host: "h2", Port: 2200, User: "u2", Password: "p2"},
	}}}
	frame := func() {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1000, 900)), Source: r.Source()}
		a.layout(gtx)
		r.Frame(&ops)
	}
	frame()
	frame()
	// Find the toggle by probing for the dropdown opening.
	var toggleY float32 = -1
	for y := float32(0); y < 900; y += 4 {
		click(r, f32.Pt(500, y))
		frame()
		if a.form.saved.open {
			toggleY = y
			break
		}
	}
	if toggleY < 0 {
		t.Fatal("could not open dropdown")
	}
	frame()
	// Simulate the pointer wandering off (hover changes, leave) before the pick.
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(500, toggleY+60)})
	frame()
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(990, 890)})
	frame()
	r.Queue(pointer.Event{Kind: pointer.Leave, Source: pointer.Mouse, Position: f32.Pt(990, 890)})
	frame()
	frame()
	// Probe downwards for the second option.
	for y := toggleY + 48; y < toggleY+200; y += 4 {
		click(r, f32.Pt(500, y))
		frame()
		frame()
		if !a.form.saved.open {
			if a.form.host.Text() == "" {
				t.Fatalf("menu closed at y=%v (toggle %v) without filling the form", y, toggleY)
			}
			if a.form.host.Text() == "h2" || a.form.host.Text() == "h1" {
				return
			}
		}
	}
	t.Fatal("no option picked")
}
