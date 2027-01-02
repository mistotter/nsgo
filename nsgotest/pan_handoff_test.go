package nsgotest_test

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestPanScrollHandoffUp gives a collapsed sheet the upward drags over its list, and the list those of an expanded one, as PanScrollHandoffUpFunc changes without remounting.
func TestPanScrollHandoffUp(t *testing.T) {
	var collapsed *core.Signal[bool]
	var pans []core.Points
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		collapsed = core.NewSignal(cx, true)
		return core.View{
			Style:                  core.Style{Height: core.Pt(200)},
			PanScrollHandoff:       true,
			PanScrollHandoffUpFunc: collapsed.Get,
			PanActivation:          core.PanActivation{ActiveOffsetY: 8, FailOffsetX: 12},
			OnPan:                  func(ev core.PanEvent) { pans = append(pans, ev.Translation.Y) },
			Children: []core.Node{core.Scroll{TestID: "list", Style: core.Style{Height: core.Pt(200)}, Children: []core.Node{
				core.View{Style: core.Style{Height: core.Pt(1000)}},
			}}},
		}
	})
	list := app.Find("id:list").ID
	app.Drag("id:list", core.Point{Y: -60})
	if len(pans) == 0 || pans[len(pans)-1] != -60 || app.Find("id:list").Offset.Y != 0 {
		t.Fatalf("collapsed: pans %v, list at %v", pans, app.Find("id:list").Offset)
	}
	pans = nil
	app.Post(func() { collapsed.Set(false) })
	app.Settle()
	app.Drag("id:list", core.Point{Y: -60})
	if len(pans) != 0 || app.Find("id:list").Offset.Y <= 0 {
		t.Fatalf("expanded: pans %v, list at %v", pans, app.Find("id:list").Offset)
	}
	if got := app.Find("id:list").ID; got != list {
		t.Fatalf("the list mounted again: %d, was %d", got, list)
	}
}
