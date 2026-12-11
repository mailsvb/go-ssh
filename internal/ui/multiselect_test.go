package ui

import (
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
)

// msFrame runs one frame of m with items in a 400px wide column and
// returns its size and whether the field was clicked.
func msFrame(r *input.Router, m *multiSelect, items []msItem) (layout.Dimensions, bool) {
	th := newTheme()
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(400, 2000)},
		Source:      r.Source(),
	}
	clicked := m.update(gtx)
	dims := m.layout(gtx, th, items)
	r.Frame(&ops)
	return dims, clicked
}

func TestMultiSelect(t *testing.T) {
	r := new(input.Router)
	m := new(multiSelect)
	items := []msItem{
		{name: "one", value: &widget.Bool{Value: true}},
		{name: "two", value: new(widget.Bool)},
		{name: "three", tag: "legacy, insecure", danger: true, value: new(widget.Bool)},
	}
	if names, count, danger := msSummary(items); names != "one" || count != "1 of 3" || danger {
		t.Fatalf("summary %q %q %v", names, count, danger)
	}

	closed, _ := msFrame(r, m, items)
	click(r, f32.Pt(100, float32(closed.Size.Y/2)))
	if _, clicked := msFrame(r, m, items); !clicked || !m.open {
		t.Fatalf("field click: clicked=%v open=%v", clicked, m.open)
	}
	open, _ := msFrame(r, m, items)
	if open.Size.Y <= closed.Size.Y {
		t.Fatalf("open list takes no room: %d <= %d", open.Size.Y, closed.Size.Y)
	}

	// The panel starts 4px below the field, inside a 6px inset; three rows.
	top := closed.Size.Y + 4 + 6
	rowH := (open.Size.Y - top - 6) / 3
	click(r, f32.Pt(20, float32(top+rowH+rowH/2)))
	msFrame(r, m, items)
	msFrame(r, m, items)
	if !items[1].value.Value || items[0].value.Value != true || items[2].value.Value {
		t.Fatalf("row click ticked the wrong item: %v %v %v", items[0].value.Value, items[1].value.Value, items[2].value.Value)
	}
	if !m.open {
		t.Fatal("ticking an item closed the list")
	}
	if names, count, _ := msSummary(items); names != "one, two" || count != "2 of 3" {
		t.Fatalf("summary %q %q", names, count)
	}

	r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	msFrame(r, m, items)
	if m.open {
		t.Fatal("Escape did not close the list")
	}

	click(r, f32.Pt(100, float32(closed.Size.Y/2)))
	msFrame(r, m, items)
	click(r, f32.Pt(100, float32(closed.Size.Y/2)))
	msFrame(r, m, items)
	if m.open {
		t.Fatal("a second field click did not close the list")
	}
}
