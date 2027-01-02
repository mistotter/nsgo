package windows

import "github.com/nsgo-dev/nsgo/internal/driver"

// resolveDisplayHDR returns whether display id is in HDR mode, its active
// headroom (>= 1.0), and its scRGB SDR white scale (SDRWhiteLevel / 80,
// defaulting to 1.0 when unknown or not in HDR). When hasLive is true, live
// DisplayConfig values override stale snapshot values from displays.
func resolveDisplayHDR(displays []driver.DisplayInfo, id string, hasLive, liveHDR bool, liveWhiteNits, liveMaxNits float32) (hdr bool, headroom, whiteScale float32) {
	var (
		found        bool
		snapHDR      bool
		snapHeadroom float32
		snapWhite    float32
		snapMax      float32
	)
	for _, d := range displays {
		if d.ID == id {
			found = true
			snapHDR = d.HDR
			snapHeadroom = d.HDRHeadroom
			snapWhite = d.SDRWhiteLevel
			snapMax = d.MaxLuminance
			break
		}
	}
	if !found && !hasLive {
		return false, 1.0, 1.0
	}
	hdr = snapHDR
	if hasLive {
		hdr = liveHDR
	}
	if !hdr {
		return false, 1.0, 1.0
	}
	white := snapWhite
	if hasLive && liveWhiteNits > 0 {
		white = liveWhiteNits
	}
	maxLum := snapMax
	if hasLive && liveMaxNits > 0 {
		maxLum = liveMaxNits
	}
	const scRGBRefNits = 80.0
	whiteScale = 1.0
	if white > 0 {
		whiteScale = white / scRGBRefNits
	}
	headroom = snapHeadroom
	if maxLum > 0 && white > 0 {
		headroom = maxLum / white
	}
	if headroom < 1.0 {
		headroom = 1.0
	}
	return true, headroom, whiteScale
}
