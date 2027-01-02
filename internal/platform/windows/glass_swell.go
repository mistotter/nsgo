//go:build windows

package windows

import (
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// glassSwellState tracks an interactive Liquid Glass view's press swell and
// pointer glow coordinates on Windows.
type glassSwellState struct {
	motion         driver.GlassSwell
	pressX, pressY float32
	held           bool
}

// interactiveGlassAt returns the innermost non-disabled view under at whose
// style enables interactive Liquid Glass, walking ancestors of the deepest hit
// view so pressable children (including overflowing or box-none containers)
// swell their parent's interactive glass while keeping their own press.
func (w *window) interactiveGlassAt(at driver.Point) *view {
	root := w.view(w.root)
	if root == nil {
		return nil
	}
	hit := viewAt(root, at, func(*view) bool { return true })
	for cur := hit; cur != nil; cur = cur.parent {
		if cur.deleted {
			continue
		}
		s := cur.viewStyle()
		if s.Glass != driver.GlassNone && s.GlassInteractive {
			if cur.viewProps().Disabled {
				return nil
			}
			return cur
		}
	}
	return nil
}

// glassPressDown starts swelling the innermost interactive glass view at at.
func (w *window) glassPressDown(at driver.Point) {
	v := w.interactiveGlassAt(at)
	if w.heldGlass != nil && w.heldGlass != v {
		w.glassPressRelease(true)
	}
	if v == nil {
		return
	}
	if v.glassSwell == nil {
		v.glassSwell = &glassSwellState{}
	}
	pt := v.surfacePoint(at)
	v.glassSwell.pressX = float32(pt.X)
	v.glassSwell.pressY = float32(pt.Y)
	v.glassSwell.held = true
	v.glassSwell.motion.Press(w.clockAt(time.Now()), w.motionReduced())
	w.heldGlass = v
	if v.glassSwell.motion.Active() {
		w.animate(v)
	}
	w.redrawView(v)
}

// glassPressMove tracks the pointer inside the held interactive glass view and
// releases the swell smoothly if the pointer leaves its bounds.
func (w *window) glassPressMove(at driver.Point) {
	v := w.heldGlass
	if v == nil || v.deleted || v.glassSwell == nil {
		return
	}
	pt := v.surfacePoint(at)
	sz := frameOf(v).Size
	if pt.X < 0 || pt.Y < 0 || pt.X > sz.Width || pt.Y > sz.Height {
		w.glassPressRelease(true)
		return
	}
	v.glassSwell.pressX = float32(pt.X)
	v.glassSwell.pressY = float32(pt.Y)
	w.redrawView(v)
}

// glassPressRelease ends the active interactive glass press, springing back to
// rest when animate is true (unless ReduceMotion snaps it immediately).
func (w *window) glassPressRelease(animate bool) {
	v := w.heldGlass
	if v == nil {
		return
	}
	w.heldGlass = nil
	gs := v.glassSwell
	if gs == nil {
		return
	}
	gs.held = false
	if animate {
		gs.motion.Release(w.clockAt(time.Now()), w.motionReduced())
	} else {
		gs.motion.Reset()
	}
	if gs.motion.Rest() {
		v.glassSwell = nil
	} else if gs.motion.Active() {
		w.animate(v)
	}
	if !v.deleted {
		w.redrawView(v)
	}
}

// clearGlassSwell immediately cancels any swell on v (e.g. on unmount or when
// GlassEffect / GlassInteractive is disabled).
func (w *window) clearGlassSwell(v *view) {
	if v == nil {
		return
	}
	if w.heldGlass == v {
		w.heldGlass = nil
	}
	if v.glassSwell != nil {
		v.glassSwell = nil
		if !v.deleted {
			w.redrawView(v)
		}
	}
}
