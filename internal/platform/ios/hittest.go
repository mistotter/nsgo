//go:build ios

package ios

import (
	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

var objectSetClass func(obj objc.ID, class objc.Class) objc.Class

func loadSetClass() {
	if objectSetClass != nil {
		return
	}
	libobjc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	purego.RegisterLibFunc(&objectSetClass, libobjc, "object_setClass")
}

func hitTestMethod() []objc.MethodDef {
	return []objc.MethodDef{{Cmd: sel("hitTest:withEvent:"), Fn: hitTest}}
}

// syncHitTestClass gives v the class with the Go hitTest: override only when
// it has a rule, and the plain class otherwise, so plain views keep UIKit's
// hitTest in C and no Objective-C to Go callback runs for each view tested.
func (v *view) syncHitTestClass() {
	p := v.viewProps()
	want := hitTestNeedsRule(p.PointerEvents, p.HitSlop, v.overflow, v.transformedKids, v.glassInteractive, v.area, v.selectable)
	if want == v.ruleHit {
		return
	}
	v.ruleHit = want
	if v.native == 0 {
		return
	}
	var base, rule objc.Class
	switch v.kind {
	case driver.KindInput:
		base, rule = classInput, classRuleInput
	case driver.KindText:
		base, rule = classText, classRuleText
	case driver.KindScroll:
		return // UIScrollView's own hitTest answers scroll views
	default:
		base, rule = classView, classRuleView
	}
	if base == 0 || rule == 0 {
		return
	}
	if want {
		loadSetClass()
		objectSetClass(v.native, rule)
	} else {
		loadSetClass()
		objectSetClass(v.native, base)
	}
}

// containerHitTest is NsgoContainer's hitTest: a view whose children sit in a
// holder takes a hit empty of children as itself, not as the holder, so
// returning nil lets UIKit continue to the holding view.
func containerHitTest(self objc.ID, cmd objc.SEL, p apple.CGPoint, event objc.ID) objc.ID {
	hit := apple.SendSuperPointEvent(self, cmd, p, event)
	if hit == self {
		return 0
	}
	return hit
}

// hitTest is UIKit's hit test of a rule view at p, in its own coordinates:
// pointer events, hit slop, overflow, glass and selection knobs, following
// NSH's NshView::hit (native_view.rs). Plain views have no Go override and
// UIKit answers them itself.
func hitTest(self objc.ID, cmd objc.SEL, p apple.CGPoint, event objc.ID) objc.ID {
	v := views[self]
	if v == nil || v.native != self {
		return apple.SendSuperPointEvent(self, cmd, p, event)
	}
	pe := v.viewProps().PointerEvents
	if pe == driver.PointerEventsNone {
		return 0
	}
	b := objc.Send[apple.CGRect](self, selBounds)
	frame := driver.Bounds{Size: driver.Size{Width: driver.Points(b.Size.Width), Height: driver.Points(b.Size.Height)}}
	at := driver.Point{X: driver.Points(p.X - b.Origin.X), Y: driver.Points(p.Y - b.Origin.Y)}
	own, children, _ := driver.ReachView(frame.Size, v.viewProps(), v.overflow, v.transformedKids, v.shownClipPath(), at)
	visible := func() bool {
		return !objc.Send[bool](self, sel("isHidden")) &&
			objc.Send[bool](self, sel("isUserInteractionEnabled")) &&
			objc.Send[float64](self, sel("alpha")) > 0.01
	}
	if !frame.Contains(at) {
		if !visible() {
			return 0
		}
		// A selection's knobs stand out of its text or its area.
		if v.reachesEnds(p) {
			return self
		}
		if v.surface != nil {
			if sl := v.surface.selecting; sl != nil && sl.area == v {
				for _, h := range sl.handles {
					if h == 0 {
						continue
					}
					local := objc.Send[apple.CGPoint](self, sel("convertPoint:toView:"), p, h)
					if hit := h.Send(cmd, local, event); hit != 0 {
						return hit
					}
				}
			}
		}
		if children && (pe == driver.PointerEventsAuto || pe == driver.PointerEventsBoxNone) {
			subs := self.Send(sel("subviews"))
			for i := objc.Send[int](subs, sel("count")) - 1; i >= 0; i-- {
				sub := subs.Send(sel("objectAtIndex:"), i)
				local := objc.Send[apple.CGPoint](self, sel("convertPoint:toView:"), p, sub)
				if hit := sub.Send(cmd, local, event); hit != 0 {
					return v.unlessBelow(hit, cmd, p, event)
				}
			}
		}
		if !own {
			return 0
		}
		if v.slopYields(self, cmd, p, event) {
			return 0
		}
		if v.glassInteractive && v.backdrop != 0 {
			return v.glassHit(cmd, p, event)
		}
		return self
	}
	if pe == driver.PointerEventsBoxOnly {
		if !visible() {
			return 0
		}
		if v.glassInteractive && v.backdrop != 0 {
			return v.glassHit(cmd, p, event)
		}
		return self
	}
	hit := apple.SendSuperPointEvent(self, cmd, p, event)
	backdropHit := v.isBackdropHit(hit)
	switch {
	case !own && !children:
		return 0
	case !children && hit != 0: // box-only
		if v.glassInteractive && v.backdrop != 0 {
			return v.glassHit(cmd, p, event)
		}
		return self
	case !own && (hit == self || backdropHit): // box-none
		return 0
	case !own && hit != 0:
		return v.unlessBelow(hit, cmd, p, event)
	}
	if v.glassInteractive && v.backdrop != 0 && hit != 0 && !backdropHit {
		if hit == self || ((v.pressable() || v.events.Has(driver.EventPan)) && !childTakesTouch(hit, self)) {
			return v.glassHit(cmd, p, event)
		}
	}
	return hit
}

// unlessBelow is hit, which v passes on from a view in it while it takes nothing at p itself, or 0 when hit is reached only by its hit slop and yields to a sibling below v. The siblings in v below hit had their turn in its own hit test.
func (v *view) unlessBelow(hit objc.ID, cmd objc.SEL, p apple.CGPoint, event objc.ID) objc.ID {
	if !boundsHold(v.native, hit, v.native, p) && v.slopYields(hit, cmd, p, event) {
		return 0
	}
	return hit
}

// slopYields reports whether slop, which is v or a view in it that only its hit slop has at p, yields to a sibling below v that takes presses and holds p in its own bounds. It does not where slop lies on top of that sibling (driver.SlopPick). p is in v's coordinates.
func (v *view) slopYields(slop objc.ID, cmd objc.SEL, p apple.CGPoint, event objc.ID) bool {
	self := v.native
	sup := self.Send(selSuperview)
	if sup == 0 {
		return false
	}
	for slop != self && (views[slop] == nil || views[slop].native != slop) {
		slop = slop.Send(selSuperview) // a part of its glass
	}
	b := objc.Send[apple.CGRect](slop, selBounds)
	at := objc.Send[apple.CGPoint](self, sel("convertPoint:toView:"), p, slop)
	near := driver.ReachedSelf(driver.Size{Width: driver.Points(b.Size.Width), Height: driver.Points(b.Size.Height)}, false, true,
		driver.Point{X: driver.Points(at.X - b.Origin.X), Y: driver.Points(at.Y - b.Origin.Y)}).Near
	on := apple.CGPoint{X: float64(near.X) + b.Origin.X, Y: float64(near.Y) + b.Origin.Y}

	subs := sup.Send(sel("subviews"))
	below := false
	for i := objc.Send[int](subs, sel("count")) - 1; i >= 0; i-- {
		sub := subs.Send(sel("objectAtIndex:"), i)
		if sub == self {
			below = true
			continue
		}
		if !below {
			continue
		}
		local := objc.Send[apple.CGPoint](self, sel("convertPoint:toView:"), p, sub)
		hit := sub.Send(cmd, local, event)
		if hit == 0 || !boundsHold(sup, hit, sub, local) {
			continue
		}
		if !holdsPress(hit, sup) {
			return false
		}
		local = objc.Send[apple.CGPoint](slop, sel("convertPoint:toView:"), on, sub)
		hit = sub.Send(cmd, local, event)
		return hit == 0 || !boundsHold(sup, hit, sub, local) || !holdsPress(hit, sup)
	}
	return false
}

// boundsHold reports whether hit, or a view between it and stop, holds p in its own bounds rather than merely in a hit slop. p is in the coordinates of from.
func boundsHold(stop, hit, from objc.ID, p apple.CGPoint) bool {
	for n := hit; n != 0 && n != stop; n = n.Send(selSuperview) {
		local := objc.Send[apple.CGPoint](from, sel("convertPoint:toView:"), p, n)
		b := objc.Send[apple.CGRect](n, selBounds)
		if local.X >= b.Origin.X && local.Y >= b.Origin.Y &&
			local.X < b.Origin.X+b.Size.Width && local.Y < b.Origin.Y+b.Size.Height {
			return true
		}
	}
	return false
}

// holdsPress reports whether hit, or a view between it and stop, keeps the hit slop of its siblings out (driver.HoldsPress).
func holdsPress(hit, stop objc.ID) bool {
	for n := hit; n != 0 && n != stop; n = n.Send(selSuperview) {
		if c := views[n]; c != nil && driver.HoldsPress(c.kind, c.events, c.viewProps()) {
			return true
		}
	}
	return false
}

// isBackdropHit reports whether hit is v's backdrop view or a subview inside it.
func (v *view) isBackdropHit(hit objc.ID) bool {
	return hit != 0 && v.backdrop != 0 && (hit == v.backdrop || objc.Send[bool](hit, selIsDescendant, v.backdrop))
}

// glassHit returns the view inside v's interactive glass backdrop that should
// receive touches at p, falling back to its content view when p is in hitSlop
// outside the backdrop's bounds.
func (v *view) glassHit(cmd objc.SEL, p apple.CGPoint, event objc.ID) objc.ID {
	if v.backdrop == 0 {
		return v.native
	}
	local := objc.Send[apple.CGPoint](v.native, sel("convertPoint:toView:"), p, v.backdrop)
	if hit := v.backdrop.Send(cmd, local, event); hit != 0 {
		return hit
	}
	if content := v.backdrop.Send(sel("contentView")); content != 0 {
		return content
	}
	return v.backdrop
}

// childTakesTouch reports whether hit, or any ancestor below stop, handles its
// own touches (an interactive child, editor, scroll/web/video/native view,
// selectable text, or nested interactive glass) and should keep the touch rather
// than routing it to stop's interactive glass backdrop.
func childTakesTouch(hit, stop objc.ID) bool {
	owner := views[stop]
	for n := hit; n != 0 && n != stop; n = n.Send(selSuperview) {
		if owner != nil && (n == owner.container || owner.isBackdropHit(n)) {
			continue
		}
		c := views[n]
		if c == nil {
			return true
		}
		if c.native != n && n != c.container {
			return true
		}
		if c.kind == driver.KindInput || c.kind == driver.KindScroll || c.kind == driver.KindWeb ||
			c.kind == driver.KindVideo || c.kind == driver.KindNative {
			return true
		}
		if c.pressable() || c.events != 0 || c.area || c.selectable == driver.SelectableOn || c.glassInteractive || c.hasContextMenu() {
			return true
		}
	}
	return false
}
