package driver

import "testing"

type slopNode struct {
	look   SlopLook
	parent *slopNode
	kids   []*slopNode
}

func (n *slopNode) SlopParent() (*slopNode, bool) { return n.parent, n.parent != nil }
func (n *slopNode) SlopChildren() []*slopNode     { return n.kids }
func (n *slopNode) SlopLook() SlopLook            { return n.look }

func slopBox(x, y, w, h Points, kids ...*slopNode) *slopNode {
	n := &slopNode{look: SlopLook{Frame: Bounds{Origin: Point{X: x, Y: y}, Size: Size{Width: w, Height: h}}, Kind: KindView}, kids: kids}
	for _, k := range kids {
		k.parent = n
	}
	return n
}

func (n *slopNode) press() *slopNode { n.look.Events = 1 << EventPress; return n }
func (n *slopNode) mode(pe PointerEvents) *slopNode {
	n.look.Props = &ViewProps{PointerEvents: pe}
	return n
}
func (n *slopNode) with(change func(*SlopLook)) *slopNode { change(&n.look); return n }

func TestSlopRectsLeaveOutTheViewsBeside(t *testing.T) {
	// The button is at 100,10, 20 wide and high, with 20 of slop: 80..140 by -10..50. The point tested is at 95,20.
	button := func() *slopNode { return slopBox(100, 10, 20, 20).press() }
	field := func() *slopNode { return slopBox(0, 0, 100, 40).press() }
	for _, tc := range []struct {
		name  string
		below func(v *slopNode) *slopNode
		cut   bool
	}{
		{"beside", func(v *slopNode) *slopNode { return slopBox(0, 0, 300, 300, field(), v) }, true},
		{"in front", func(v *slopNode) *slopNode { return slopBox(0, 0, 300, 300, v, field()) }, false},
		{"under the button", func(v *slopNode) *slopNode { return slopBox(0, 0, 300, 300, slopBox(0, 0, 200, 40).press(), v) }, false},
		{"rounded under its edge", func(v *slopNode) *slopNode { return slopBox(0, 0, 300, 300, slopBox(0, 0, 100.4, 40).press(), v) }, true},
		{"a label", func(v *slopNode) *slopNode { return slopBox(0, 0, 300, 300, slopBox(0, 0, 100, 40), v) }, false},
		{"in a plain container under the button", func(v *slopNode) *slopNode {
			return slopBox(0, 0, 300, 300, slopBox(-10, -10, 200, 60, slopBox(10, 10, 100, 40).press()), v)
		}, true},
		{"hidden", func(v *slopNode) *slopNode {
			return slopBox(0, 0, 300, 300, field().with(func(l *SlopLook) { l.Hidden = true }), v)
		}, false},
		{"transformed", func(v *slopNode) *slopNode {
			return slopBox(0, 0, 300, 300, field().with(func(l *SlopLook) { l.Moved = true }), v)
		}, false},
		{"without pointer events", func(v *slopNode) *slopNode { return slopBox(0, 0, 300, 300, field().mode(PointerEventsNone), v) }, false},
		{"clipped away", func(v *slopNode) *slopNode {
			return slopBox(0, 0, 300, 300, slopBox(0, 0, 90, 40, field()).with(func(l *SlopLook) { l.Clip = true }), v)
		}, false},
		{"from a container that lets the pointer through", func(v *slopNode) *slopNode {
			v.look.Frame.Origin.X = 30
			return slopBox(0, 0, 300, 300, field(), slopBox(70, 0, 100, 40, v).mode(PointerEventsBoxNone))
		}, true},
		{"from a container that lies over it", func(v *slopNode) *slopNode {
			v.look.Frame.Origin.X = 30
			return slopBox(0, 0, 300, 300, field(), slopBox(70, 0, 100, 40, v))
		}, false},
		{"past a container that lies beside it", func(v *slopNode) *slopNode {
			v.look.Frame.Origin.X = 0
			return slopBox(0, 0, 300, 300, field(), slopBox(100, 0, 100, 40, v))
		}, true},
	} {
		v := button()
		tc.below(v)
		rects := SlopRects(v, All(20))
		in := 0
		for _, r := range rects {
			if r.Contains(Point{X: 95 - 100, Y: 20 - 10}) {
				in++
			}
		}
		if rects != nil && in > 1 || tc.cut != (rects != nil && in == 0) {
			t.Errorf("%s: %v hold the point %d times, want it cut out: %v", tc.name, rects, in, tc.cut)
		}
		if rects == nil {
			continue
		}
		for _, p := range []Point{{X: 10, Y: 10}, {X: 30, Y: 10}, {X: 10, Y: 35}} {
			n := 0
			for _, r := range rects {
				if r.Contains(p) {
					n++
				}
			}
			if n != 1 {
				t.Errorf("%s: %v of %v hold %v, want one", tc.name, n, rects, p)
			}
		}
	}
}

func TestSlopRectsStopAtAScrollView(t *testing.T) {
	v := slopBox(0, 10, 20, 20).press()
	slopBox(0, 0, 300, 300, slopBox(0, 0, 100, 40).press(), slopBox(100, 0, 100, 100, v).with(func(l *SlopLook) { l.Kind = KindScroll }))
	if r := SlopRects(v, All(20)); r != nil {
		t.Errorf("the slop that a scroll view cuts off anyway = %v, want it whole", r)
	}
}
