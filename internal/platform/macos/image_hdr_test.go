//go:build darwin && !ios

package macos

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

func testJPEGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.SetRGBA(x, y, color.RGBA{240, 200, 120, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestImageViewHDRDynamicRangeToggle(t *testing.T) {
	data := testJPEGBytes(t)

	onMain(func() {
		loadAppKit()
		s := &surface{
			animator: driver.NewAnimator(nil),
		}
		s.EnableImages()
		v := s.create(driver.KindImage, 1)
		s.views = []*view{nil, v}
		defer s.delete(v, false)

		iv := v.image.(*apple.ImageView)
		loaded := make(chan driver.Event, 4)
		iv.Dispatch = func(ev driver.Event) {
			if ev.Kind == driver.EventLoad || ev.Kind == driver.EventError {
				loaded <- ev
			}
		}
		pumpUntilLoad := func() {
			deadline := time.Now().Add(5 * time.Second)
			runLoop := objc.ID(apple.Class("NSRunLoop")).Send(sel("currentRunLoop"))
			nsDate := objc.ID(apple.Class("NSDate"))
			for {
				select {
				case ev := <-loaded:
					if ev.Kind != driver.EventLoad {
						t.Fatalf("image load failed: %+v", ev)
					}
					return
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for image load")
				}
				until := nsDate.Send(sel("dateWithTimeIntervalSinceNow:"), 0.01)
				runLoop.Send(sel("runUntilDate:"), until)
			}
		}

		present := iv.HDR.(*macHDRImagePresenter)
		iv.Layout(apple.CGSize{Width: 64, Height: 64})

		// 1. Default SDR (HDR: false): presenter stays idle without creating an HDR NSImageView.
		iv.Configure(&driver.ImageConfig{
			Source:     driver.ImageSource{Data: data},
			ResizeMode: driver.Cover,
		})
		iv.Start(2)
		if present.imgView != 0 {
			t.Fatalf("default SDR created NSImageView unexpectedly")
		}
		pumpUntilLoad()
		if present.imgView != 0 {
			t.Fatalf("after SDR load, imgView = %v, want 0", present.imgView)
		}

		// 2. Opt-in HDR (HDR: true): NSImageView is created with NSImageDynamicRangeHigh (2).
		iv.Configure(&driver.ImageConfig{
			Source:     driver.ImageSource{Data: data},
			ResizeMode: driver.Cover,
			HDR:        true,
		})
		iv.Start(2)
		if present.imgView == 0 {
			t.Fatal("opt-in HDR did not create NSImageView")
		}
		if objc.Send[bool](present.imgView, sel("respondsToSelector:"), selPreferredImageDynamicRange) {
			got := objc.Send[int](present.imgView, selPreferredImageDynamicRange)
			if got != nsImageDynamicRangeHigh {
				t.Fatalf("HDR=true preferredImageDynamicRange = %d, want %d (NSImageDynamicRangeHigh)", got, nsImageDynamicRangeHigh)
			}
		}
		if present.imgView.Send(sel("image")) == 0 {
			t.Fatal("HDR=true NSImageView has nil image")
		}
		if objc.Send[bool](present.clipView, sel("isHidden")) {
			t.Fatal("HDR=true clipView is hidden, want visible")
		}

		// 3. Toggle back to SDR (HDR: false): preferredImageDynamicRange resets to Standard (0) and hides.
		iv.Configure(&driver.ImageConfig{
			Source:     driver.ImageSource{Data: data},
			ResizeMode: driver.Cover,
			HDR:        false,
		})
		iv.Start(2)
		if objc.Send[bool](present.imgView, sel("respondsToSelector:"), selPreferredImageDynamicRange) {
			got := objc.Send[int](present.imgView, selPreferredImageDynamicRange)
			if got != nsImageDynamicRangeStandard {
				t.Fatalf("HDR=false preferredImageDynamicRange = %d, want %d (NSImageDynamicRangeStandard)", got, nsImageDynamicRangeStandard)
			}
		}
		if present.imgView.Send(sel("image")) != 0 {
			t.Fatal("HDR=false NSImageView retained image")
		}
		if !objc.Send[bool](present.clipView, sel("isHidden")) {
			t.Fatal("HDR=false clipView is visible, want hidden")
		}
	})
}
