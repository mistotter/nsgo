//go:build darwin && !ios

package macos

import (
	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

// NSImageDynamicRange values (AppKit/NSImageView.h, macOS 14.0+).
const (
	nsImageDynamicRangeStandard = 0
	nsImageDynamicRangeHigh     = 2
)

var (
	classHDRClipView  objc.Class
	classHDRImageView objc.Class

	selSetPreferredImageDynamicRange = sel("setPreferredImageDynamicRange:")
	selPreferredImageDynamicRange    = sel("preferredImageDynamicRange")
	selSetImageScaling               = sel("setImageScaling:")
	selSetImageFrameStyle            = sel("setImageFrameStyle:")
	selSetImage                      = sel("setImage:")
	selInitWithCGImageSize           = sel("initWithCGImage:size:")
)

type macHDRImagePresenter struct {
	host     objc.ID
	clipView objc.ID
	imgView  objc.ID
	lastImg  uintptr
}

func newMacHDRImagePresenter(host objc.ID) *macHDRImagePresenter {
	return &macHDRImagePresenter{host: host}
}

func (p *macHDRImagePresenter) ensureViews() {
	if p.imgView != 0 || p.host == 0 {
		return
	}
	if classHDRClipView == 0 {
		classHDRClipView = register("NsgoHDRClipView", apple.Class("NSView"), nil, []objc.MethodDef{
			{Cmd: sel("isFlipped"), Fn: apple.AnswerYes},
			{Cmd: sel("hitTest:"), Fn: func(objc.ID, objc.SEL, apple.CGPoint) objc.ID { return 0 }},
		})
	}
	if classHDRImageView == 0 {
		classHDRImageView = register("NsgoHDRImageView", apple.Class("NSImageView"), nil, []objc.MethodDef{
			{Cmd: sel("hitTest:"), Fn: func(objc.ID, objc.SEL, apple.CGPoint) objc.ID { return 0 }},
		})
	}
	clip := objc.ID(classHDRClipView).Send(selNew)
	apple.Msg(clip, selSetWantsLayer, 1)
	clip.Send(sel("setAccessibilityElement:"), false)

	iv := objc.ID(classHDRImageView).Send(selNew)
	const (
		nsImageScaleAxesIndependently = 1
		nsImageFrameNone              = 0
	)
	iv.Send(selSetImageScaling, uint(nsImageScaleAxesIndependently))
	iv.Send(selSetImageFrameStyle, uint(nsImageFrameNone))
	iv.Send(sel("setEditable:"), false)
	iv.Send(sel("setAccessibilityElement:"), false)
	// AppKit defaults NSImageView to ConstrainedHigh on macOS 14+; force Standard
	// until explicitly opted in.
	if objc.Send[bool](iv, sel("respondsToSelector:"), selSetPreferredImageDynamicRange) {
		iv.Send(selSetPreferredImageDynamicRange, int(nsImageDynamicRangeStandard))
	}

	clip.Send(sel("addSubview:"), iv)
	p.host.Send(sel("addSubview:"), clip)
	p.clipView = clip
	p.imgView = iv
}

func (p *macHDRImagePresenter) Sync(hdr, active bool, img uintptr, bounds, fit apple.CGRect, corners driver.ViewStyle, _ float64) {
	if !hdr && p.imgView == 0 {
		return
	}
	p.ensureViews()
	if p.imgView == 0 {
		return
	}
	if objc.Send[bool](p.imgView, sel("respondsToSelector:"), selSetPreferredImageDynamicRange) {
		rng := nsImageDynamicRangeStandard
		if hdr {
			rng = nsImageDynamicRangeHigh
		}
		p.imgView.Send(selSetPreferredImageDynamicRange, int(rng))
	}
	if !active || img == 0 {
		if p.lastImg != 0 {
			p.imgView.Send(selSetImage, objc.ID(0))
			p.lastImg = 0
		}
		p.clipView.Send(selSetHidden, true)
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
		nsImg := objc.ID(apple.Class("NSImage")).Send(selAlloc).Send(selInitWithCGImageSize, img, apple.CGSize{})
		p.imgView.Send(selSetImage, nsImg)
		nsImg.Send(selRelease)
		p.lastImg = img
	}
	p.clipView.Send(selSetHidden, false)
}

func (p *macHDRImagePresenter) Close() {
	if p.clipView != 0 {
		if layer := p.clipView.Send(selLayer); layer != 0 {
			apple.ForgetHolder(layer)
		}
		p.clipView.Send(sel("removeFromSuperview"))
	}
	if p.imgView != 0 {
		p.imgView.Send(selSetImage, objc.ID(0))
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
