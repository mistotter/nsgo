// Package viewtree traverses the self-drawn view trees on Windows and Linux.
package viewtree

import (
	"slices"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// Node gives the traversal access to a backend's current view geometry.
type Node[V any] interface {
	comparable
	PointerVisibility() (hidden, transparent bool)
	PointerReach(p driver.Point) (local driver.Point, self, children, inside bool)
	PointerChildren(local driver.Point) (content driver.Point, children []V)
	// PointerSize is the size of the viewport that PointerReach tests.
	PointerSize() driver.Size
	// PointerOut maps a point of the view's viewport, or of its content, into the parent's content.
	PointerOut(p driver.Point, content bool) driver.Point
	// PointerHolds is driver.HoldsPress.
	PointerHolds() bool
	ScrollbarContains(local driver.Point) bool
	PointerModal() bool
}

// Hit returns the topmost matching view. The point is in the parent's
// content coordinates. An unmatched normal view lets the search continue
// below it, while a modal blocks pointer events from reaching views behind it.
// A view reached only by its hit slop yields as driver.SlopPick says.
func Hit[V Node[V]](v V, p driver.Point, match func(V) bool) V {
	hit, _ := hitIn(v, p, match)
	return hit.view
}

// found is a matching view, or the modal that keeps the pointer from one.
type found[V any] struct {
	view    V
	blocked bool
}

func hitIn[V Node[V]](v V, p driver.Point, match func(V) bool) (found[V], driver.Reached) {
	var none V
	hidden, transparent := v.PointerVisibility()
	if hidden || transparent {
		return found[V]{}, driver.Reached{}
	}
	local, self, children, inside := v.PointerReach(p)
	matched := self && match(v)
	if children {
		content, kids := v.PointerChildren(local)
		var pick driver.SlopPick[found[V]]
		for _, child := range slices.Backward(kids) {
			hit, r := hitIn(child, content, match)
			if hit.view == none && !hit.blocked {
				continue
			}
			if hit, r, ok := pick.Take(hit, r, func(q driver.Point) (driver.Reached, bool) { return reach(child, q) }); ok {
				return hit, outward(v, r, matched, inside)
			}
		}
		if hit, r, ok := pick.Rest(); ok {
			return hit, outward(v, r, matched, inside)
		}
	}
	if matched {
		return found[V]{view: v}, reachedSelf(v, inside, local)
	}
	return found[V]{blocked: self && v.PointerModal()}, driver.Reached{}
}

// reach reports how the pointer reaches v, or a view in it, at p, if it does.
func reach[V Node[V]](v V, p driver.Point) (driver.Reached, bool) {
	_, r, took := pathIn(v, p, make([]step[V], 0, pathLen))
	return r, took
}

func reachedSelf[V Node[V]](v V, inside bool, local driver.Point) driver.Reached {
	r := driver.ReachedSelf(v.PointerSize(), inside, v.PointerHolds(), local)
	if r.Slop {
		r.Near = v.PointerOut(r.Near, false)
	}
	return r
}

// outward is how a child of v reached by r, in v's content, reaches v, in the content of v's parent.
func outward[V Node[V]](v V, r driver.Reached, self, inside bool) driver.Reached {
	r = r.Within(self, inside, v.PointerHolds())
	if r.Slop {
		r.Near = v.PointerOut(r.Near, true)
	}
	return r
}

// step is a view on a pointer path and the point in its viewport.
type step[V any] struct {
	view  V
	local driver.Point
}

// pathLen is the room a pointer path starts with, which few trees outgrow.
const pathLen = 32

// pathIn appends the views that the pointer reaches at p along the frontmost
// path, outermost first, and reports whether one takes it. Hidden and fully
// transparent views pass through.
func pathIn[V Node[V]](v V, p driver.Point, out []step[V]) ([]step[V], driver.Reached, bool) {
	hidden, transparent := v.PointerVisibility()
	if hidden || transparent {
		return out, driver.Reached{}, false
	}
	local, self, children, inside := v.PointerReach(p)
	if self {
		out = append(out, step[V]{v, local})
	}
	if children {
		content, kids := v.PointerChildren(local)
		base := len(out)
		var pick driver.SlopPick[[]step[V]]
		for _, child := range slices.Backward(kids) {
			next, r, took := pathIn(child, content, out)
			if !took {
				continue
			}
			path := next[base:]
			if r.Slop && !pick.Held() {
				path = slices.Clone(path) // the siblings below write over it
			}
			if path, r, ok := pick.Take(path, r, func(q driver.Point) (driver.Reached, bool) { return reach(child, q) }); ok {
				return append(next[:base], path...), outward(v, r, self, inside), true
			}
		}
		if path, r, ok := pick.Rest(); ok {
			return append(out, path...), outward(v, r, self, inside), true
		}
	}
	if !self {
		return out, driver.Reached{}, false
	}
	return out, reachedSelf(v, inside, local), true
}

// ViewsAt appends matching views along the frontmost pointer path, outermost
// first. It reports whether the subtree takes the pointer, even if none of
// its reachable views match.
func ViewsAt[V Node[V]](v V, p driver.Point, match func(V) bool, out []V) ([]V, bool) {
	path, _, took := pathIn(v, p, make([]step[V], 0, pathLen))
	for _, s := range path {
		if match(s.view) {
			out = append(out, s.view)
		}
	}
	return out, took
}

// ViewAt returns the innermost matching view along the frontmost pointer path
// at p. Unlike Hit, an unmatched frontmost view that takes the pointer stops
// the search instead of letting events punch through to siblings behind it.
func ViewAt[V Node[V]](v V, p driver.Point, match func(V) bool) V {
	path, _, _ := pathIn(v, p, make([]step[V], 0, pathLen))
	for _, s := range slices.Backward(path) {
		if match(s.view) {
			return s.view
		}
	}
	var none V
	return none
}

// BarAt returns the innermost reachable scrollbar and the point in its view's
// coordinates. If there is no scrollbar at the point, it returns p unchanged.
func BarAt[V Node[V]](v V, p driver.Point) (V, driver.Point) {
	path, _, _ := pathIn(v, p, make([]step[V], 0, pathLen))
	for _, s := range slices.Backward(path) {
		if s.view.ScrollbarContains(s.local) {
			return s.view, s.local
		}
	}
	var none V
	return none, p
}

// Find returns the first node in v's subtree for which match reports true.
func Find[V Node[V]](v V, match func(V) bool) (V, bool) {
	if match(v) {
		return v, true
	}
	_, kids := v.PointerChildren(driver.Point{})
	for _, child := range kids {
		if found, ok := Find(child, match); ok {
			return found, true
		}
	}
	var none V
	return none, false
}

// ScrollsAt appends the scroll views along the frontmost pointer path,
// outermost first. When a view on the path names a scroll target through
// target, the ancestor walk redirects to that target, keeping inner scroll
// views ahead of the redirected target.
func ScrollsAt[V Node[V]](v V, p driver.Point, isScroll func(V) bool, target func(V) (V, bool), parent func(V) (V, bool), out []V) []V {
	base := len(out)
	hasTarget := false
	path, _, _ := pathIn(v, p, make([]step[V], 0, pathLen))
	for _, s := range path {
		if isScroll(s.view) {
			out = append(out, s.view)
		} else if _, ok := target(s.view); ok {
			out = append(out, s.view)
			hasTarget = true
		}
	}
	if !hasTarget {
		return out
	}
	hit := out[base:]
	var revBuf [8]V
	rev := revBuf[:0]
	if len(hit) > len(revBuf) {
		rev = make([]V, 0, len(hit))
	}
	var seenBuf [16]V
	seenSlice := seenBuf[:0]
	var seenMap map[V]bool
	hasSeen := func(x V) bool {
		if seenMap != nil {
			return seenMap[x]
		}
		return slices.Contains(seenSlice, x)
	}
	markSeen := func(x V) {
		if seenMap != nil {
			seenMap[x] = true
			return
		}
		if len(seenSlice) < len(seenBuf) {
			seenSlice = append(seenSlice, x)
			return
		}
		seenMap = make(map[V]bool, len(seenSlice)+4)
		for _, s := range seenSlice {
			seenMap[s] = true
		}
		seenMap[x] = true
	}
	for _, n := range slices.Backward(hit) {
		if hasSeen(n) {
			continue
		}
		markSeen(n)
		if isScroll(n) {
			rev = append(rev, n)
			continue
		}
		if next, ok := target(n); ok && !hasSeen(next) {
			cur := next
			for !hasSeen(cur) {
				markSeen(cur)
				if isScroll(cur) {
					rev = append(rev, cur)
				} else if chained, ok := target(cur); ok && !hasSeen(chained) {
					cur = chained
					continue
				}
				par, hasParent := parent(cur)
				if !hasParent {
					break
				}
				cur = par
			}
			break
		}
	}
	out = out[:base]
	for _, r := range slices.Backward(rev) {
		out = append(out, r)
	}
	return out
}
