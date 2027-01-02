//go:build js && wasm

package web

import (
	"slices"
	"strconv"
	"syscall/js"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// glassSwellState tracks an interactive Liquid Glass view's press swell spring
// and touch illumination position on the web (both HTML-in-Canvas shader and
// CSS fallback modes).
type glassSwellState struct {
	motion         driver.GlassSwell
	pressX, pressY float32
	held           bool
	appliedScale   bool
}

// interactiveGlassAt returns the innermost non-disabled view containing target
// whose style enables interactive Liquid Glass. Because it walks up from target
// without blocking pointer events, pressable children keep their presses while
// their interactive glass ancestor swells.
func (s *surface) interactiveGlassAt(target js.Value) *view {
	for el := target; el.Truthy() && !el.Equal(s.host); el = el.Get("parentElement") {
		v := s.viewOf(el)
		if v == nil || s.view(v.id) != v {
			continue
		}
		vs := v.viewStyle()
		if vs.Glass != driver.GlassNone && vs.GlassInteractive {
			if v.disabled {
				return nil
			}
			return v
		}
	}
	return nil
}

// glassPressDown starts swelling the innermost interactive glass view under e.
func (s *surface) glassPressDown(e js.Value) {
	if e.Get("button").Int() != 0 {
		return
	}
	v := s.interactiveGlassAt(e.Get("target"))
	if s.heldGlass != nil && s.heldGlass != v {
		s.glassPressRelease(-1, true)
	}
	if v == nil {
		return
	}
	if v.glassSwell == nil {
		v.glassSwell = &glassSwellState{}
	}
	r := v.el.Call("getBoundingClientRect")
	v.glassSwell.pressX = float32(e.Get("clientX").Float() - r.Get("left").Float())
	v.glassSwell.pressY = float32(e.Get("clientY").Float() - r.Get("top").Float())
	v.glassSwell.held = true
	v.glassSwell.motion.Press(s.clock(), s.motionReduced())
	s.heldGlass = v
	s.heldGlassPointer = e.Get("pointerId").Int()
	if v.glassSwell.motion.Active() && !slices.Contains(s.glassSwelling, v) {
		s.glassSwelling = append(s.glassSwelling, v)
	}
	s.applyGlassSwell(v)
	s.syncClock()
}

// glassPressMove tracks the pointer inside the held interactive glass view and
// releases the swell smoothly if the pointer leaves its bounds.
func (s *surface) glassPressMove(e js.Value) {
	v := s.heldGlass
	if v == nil || s.view(v.id) != v || v.glassSwell == nil {
		return
	}
	if e.Get("pointerId").Int() != s.heldGlassPointer {
		return
	}
	r := v.el.Call("getBoundingClientRect")
	px := e.Get("clientX").Float() - r.Get("left").Float()
	py := e.Get("clientY").Float() - r.Get("top").Float()
	if px < 0 || py < 0 || px > r.Get("width").Float() || py > r.Get("height").Float() {
		s.glassPressRelease(s.heldGlassPointer, true)
		return
	}
	v.glassSwell.pressX = float32(px)
	v.glassSwell.pressY = float32(py)
	if v.glassActive {
		s.requestGlassPaint()
	}
}

// glassPressRelease ends the active interactive glass press for pointerID (or
// any pointer when pointerID < 0).
func (s *surface) glassPressRelease(pointerID int, animate bool) {
	v := s.heldGlass
	if v == nil || (pointerID >= 0 && pointerID != s.heldGlassPointer) {
		return
	}
	s.heldGlass = nil
	gs := v.glassSwell
	if gs == nil {
		return
	}
	gs.held = false
	if animate {
		gs.motion.Release(s.clock(), s.motionReduced())
	} else {
		gs.motion.Reset()
	}
	s.applyGlassSwell(v)
	if gs.motion.Active() {
		if !slices.Contains(s.glassSwelling, v) {
			s.glassSwelling = append(s.glassSwelling, v)
		}
	} else if gs.motion.Rest() {
		s.glassSwelling = slices.DeleteFunc(s.glassSwelling, func(x *view) bool { return x == v })
		v.glassSwell = nil
	}
	s.syncClock()
}

// clearGlassSwell immediately removes any swell state and inline scale from v.
func (s *surface) clearGlassSwell(v *view) {
	if v == nil {
		return
	}
	if s.heldGlass == v {
		s.heldGlass = nil
	}
	s.glassSwelling = slices.DeleteFunc(s.glassSwelling, func(x *view) bool { return x == v })
	if gs := v.glassSwell; gs != nil {
		if gs.appliedScale && v.el.Truthy() {
			v.el.Get("style").Call("removeProperty", "scale")
		}
		v.glassSwell = nil
		if v.glassActive {
			s.requestGlassPaint()
		}
	}
}

// applyGlassSwell reflects v's current swell progress on screen: via the
// HTML-in-Canvas glass stage when v.glassActive is true, or via CSS's
// individual scale property (which composes cleanly over vs.Transform) in CSS
// fallback mode.
func (s *surface) applyGlassSwell(v *view) {
	if v == nil || v.glassSwell == nil {
		return
	}
	gs := v.glassSwell
	if v.glassActive {
		if gs.appliedScale && v.el.Truthy() {
			v.el.Get("style").Call("removeProperty", "scale")
			gs.appliedScale = false
		}
		s.requestGlassPaint()
		return
	}
	w, h := float64(v.size.Width), float64(v.size.Height)
	if (w <= 0 || h <= 0) && v.el.Truthy() {
		w = v.el.Get("offsetWidth").Float()
		h = v.el.Get("offsetHeight").Float()
	}
	sc := driver.GlassSwellScale(driver.Points(w), driver.Points(h), gs.motion.Value(), s.motionReduced())
	if !v.el.Truthy() {
		return
	}
	if sc != 1 {
		v.el.Get("style").Set("scale", strconv.FormatFloat(sc, 'f', 5, 64))
		gs.appliedScale = true
	} else if gs.appliedScale {
		v.el.Get("style").Call("removeProperty", "scale")
		gs.appliedScale = false
	}
}

// stepGlassSwells advances all running glass swell springs to now.
func (s *surface) stepGlassSwells(now time.Duration) bool {
	if len(s.glassSwelling) == 0 {
		return false
	}
	changed := false
	live := s.glassSwelling[:0]
	for _, v := range s.glassSwelling {
		if v == nil || s.view(v.id) != v || v.glassSwell == nil {
			continue
		}
		gs := v.glassSwell
		if gs.motion.Active() {
			gs.motion.Step(now)
			s.applyGlassSwell(v)
			changed = true
		}
		if gs.motion.Active() {
			live = append(live, v)
		} else if gs.motion.Rest() {
			if gs.appliedScale && v.el.Truthy() {
				v.el.Get("style").Call("removeProperty", "scale")
			}
			v.glassSwell = nil
		}
	}
	clear(s.glassSwelling[len(live):])
	s.glassSwelling = live
	return changed
}
