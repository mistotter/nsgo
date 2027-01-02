//go:build ios && nsgotest

package ios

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

func testIOSJPEGBytes(t *testing.T) []byte {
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
	data := testIOSJPEGBytes(t)
	loaded := make(chan driver.Event, 4)

	var (
		host    objc.ID
		s       *surface
		v       *view
		iv      *apple.ImageView
		present *iosHDRImagePresenter
	)

	onMainSync(func() {
		host = objc.ID(apple.Class("UIView")).Send(selNew)
		s = &surface{native: host, animator: driver.NewAnimator(nil), accessories: map[driver.NodeID]*view{}}
		s.env.PixelRatio = 2
		s.EnableImages()
		v = s.create(driver.KindImage, 1)
		s.views, s.root = []*view{nil, v}, 1
		host.Send(selAddSubview, v.native)
		iv = v.image.(*apple.ImageView)
		iv.Dispatch = func(ev driver.Event) {
			if ev.Kind == driver.EventLoad || ev.Kind == driver.EventError {
				loaded <- ev
			}
		}
		present = iv.HDR.(*iosHDRImagePresenter)
		iv.Layout(apple.CGSize{Width: 64, Height: 64})

		// 1. Default SDR (HDR: false): presenter stays idle.
		iv.Configure(&driver.ImageConfig{
			Source:     driver.ImageSource{Data: data},
			ResizeMode: driver.Cover,
		})
		iv.Start(2)
		if present.imgView != 0 {
			t.Errorf("default SDR created UIImageView unexpectedly")
		}
	})

	select {
	case ev := <-loaded:
		if ev.Kind != driver.EventLoad {
			t.Fatalf("initial SDR load failed: %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial SDR image load")
	}

	onMainSync(func() {
		defer host.Send(selRelease)
		defer s.delete(v, false)

		if present.imgView != 0 {
			t.Errorf("after SDR load, imgView = %v, want 0", present.imgView)
		}

		// 2. Opt-in HDR (HDR: true): UIImageView is created with UIImageDynamicRangeHigh (2).
		iv.Configure(&driver.ImageConfig{
			Source:     driver.ImageSource{Data: data},
			ResizeMode: driver.Cover,
			HDR:        true,
		})
		iv.Start(2)
		if present.imgView == 0 {
			t.Fatal("opt-in HDR did not create UIImageView")
		}
		if objc.Send[bool](present.imgView, sel("respondsToSelector:"), selPreferredImageDynamicRange) {
			got := objc.Send[int](present.imgView, selPreferredImageDynamicRange)
			if got != uiImageDynamicRangeHigh {
				t.Errorf("HDR=true preferredImageDynamicRange = %d, want %d (UIImageDynamicRangeHigh)", got, uiImageDynamicRangeHigh)
			}
		}
		if present.imgView.Send(sel("image")) == 0 {
			t.Errorf("HDR=true UIImageView has nil image")
		}
		if objc.Send[bool](present.clipView, sel("isHidden")) {
			t.Errorf("HDR=true clipView is hidden, want visible")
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
			if got != uiImageDynamicRangeStandard {
				t.Errorf("HDR=false preferredImageDynamicRange = %d, want %d (UIImageDynamicRangeStandard)", got, uiImageDynamicRangeStandard)
			}
		}
		if present.imgView.Send(sel("image")) != 0 {
			t.Errorf("HDR=false UIImageView retained image")
		}
		if !objc.Send[bool](present.clipView, sel("isHidden")) {
			t.Errorf("HDR=false clipView is visible, want hidden")
		}
	})
}
