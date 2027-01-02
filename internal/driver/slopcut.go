package driver

// SlopNode is a view of a platform that shows hit slop as an element of the page, for SlopRects to find what such an element lies over.
type SlopNode[V any] interface {
	comparable
	// SlopParent returns the view around it, false for one placed in no other view, such as a layer.
	SlopParent() (V, bool)
	// SlopChildren returns the views placed in it, from the lowest up.
	SlopChildren() []V
	SlopLook() SlopLook
}

// SlopLook is what SlopRects asks of a view.
type SlopLook struct {
	// Frame is in the parent's content, which a scroll view has moved by its offset.
	Frame  Bounds
	Kind   ViewKind
	Events EventMask
	Props  *ViewProps
	// Hidden says that it takes no pointer, Clip that it cuts its children off, and Moved that it is drawn elsewhere than in Frame.
	Hidden, Clip, Moved bool
}

// SlopRects returns where the hit slop of v, edges around its bounds, takes the pointer, as rectangles in v's coordinates that do not overlap. It leaves out the views below v that SlopPick has it yield to, and is nil when there is none. A view that is drawn elsewhere than its layout puts it, by a transform, keeps no slop out.
func SlopRects[V SlopNode[V]](v V, edges Edges) []Bounds {
	look := v.SlopLook()
	size := look.Frame.Size
	area := Bounds{Origin: Point{X: -edges.Left, Y: -edges.Top}, Size: Size{Width: size.Width + edges.Horizontal(), Height: size.Height + edges.Vertical()}}
	in := Point{X: min(slopInset, size.Width/2), Y: min(slopInset, size.Height/2)}
	own := Bounds{Origin: in, Size: Size{Width: size.Width - 2*in.X, Height: size.Height - 2*in.Y}}
	rects, cut := []Bounds{area}, false
	var origin Point // of the coordinates that the siblings are placed in
	// under cuts out what takes presses in w, placed at from and seen through clip.
	var under func(w V, from Point, clip Bounds)
	under = func(w V, from Point, clip Bounds) {
		l := w.SlopLook()
		pe := PointerEventsAuto
		if l.Props != nil {
			pe = l.Props.PointerEvents
		}
		if l.Hidden || l.Moved || l.Kind == KindModal || pe == PointerEventsNone {
			return
		}
		at := Bounds{Origin: Point{X: from.X + l.Frame.Origin.X, Y: from.Y + l.Frame.Origin.Y}, Size: l.Frame.Size}
		if pe != PointerEventsBoxNone && HoldsPress(l.Kind, l.Events, l.Props) {
			if overlap(at, own) == (Bounds{}) {
				if seen := overlap(at, clip); seen != (Bounds{}) {
					rects, cut = without(rects, seen), true
				}
			}
			if l.Kind == KindScroll {
				return
			}
		}
		if pe == PointerEventsBoxOnly {
			return
		}
		if l.Clip || l.Kind == KindScroll {
			if clip = overlap(at, clip); clip == (Bounds{}) {
				return
			}
		}
		for _, kid := range w.SlopChildren() {
			under(kid, at.Origin, clip)
		}
	}
	clips := []Bounds{area} // what of the slop no view around v takes itself
	for c := v; ; {
		if look.Moved {
			break
		}
		p, ok := c.SlopParent()
		if !ok {
			break
		}
		origin = Point{X: origin.X - look.Frame.Origin.X, Y: origin.Y - look.Frame.Origin.Y}
		for _, sib := range p.SlopChildren() {
			if sib == c {
				break
			}
			for _, clip := range clips {
				under(sib, origin, clip)
			}
		}
		c, look = p, p.SlopLook()
		if look.Clip || look.Kind == KindScroll {
			break
		}
		if look.Props == nil || look.Props.PointerEvents != PointerEventsBoxNone {
			// It lies over what is below it.
			if clips = without(clips, Bounds{Origin: origin, Size: look.Frame.Size}); len(clips) == 0 {
				break
			}
		}
	}
	if !cut {
		return nil
	}
	return rects
}

// overlap returns where a and b overlap, or the zero Bounds.
func overlap(a, b Bounds) Bounds {
	x, y := max(a.Origin.X, b.Origin.X), max(a.Origin.Y, b.Origin.Y)
	w := min(a.Origin.X+a.Size.Width, b.Origin.X+b.Size.Width) - x
	h := min(a.Origin.Y+a.Size.Height, b.Origin.Y+b.Size.Height) - y
	if w <= 0 || h <= 0 {
		return Bounds{}
	}
	return Bounds{Origin: Point{X: x, Y: y}, Size: Size{Width: w, Height: h}}
}

// without returns what of rects, which do not overlap, lies outside hole, in rectangles that do not overlap either.
func without(rects []Bounds, hole Bounds) []Bounds {
	var left []Bounds
	for _, r := range rects {
		in := overlap(r, hole)
		if in == (Bounds{}) {
			left = append(left, r)
			continue
		}
		add := func(x0, y0, x1, y1 Points) {
			if x1 > x0 && y1 > y0 {
				left = append(left, Bounds{Origin: Point{X: x0, Y: y0}, Size: Size{Width: x1 - x0, Height: y1 - y0}})
			}
		}
		x0, y0, x1, y1 := r.Origin.X, r.Origin.Y, r.Origin.X+r.Size.Width, r.Origin.Y+r.Size.Height
		ix0, iy0, ix1, iy1 := in.Origin.X, in.Origin.Y, in.Origin.X+in.Size.Width, in.Origin.Y+in.Size.Height
		add(x0, y0, x1, iy0)
		add(x0, iy0, ix0, iy1)
		add(ix1, iy0, x1, iy1)
		add(x0, iy1, x1, y1)
	}
	return left
}
