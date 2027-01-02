//go:build darwin

package apple

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestDecodedCacheKeySeparatesHDRAndSDR(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.SetRGBA(0, 0, color.RGBA{255, 255, 255, 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	src := driver.ImageSource{Data: buf.Bytes()}
	sdrKey, ok1 := makeDecodedKey(src, request{ratio: 2, scale: 1, hdr: false})
	hdrKey, ok2 := makeDecodedKey(src, request{ratio: 2, scale: 1, hdr: true})
	if !ok1 || !ok2 {
		t.Fatalf("makeDecodedKey ok = (%v, %v), want (true, true)", ok1, ok2)
	}
	if sdrKey == hdrKey {
		t.Fatal("decodedCacheKey did not distinguish hdr=false from hdr=true")
	}
}
