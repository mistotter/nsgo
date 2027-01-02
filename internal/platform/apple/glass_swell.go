//go:build darwin

package apple

import (
	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

const glassSwellAnimKey = "nsgo.glassSwell"

// SetGlassSwell applies or clears an interactive Liquid Glass press swell
// transform on layer (the backing CALayer of NSGlassEffectView on macOS or
// UIVisualEffectView on iOS) without modifying layer's class or anchorPoint.
// Under reduceMotion it snaps layer back to identity without animation.
func SetGlassSwell(layer objc.ID, w, h float64, pressed, reduceMotion bool) {
	if layer == 0 {
		return
	}
	scale := 1.0
	if pressed && !reduceMotion {
		scale = driver.GlassSwellScale(driver.Points(w), driver.Points(h), 1, false)
	}
	target := identityTransform3D
	if scale != 1 {
		size, anchor := resolveTransformGeometry(layer, nil)
		if size.Width <= 0 && w > 0 {
			size.Width = w
		}
		if size.Height <= 0 && h > 0 {
			size.Height = h
		}
		target, _ = transformForGeometry(size, anchor, driver.Transform{Scale: float32(scale)}, driver.Point{}, 0)
	}

	shown := layer.Send(sel("presentationLayer"))
	if shown == 0 {
		shown = layer
	}
	fromVal := shown.Send(selValueForKey, NSString("transform"))

	WithoutAnimation(func() {
		setLayerTransform(layer, target, nil)
		if reduceMotion {
			layer.Send(selRemoveAnimation, NSString(glassSwellAnimKey))
			return
		}
		toVal := objc.ID(Class("NSValue")).Send(sel("valueWithCATransform3D:"), target)
		if fromVal != 0 && objc.Send[bool](fromVal, sel("isEqual:"), toVal) {
			layer.Send(selRemoveAnimation, NSString(glassSwellAnimKey))
			return
		}
		var anim objc.ID
		if springClass := Class("CASpringAnimation"); springClass != 0 {
			anim = objc.ID(springClass).Send(selAnimationWithPath, NSString("transform"))
			anim.Send(sel("setMass:"), 1.0)
			if pressed {
				anim.Send(sel("setStiffness:"), 420.0)
				anim.Send(sel("setDamping:"), 28.0)
			} else {
				anim.Send(sel("setStiffness:"), 260.0)
				anim.Send(sel("setDamping:"), 22.0)
			}
			dur := objc.Send[float64](anim, sel("settlingDuration"))
			if dur <= 0 {
				dur = 0.25
			}
			anim.Send(sel("setDuration:"), dur)
		} else {
			anim = objc.ID(Class("CABasicAnimation")).Send(selAnimationWithPath, NSString("transform"))
			if pressed {
				anim.Send(sel("setDuration:"), 0.12)
			} else {
				anim.Send(sel("setDuration:"), 0.20)
			}
			anim.Send(sel("setTimingFunction:"), timing(driver.Curve{X1: 0.2, Y1: 0, X2: 0, Y2: 1}))
		}
		if fromVal != 0 {
			anim.Send(sel("setFromValue:"), fromVal)
		}
		anim.Send(sel("setToValue:"), toVal)
		if rate := ScreenRate(layer.Send(sel("delegate"))); rate > 0 {
			SetAnimationFrameRate(anim, rate)
		}
		layer.Send(selAddAnimation, anim, NSString(glassSwellAnimKey))
	})
}

// ClearGlassSwell immediately removes any interactive glass swell animation
// and restores layer's transform to identity.
func ClearGlassSwell(layer objc.ID) {
	if layer == 0 {
		return
	}
	WithoutAnimation(func() {
		layer.Send(selRemoveAnimation, NSString(glassSwellAnimKey))
		setLayerTransform(layer, identityTransform3D, nil)
	})
}

// LayerTransformScaleX returns layer's current model M11 scale component,
// useful for verifying centered scale transforms in native tests.
func LayerTransformScaleX(layer objc.ID) float64 {
	if layer == 0 {
		return 1
	}
	return objc.Send[transform3D](layer, sel("transform")).M11
}
