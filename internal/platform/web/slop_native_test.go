//go:build js && wasm && nsgotest

package web

import (
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

// A hit slop reaches as far around a view that clips its children or has a border, which stay as they were.
func TestHitSlopAroundClipAndBorder(t *testing.T) {
	var clipped *core.Signal[bool]
	p := newProbe(t, func(p *probe, cx *core.Scope) core.Node {
		clipped = core.NewSignal(cx, true)
		child := func(id string) core.Node {
			return core.View{TestID: id, Style: boxStyle(6, 6, 100, 100)}
		}
		view := func(name string, y core.Points, change func(*core.Style)) core.View {
			st := boxStyle(100, y, 60, 30)
			change(&st)
			v := p.presses(name, st, child(name+"-child"))
			v.TestID, v.HitSlop = name, core.All(10)
			return v
		}
		later := view("later", 260, func(*core.Style) {})
		later.StyleFunc = func() core.Style {
			if clipped.Get() {
				return core.Style{Overflow: core.Hidden}
			}
			return core.Style{}
		}
		return stage(view("plain", 20, func(s *core.Style) { s.Overflow = core.Visible }),
			view("clip", 100, func(s *core.Style) { s.Overflow = core.Hidden }),
			view("both", 180, func(s *core.Style) { s.Overflow, s.BorderWidth, s.CornerRadius = core.Hidden, 6, 12 }), later)
	})
	check := func(name string, y, in float64) {
		t.Helper()
		for _, x := range []float64{92, 168} {
			p.op("press", x, y+15)
			p.want(fmt.Sprint(name, " at ", x), fmt.Sprintf("down-%[1]s up-%[1]s press-%[1]s", name))
		}
		p.op("press", 88, y+15)
		p.want(name+" past its slop", "")
		a, b := p.find(name).Call("getBoundingClientRect"), p.find(name+"-child").Call("getBoundingClientRect")
		if dx, dy := b.Get("left").Float()-a.Get("left").Float(), b.Get("top").Float()-a.Get("top").Float(); dx != in || dy != in {
			t.Errorf("%s: its child is at %v, %v, want %[4]v, %[4]v", name, dx, dy, in)
		}
	}
	check("plain", 20, 6)
	check("clip", 100, 6)
	check("both", 180, 12)
	check("later", 260, 6)
	// The child, larger than its parent, shows and presses no further than the slop.
	p.op("press", 150, 145)
	p.want("the clipped part of a child", "")
	clipped.Set(false)
	p.take()
	p.op("press", 180, 280)
	p.want("the child once shown whole", "down-later up-later press-later")
}

// A hit slop leaves the views below it that it lies beside their bounds, and goes on over one that its view lies on and over what takes no presses.
func TestHitSlopYieldsToTheViewBesideIt(t *testing.T) {
	var gone *core.Signal[bool]
	p := newProbe(t, func(p *probe, cx *core.Scope) core.Node {
		gone = core.NewSignal(cx, false)
		clear := func(name string, x, y core.Points) core.View {
			v := p.presses(name, boxStyle(x, y, 20, 20))
			v.HitSlop = core.All(20)
			return v
		}
		beside := p.presses("beside", boxStyle(0, 0, 100, 40))
		beside.StyleFunc = func() core.Style {
			if gone.Get() {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}
		return stage(beside, clear("a", 100, 10),
			p.presses("under", boxStyle(0, 80, 200, 40)), clear("b", 150, 90),
			core.View{Style: boxStyle(0, 160, 100, 40), Children: []core.Node{p.presses("inner", boxStyle(0, 0, 90, 40))}},
			core.View{PointerEvents: core.PointerEventsBoxNone, Style: boxStyle(50, 160, 200, 40), Children: []core.Node{clear("c", 50, 10)}})
	})
	for _, c := range []struct {
		x, y      float64
		who, what string
	}{
		{95, 20, "beside", "in the view beside"}, {95, 46, "a", "in the slop under that view"}, {110, 20, "a", "on the button"}, {135, 20, "a", "in the slop on the other side"},
		{140, 100, "b", "in the slop over the view under the button"}, {100, 100, "under", "past the slop"},
		{85, 180, "inner", "in the button of a container beside"}, {95, 180, "c", "in the container's empty part"},
	} {
		p.op("press", c.x, c.y)
		p.want(c.what, fmt.Sprintf("down-%[1]s up-%[1]s press-%[1]s", c.who))
	}
	gone.Set(true)
	p.take()
	p.op("press", 95, 20)
	p.want("where the view beside was", "down-a up-a press-a")
}

// A hit slop gives a scroll view nothing to scroll to.
func TestHitSlopAddsNoScrollRange(t *testing.T) {
	var tall *core.Signal[float32]
	p := newProbe(t, func(p *probe, cx *core.Scope) core.Node {
		tall = core.NewSignal(cx, float32(300))
		b := p.presses("b", core.Style{Position: core.Absolute, Right: core.Pt(0), Bottom: core.Pt(0), Width: core.Pt(40), Height: core.Pt(40)})
		b.TestID, b.HitSlop = "b", core.All(20)
		return core.Scroll{TestID: "scroll", Style: core.Style{Width: core.Pt(300), Height: core.Pt(300)}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style { return core.Style{Height: core.Pt(core.Points(tall.Get()))} }, Children: []core.Node{b}}}}
	})
	for _, want := range []int{300, 500, 300} {
		tall.Set(float32(want))
		p.take()
		el := p.find("scroll")
		if w, h := el.Get("scrollWidth").Int(), el.Get("scrollHeight").Int(); w != 300 || h != want {
			t.Errorf("content of 300x%d scrolls over %dx%d", want, w, h)
		}
	}
	p.op("press", 245, 245)
	p.want("a press in the slop", "down-b up-b press-b")
}

// BoxNone takes a view's own box out, a text's words with it, and leaves its children.
func TestBoxNoneText(t *testing.T) {
	p := newProbe(t, func(p *probe, _ *core.Scope) core.Node {
		return stage(p.presses("under", boxStyle(0, 0, 300, 300)),
			core.Text{Content: "words words words", PointerEvents: core.PointerEventsBoxNone, Style: boxStyle(10, 10, 200, 40)},
			core.View{PointerEvents: core.PointerEventsBoxNone, Style: boxStyle(0, 100, 300, 100), Children: []core.Node{
				p.presses("child", boxStyle(0, 0, 50, 50))}})
	})
	p.op("press", 20, 18)
	p.want("a text", "down-under up-under press-under")
	p.op("press", 20, 180)
	p.want("a view", "down-under up-under press-under")
	p.op("press", 20, 120)
	p.want("its child", "down-child up-child press-child")
}
