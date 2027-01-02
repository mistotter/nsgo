package android

import (
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/internal/driver"
)

func encodeScrollWireEvent(id driver.NodeID, count uint32, x, y driver.Points, zoom float32) []byte {
	var w writer
	w.u32(0) // primary surface
	w.byte(byte(driver.EventScroll))
	w.u32(uint32(id))
	w.u32(count)
	w.points(x)
	w.points(y)
	w.str("")   // text
	w.points(0) // size.w
	w.points(0) // size.h
	w.u32(0)    // index
	w.byte(0)   // phase
	w.points(0) // velocity.x
	w.points(0) // velocity.y
	w.float(zoom)
	w.byte(0)   // navigation
	w.u64(0)    // time
	w.u64(0)    // duration
	w.byte(0)   // buffering
	w.str("")   // data
	w.byte(0)   // finished
	w.points(0) // page.x
	w.points(0) // page.y
	w.points(0) // position.x
	w.points(0) // position.y
	w.byte(0)   // mods
	w.byte(0)   // button
	return w.buf
}

// TestLargeTitleScrollInsetEventAlignsRowBounds verifies the Go side of #7802:
// when Android's Scroller.configure emits EVENT_SCROLL for a large-title header
// inset (and again when the inset changes, as on rotation), core updates the
// scroll offset to -insetTop and shifts child surface bounds down by insetTop
// so presses at model coordinates hit the intended row.
func TestLargeTitleScrollInsetEventAlignsRowBounds(t *testing.T) {
	root := core.NewRoot(core.RootOptions{})
	t.Cleanup(root.Dispose)
	tree := core.NewTree(root, core.ApproxTextEngine{})
	tree.SetEnvironment(core.Environment{
		OS:                core.OSAndroid,
		Idiom:             core.IdiomPhone,
		HeaderHeight:      56,
		LargeHeaderHeight: 88,
		PixelRatio:        2,
	})
	tree.Resize(core.Size{Width: 390, Height: 844}, core.Geometry{})

	var (
		rowRefs   [4]core.Ref
		gotOffset []core.Point
	)
	tree.Mount(func(cx *core.Scope) core.Node {
		rows := make([]core.Node, len(rowRefs))
		for i := range rows {
			rows[i] = core.View{
				Ref:   &rowRefs[i],
				Style: core.Style{Height: core.Pt(44), FlexShrink: core.NoShrink},
				Children: []core.Node{
					core.Text{Content: fmt.Sprintf("Row %d", i)},
				},
			}
		}
		return core.Stack{
			Style: core.Style{FlexGrow: 1},
			Children: []core.Node{
				base.NavPage{
					Title:            "Inbox",
					HeaderLargeTitle: true,
					Children: []core.Node{
						core.Scroll{
							Style:    core.Style{FlexGrow: 1},
							OnScroll: func(e core.ScrollEvent) { gotOffset = append(gotOffset, e.Offset) },
							Children: rows,
						},
					},
				},
			},
		}
	})

	batch := tree.Commit()
	var screenID, scrollID driver.NodeID
	var scrollCfg *driver.ScrollConfig
	for _, it := range batch.Items {
		switch it.Kind {
		case driver.ItemScreen:
			screenID = it.ID
		case driver.ItemScrollConfig:
			scrollID = it.ID
			scrollCfg = it.Scroll()
		}
	}
	if screenID == 0 || scrollID == 0 || scrollCfg == nil {
		t.Fatalf("missing screen (%d) or scroll config (%d, %v)", screenID, scrollID, scrollCfg)
	}
	if scrollCfg.HeaderInset != 88 || scrollCfg.Behavior.ContentInset.Top != 88 {
		t.Fatalf("initial scroll config inset = (header %v, top %v), want (88, 88)",
			scrollCfg.HeaderInset, scrollCfg.Behavior.ContentInset.Top)
	}

	// Simulate Android's Scroller.configure reporting the initial -insetTop offset.
	raw := encodeScrollWireEvent(scrollID, 0, 0, -scrollCfg.Behavior.ContentInset.Top, 1)
	_, ev, _, _ := readEvent(&reader{buf: raw}, nil)
	if ev.Kind != driver.EventScroll || ev.Point != (driver.Point{Y: -88}) {
		t.Fatalf("decoded scroll event = %+v, want EventScroll at (0, -88)", ev)
	}
	tree.Dispatch(ev)
	tree.Commit()

	if len(gotOffset) != 1 || gotOffset[0] != (core.Point{Y: -88}) {
		t.Fatalf("OnScroll offsets = %v, want [{0 -88}]", gotOffset)
	}
	for i, wantY := range []core.Points{88, 132, 176, 220} {
		b, ok := rowRefs[i].Bounds()
		if !ok {
			t.Fatalf("row %d not mounted", i)
		}
		if b.Origin.Y != wantY {
			t.Errorf("row %d Bounds().Origin.Y = %v, want %v", i, b.Origin.Y, wantY)
		}
	}

	// Simulate header height changing (e.g. rotation): core updates ContentInset.Top,
	// and Android's Scroller.configure reports the new resting offset.
	tree.Dispatch(driver.Event{Kind: driver.EventScreenHeader, ID: screenID, Value: 56})
	batch2 := tree.Commit()
	var updatedCfg *driver.ScrollConfig
	for _, it := range batch2.Items {
		if it.Kind == driver.ItemScrollConfig && it.ID == scrollID {
			updatedCfg = it.Scroll()
		}
	}
	if updatedCfg == nil || updatedCfg.Behavior.ContentInset.Top != 56 {
		t.Fatalf("updated scroll config = %+v, want ContentInset.Top 56", updatedCfg)
	}

	raw2 := encodeScrollWireEvent(scrollID, 0, 0, -updatedCfg.Behavior.ContentInset.Top, 1)
	_, ev2, _, _ := readEvent(&reader{buf: raw2}, nil)
	tree.Dispatch(ev2)
	tree.Commit()

	if len(gotOffset) != 2 || gotOffset[1] != (core.Point{Y: -56}) {
		t.Fatalf("OnScroll offsets after header change = %v, want second {0 -56}", gotOffset)
	}
	if b, ok := rowRefs[2].Bounds(); !ok || b.Origin.Y != 144 {
		t.Errorf("row 2 Bounds().Origin.Y after inset change = %v (ok=%v), want 144", b.Origin.Y, ok)
	}
}
