package driver

// Reached says how a hit test reached the view it found, for the views it is among to weigh it. The zero value is a view that takes presses, reached by its own bounds.
type Reached struct {
	// Slop says that the point lies in no bounds on the way, only in the hit slop of the view.
	Slop bool
	// Idle says that nothing there takes presses, such as a label: it keeps no hit slop of a sibling out.
	Idle bool
	// Near is, with Slop, the point of the view's own bounds closest to the one tested, in the same coordinates.
	Near Point
}

// slopInset is how far inside its bounds a view's Near lies, so that a neighbour which only touches its edge, or rounds over it, does not count as below it.
const slopInset Points = 0.5

// ReachedSelf is how a hit test reaches a view of size at p, in its viewport, with what ReachView said of the bounds and whether the view HoldsPress. Near is in the viewport too.
func ReachedSelf(size Size, inside, holds bool, p Point) Reached {
	if inside {
		return Reached{Idle: !holds}
	}
	clamp := func(v, length Points) Points {
		in := min(slopInset, length/2)
		return min(max(v, in), length-in)
	}
	return Reached{Slop: true, Near: Point{X: clamp(p.X, size.Width), Y: clamp(p.Y, size.Height)}}
}

// Within is how the view around a child reached by r is reached itself. A view that takes the point in its own bounds lies over what is behind it there, whichever way its child was reached.
func (r Reached) Within(self, inside, holds bool) Reached {
	if self && inside {
		return Reached{Idle: !r.Slop && r.Idle && !holds}
	}
	return r
}

// HoldsPress reports whether a view keeps the hit slop of its siblings out of its bounds: one that takes presses or touches, rather than a label or a plain container.
func HoldsPress(kind ViewKind, events EventMask, props *ViewProps) bool {
	if props == nil {
		props = &ViewProps{}
	}
	return kind == KindVideo || kind == KindNative || events.Has(EventTouch) || TakesPress(kind, events, props)
}

// SlopPick chooses among the siblings that a hit test reaches, given to Take from the topmost down. The topmost wins, except that one reached only by its hit slop yields to a sibling below it that takes presses and holds the point in its own bounds. It does not yield where it lies on top of that sibling, as a clear button on a field does.
type SlopPick[T any] struct {
	hit     T
	reached Reached
	held    bool
}

// Held reports whether a sibling reached by its hit slop waits for those below it.
func (s *SlopPick[T]) Held() bool { return s.held }

// Take gives the next sibling reached, and reports whether the search ends, with what it found. below is how the same sibling is reached at another point, if it is.
func (s *SlopPick[T]) Take(hit T, r Reached, below func(Point) (Reached, bool)) (T, Reached, bool) {
	switch {
	case !r.Slop && !s.held:
		return hit, r, true
	case !r.Slop:
		if !r.Idle {
			if on, ok := below(s.reached.Near); !ok || on.Slop || on.Idle {
				return hit, r, true
			}
		}
		return s.hit, s.reached, true
	case !s.held:
		s.hit, s.reached, s.held = hit, r, true
	}
	var none T
	return none, Reached{}, false
}

// Rest returns what won once no sibling is left, if any was reached.
func (s *SlopPick[T]) Rest() (T, Reached, bool) { return s.hit, s.reached, s.held }

// OutOfView maps p in a view's viewport into its parent's content: IntoView's inverse.
func OutOfView(frame Bounds, m Matrix3D, p Point) Point {
	x, y := m.Apply(float64(p.X), float64(p.Y))
	return Point{X: frame.Origin.X + Points(x), Y: frame.Origin.Y + Points(y)}
}
