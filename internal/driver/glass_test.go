package driver

import (
	"math"
	"testing"
	"time"
)

func TestGlassSwellScale(t *testing.T) {
	if got := GlassSwellScale(0, 40, 1, false); got != 1 {
		t.Fatalf("zero width scale = %v, want 1", got)
	}
	if got := GlassSwellScale(80, 40, 0, false); got != 1 {
		t.Fatalf("zero progress scale = %v, want 1", got)
	}
	if got := GlassSwellScale(80, 40, 1, true); got != 1 {
		t.Fatalf("reduceMotion scale = %v, want 1", got)
	}
	// Compact button swells by 8% (1.08x).
	if got := GlassSwellScale(60, 60, 1, false); math.Abs(got-1.08) > 1e-6 {
		t.Fatalf("60x60 scale = %v, want 1.08", got)
	}
	// Medium 200x60 pill swells by 12/200 = 6% (1.06x).
	if got := GlassSwellScale(200, 60, 1, false); math.Abs(got-1.06) > 1e-6 {
		t.Fatalf("200x60 scale = %v, want 1.06", got)
	}
	// Large panel floors at 2% (1.02x).
	if got := GlassSwellScale(800, 600, 1, false); math.Abs(got-1.02) > 1e-6 {
		t.Fatalf("800x600 scale = %v, want 1.02", got)
	}
}

func TestGlassSwellMotion(t *testing.T) {
	var g GlassSwell
	if !g.Rest() || g.Active() || g.Value() != 0 {
		t.Fatal("fresh GlassSwell should be at rest")
	}

	t0 := time.Second
	g.Press(t0, false)
	if !g.Active() || g.Target() != 1 {
		t.Fatal("Press should start spring toward 1")
	}
	mid, active := g.Step(t0 + 60*time.Millisecond)
	if !active || mid <= 0.1 {
		t.Fatalf("at +60ms: val=%v active=%v, want moving >0.1", mid, active)
	}
	// Settle at full press.
	now := t0 + 60*time.Millisecond
	for range 120 {
		now += 16 * time.Millisecond
		_, active = g.Step(now)
		if !active {
			break
		}
	}
	if g.Active() || math.Abs(g.Value()-1) > 1e-6 {
		t.Fatalf("press did not settle at 1: val=%v active=%v", g.Value(), g.Active())
	}

	// Release smoothly back to exact 0.
	g.Release(now, false)
	if !g.Active() || g.Target() != 0 {
		t.Fatal("Release should start spring toward 0")
	}
	for range 120 {
		now += 16 * time.Millisecond
		_, active = g.Step(now)
		if !active {
			break
		}
	}
	if !g.Rest() || g.Value() != 0 {
		t.Fatalf("release did not settle at rest: val=%v active=%v", g.Value(), g.Active())
	}

	// ReduceMotion snaps immediately without running frames.
	g.Press(now, true)
	if g.Active() || g.Value() != 1 {
		t.Fatalf("reduceMotion Press: val=%v active=%v, want 1 false", g.Value(), g.Active())
	}
	g.Release(now, true)
	if !g.Rest() || g.Value() != 0 {
		t.Fatalf("reduceMotion Release: val=%v active=%v, want 0 false", g.Value(), g.Active())
	}
}
