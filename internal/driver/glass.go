package driver

import (
	"math"
	"time"
)

const (
	// glassSwellMaxDelta matches macOS 27's measured ~1.078x interactive
	// Liquid Glass press swell on compact buttons and pills.
	glassSwellMaxDelta = 0.08
	// glassSwellMinDelta keeps large glass surfaces visibly responsive
	// without ballooning past their neighbors.
	glassSwellMinDelta = 0.02
	// glassSwellExpandPoints caps the total visual expansion of larger
	// glass panes to ~6pt per side before hitting glassSwellMinDelta.
	glassSwellExpandPoints = 12.0

	glassSwellPressResponse   = 0.22 // seconds
	glassSwellPressDamping    = 0.85
	glassSwellReleaseResponse = 0.30 // seconds
	glassSwellReleaseDamping  = 0.82
	glassSwellSettleEps       = 1e-3
)

// GlassSwellDelta returns the fractional scale increase for an interactive
// Liquid Glass box of size w by h points at full press (progress = 1).
// Compact buttons (<=150pt) swell by 8%, matching macOS 27's interactive
// glass (~1.08x), tapering down to 2% for large surfaces so they do not
// balloon out of bounds.
func GlassSwellDelta(w, h Points) float64 {
	if w <= 0 || h <= 0 {
		return 0
	}
	longest := max(float64(w), float64(h))
	return min(glassSwellMaxDelta, max(glassSwellMinDelta, glassSwellExpandPoints/longest))
}

// GlassSwellScale returns the uniform scale factor for an interactive Liquid
// Glass box of size w by h points at press progress (0 at rest, 1 at full
// press). Under ReduceMotion or non-positive progress/size it returns 1.
func GlassSwellScale(w, h Points, progress float64, reduceMotion bool) float64 {
	if reduceMotion || progress <= 0 || w <= 0 || h <= 0 {
		return 1
	}
	return 1 + GlassSwellDelta(w, h)*progress
}

// GlassSwell tracks an interactive Liquid Glass view's press swell progress
// (0 at rest, 1 when pressed) using exact analytical 1D spring physics so
// rapid presses and releases reverse smoothly with continuous velocity and
// settle to exact rest with zero idle frames.
type GlassSwell struct {
	value       float64
	velocity    float64
	target      float64
	start       time.Duration
	responseSec float64
	zeta        float64
	active      bool
}

// Press starts or retargets the swell toward full press (1). Under
// reduceMotion it snaps immediately to 1 without starting spring motion so
// drawn-glass backends can still show a subtle press highlight while
// GlassSwellScale stays at 1.
func (g *GlassSwell) Press(now time.Duration, reduceMotion bool) {
	if g.active {
		g.Step(now)
	}
	g.target = 1
	if reduceMotion {
		g.value, g.velocity, g.active = 1, 0, false
		return
	}
	g.start = now
	g.responseSec = glassSwellPressResponse
	g.zeta = glassSwellPressDamping
	g.active = true
}

// Release starts or retargets the swell back toward rest (0). Under
// reduceMotion it snaps immediately to 0.
func (g *GlassSwell) Release(now time.Duration, reduceMotion bool) {
	if g.active {
		g.Step(now)
	}
	g.target = 0
	if reduceMotion || (g.value == 0 && g.velocity == 0) {
		g.value, g.velocity, g.active = 0, 0, false
		return
	}
	g.start = now
	g.responseSec = glassSwellReleaseResponse
	g.zeta = glassSwellReleaseDamping
	g.active = true
}

// Reset immediately returns the swell to rest (0) with no active motion.
func (g *GlassSwell) Reset() {
	*g = GlassSwell{}
}

// Step advances the spring to now, returning the clamped press progress (>= 0)
// and whether the spring is still moving.
func (g *GlassSwell) Step(now time.Duration) (float64, bool) {
	if !g.active {
		return max(g.value, 0), false
	}
	dt := (now - g.start).Seconds()
	if dt < 0 {
		dt = 0
	}
	w0 := 2 * math.Pi / g.responseSec
	y, v, settled := evalSpring1D(g.value-g.target, g.velocity, w0, g.zeta, dt, glassSwellSettleEps)
	g.start = now
	if settled {
		g.value = g.target
		g.velocity = 0
		g.active = false
		return max(g.value, 0), false
	}
	g.value = g.target + y
	g.velocity = v
	return max(g.value, 0), true
}

// Value returns the current non-negative press progress without advancing time.
func (g *GlassSwell) Value() float64 {
	if g == nil || g.value <= 0 {
		return 0
	}
	return g.value
}

// Target returns the current target (1 while pressed, 0 while released).
func (g *GlassSwell) Target() float64 {
	if g == nil {
		return 0
	}
	return g.target
}

// Active reports whether the spring needs further frame ticks.
func (g *GlassSwell) Active() bool {
	return g != nil && g.active
}

// Rest reports whether the swell is settled at 0 with no running motion.
func (g *GlassSwell) Rest() bool {
	return g == nil || (!g.active && g.value == 0 && g.target == 0)
}
