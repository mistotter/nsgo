package windows

import (
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestResolveDisplayHDR(t *testing.T) {
	displays := []driver.DisplayInfo{
		{ID: `\\.\DISPLAY1`, HDR: false, HDRHeadroom: 1.0, SDRWhiteLevel: 200, MaxLuminance: 400},
		{ID: `\\.\DISPLAY2`, HDR: true, HDRHeadroom: 4.0, SDRWhiteLevel: 200, MaxLuminance: 800},
	}

	// SDR display always resolves to headroom=1, whiteScale=1.
	hdr, head, scale := resolveDisplayHDR(displays, `\\.\DISPLAY1`, false, false, 0, 0)
	if hdr || head != 1.0 || scale != 1.0 {
		t.Fatalf("SDR display = (%v, %g, %g), want (false, 1, 1)", hdr, head, scale)
	}

	// HDR display resolves headroom=4.0 and whiteScale=200/80=2.5.
	hdr, head, scale = resolveDisplayHDR(displays, `\\.\DISPLAY2`, false, false, 0, 0)
	if !hdr || math.Abs(float64(head-4.0)) > 1e-4 || math.Abs(float64(scale-2.5)) > 1e-4 {
		t.Fatalf("HDR display = (%v, %g, %g), want (true, 4, 2.5)", hdr, head, scale)
	}

	// Live SDR brightness slider raised to 400 nits halves headroom (800/400 = 2.0) and raises whiteScale (400/80 = 5.0).
	hdr, head, scale = resolveDisplayHDR(displays, `\\.\DISPLAY2`, true, true, 400, 0)
	if !hdr || math.Abs(float64(head-2.0)) > 1e-4 || math.Abs(float64(scale-5.0)) > 1e-4 {
		t.Fatalf("live slider 400nit = (%v, %g, %g), want (true, 2, 5)", hdr, head, scale)
	}

	// Live HDR toggled off returns SDR immediately.
	hdr, head, scale = resolveDisplayHDR(displays, `\\.\DISPLAY2`, true, false, 200, 0)
	if hdr || head != 1.0 || scale != 1.0 {
		t.Fatalf("live HDR off = (%v, %g, %g), want (false, 1, 1)", hdr, head, scale)
	}

	// Unknown display falls back to SDR.
	hdr, head, scale = resolveDisplayHDR(displays, `\\.\DISPLAY9`, false, false, 0, 0)
	if hdr || head != 1.0 || scale != 1.0 {
		t.Fatalf("unknown display = (%v, %g, %g), want (false, 1, 1)", hdr, head, scale)
	}
}
