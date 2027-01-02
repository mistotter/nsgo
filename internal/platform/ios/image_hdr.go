//go:build ios

package ios

import (
	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

// UIImageDynamicRange values (UIKit/UIImageView.h, iOS 17.0+ / tvOS 17.0+).
const (
	uiImageDynamicRangeStandard = 0
	uiImageDynamicRangeHigh     = 2
)

var (
	selSetPreferredImageDynamicRange = sel("setPreferredImageDynamicRange:")
	selPreferredImageDynamicRange    = sel("preferredImageDynamicRange")
	selSetUIImage                    = sel("setImage:")
	selInitWithCGImageScaleOrient    = sel("initWithCGImage:scale:orientation:")
)

type iosHDRImagePresenter struct {
	host     objc.ID
	clipView objc.ID
	imgView  objc.ID
	lastImg  uintptr
}

func newIOSHDRImagePresenter(host objc.ID) *iosHDRImagePresenter {
	return &iosHDRImagePresenter{host: host}
}

func (p *iosHDRImagePresenter) ensureViews() {
	if p.imgView != 0 || p.host == 0 {
		return
	}
	clip := objc.ID(apple.Class("UIView")).Send(selNew)
	clip.Send(sel("setClipsToBounds:"), true)
	clip.Send(sel("setUserInteractionEnabled:"), false)
	clip.Send(sel("setIsAccessibilityElement:"), false)
	apple.Msg(clip, selSetOpaque, 0)

	iv := objc.ID(apple.Class("UIImageView")).Send(selNew)
	const uiViewContentModeScaleToFill = 0
	iv.Send(sel("setContentMode:"), int(uiViewContentModeScaleToFill))
	iv.Send(sel("setUserInteractionEnabled:"), false)
	iv.Send(sel("setIsAccessibilityElement:"), false)
	if objc.Send[bool](iv, sel("respondsToSelector:"), selSetPreferredImageDynamicRange) {
		iv.Send(selSetPreferredImageDynamicRange, int(uiImageDynamicRangeStandard))
	}

	clip.Send(sel("addSubview:"), iv)
	p.host.Send(sel("addSubview:"), clip)
	p.clipView = clip
	p.imgView = iv
}

func (p *iosHDRImagePresenter) Sync(hdr, active bool, img uintptr, bounds, fit apple.CGRect, corners driver.ViewStyle, scale float64) {
	if !hdr && p.imgView == 0 {
		return
	}
	p.ensureViews()
	if p.imgView == 0 {
		return
	}
	if objc.Send[bool](p.imgView, sel("respondsToSelector:"), selSetPreferredImageDynamicRange) {
		rng := uiImageDynamicRangeStandard
		if hdr {
			rng = uiImageDynamicRangeHigh
		}
		p.imgView.Send(selSetPreferredImageDynamicRange, int(rng))
	}
	if !active || img == 0 {
		if p.lastImg != 0 {
			p.imgView.Send(selSetUIImage, objc.ID(0))
			p.lastImg = 0
		}
		apple.Msg(p.clipView, selSetHidden, 1)
		return
	}
	p.clipView.Send(selSetFrame, bounds)
	p.imgView.Send(selSetFrame, fit)
	if layer := p.clipView.Send(selLayer); layer != 0 {
		clip := corners
		clip.Clip = true
		apple.ClipHolder(layer, &clip, false)
	}
	if p.lastImg != img {
		if scale <= 0 {
			scale = 1
		}
		const uiImageOrientationUp = 0
		uiImg := objc.ID(apple.Class("UIImage")).Send(selAlloc).Send(selInitWithCGImageScaleOrient, img, scale, int(uiImageOrientationUp))
		p.imgView.Send(selSetUIImage, uiImg)
		uiImg.Send(selRelease)
		p.lastImg = img
	}
	apple.Msg(p.clipView, selSetHidden, 0)
}

func (p *iosHDRImagePresenter) Close() {
	if p.clipView != 0 {
		if layer := p.clipView.Send(selLayer); layer != 0 {
			apple.ForgetHolder(layer)
		}
		p.clipView.Send(sel("removeFromSuperview"))
	}
	if p.imgView != 0 {
		p.imgView.Send(selSetUIImage, objc.ID(0))
		p.imgView.Send(selRelease)
		p.imgView = 0
	}
	if p.clipView != 0 {
		p.clipView.Send(selRelease)
		p.clipView = 0
	}
	p.lastImg = 0
	p.host = 0
}
