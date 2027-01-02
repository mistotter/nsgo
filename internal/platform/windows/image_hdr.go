//go:build windows

package windows

import (
	"bytes"
	"context"
	"math"
	"slices"
	"time"
	"unsafe"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/exif"
	"github.com/nsgo-dev/nsgo/internal/platform/hdrgainmap"
)

// pictureGainMap holds an upright decoded gain-map bitmap and its parsed
// Ultra HDR / ISO 21496-1 / Adobe XMP metadata.
type pictureGainMap struct {
	meta          hdrgainmap.Metadata
	width, height int
	pix           []byte // upright premultiplied BGRA (4 bytes/pixel)
}

func (p *picture) hasGainMap() bool {
	return p != nil && p.gainMap != nil && p.gainMap.width > 0 && p.gainMap.height > 0 && len(p.gainMap.pix) >= p.gainMap.width*p.gainMap.height*4
}

func (p *picture) gainMapBytes() int64 {
	if p == nil || p.gainMap == nil {
		return 0
	}
	return int64(len(p.gainMap.pix))
}

// attachGainMap inspects JPEG bytes for an Ultra HDR / ISO 21496-1 / Adobe XMP
// gain map and attaches the decoded upright gain map to pic. Non-HDR JPEGs and
// malformed gain-map containers are silently ignored so SDR rendering proceeds.
func attachGainMap(ctx context.Context, pic *picture, data []byte) {
	if pic == nil || pic.svg || len(pic.frames) != 1 || ctx.Err() != nil {
		return
	}
	container, ok := hdrgainmap.ParseJPEG(data)
	if !ok {
		return
	}
	gmPic, err := decodeRequestedImage(ctx, container.GainMapJPEG, imageDecodeRequest{still: true})
	if err != nil || gmPic == nil {
		if gmPic != nil {
			gmPic.free()
		}
		return
	}
	defer gmPic.free()
	if len(gmPic.frames) == 0 || gmPic.width <= 0 || gmPic.height <= 0 {
		return
	}
	// Per Ultra HDR / ISO 21496-1, when the secondary gain map carries no EXIF
	// orientation of its own, apply the primary image's EXIF orientation so
	// base and gain-map pixels align upright.
	if primaryTurn := exif.Orientation(bytes.NewReader(data)); primaryTurn != 1 && exif.Orientation(bytes.NewReader(container.GainMapJPEG)) == 1 {
		if turned, terr := gmPic.upright(primaryTurn); terr == nil && turned != nil {
			gmPic = turned
			defer gmPic.free()
		}
	}
	n := gmPic.width * gmPic.height * 4
	if len(gmPic.frames[0].Pix) < n {
		return
	}
	pix := make([]byte, n)
	copy(pix, gmPic.frames[0].Pix[:n])
	pic.gainMap = &pictureGainMap{
		meta:   container.Metadata,
		width:  gmPic.width,
		height: gmPic.height,
		pix:    pix,
	}
}

// hdrImageSurface renders an opt-in HDR gain-map image into a DirectComposition
// scRGB FP16 swap chain (DXGI_FORMAT_R16G16B16A16_FLOAT +
// DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709), composited via a DirectComposition
// portal so views above and below stack identically to SDR images.
type hdrImageSurface struct {
	w          *window
	portal     *portal
	swap       *comObject // IDXGISwapChain1 (R16G16B16A16_FLOAT scRGB)
	target     *comObject // ID2D1Bitmap1 wrapping swap back buffer
	bmp        *comObject // ID2D1Bitmap1 (R16G16B16A16_FLOAT) composited gain-map pixels
	blur       *comObject // ID2D1Effect Gaussian blur
	boundSwap  *comObject
	swapW      uint32
	swapH      uint32
	scale      float32
	generation uint64
	failedGen  uint64

	// Cached inputs so unchanged frames skip CPU gain-map recompositing and
	// swap-chain presentation.
	bmpPic          *picture
	bmpHeadroom     float32
	bmpWhiteScale   float32
	bmpGen          uint64
	drawnPic        *picture
	drawnFit        rectF
	drawnSampling   driver.ImageSampling
	drawnBlur       driver.Points
	drawnHeadroom   float32
	drawnWhiteScale float32
	drawnScale      float32
	drawnSwapW      uint32
	drawnSwapH      uint32
	dirty           bool
}

func (w *window) displayHDR() (hdr bool, headroom, whiteScale float32) {
	if w == nil {
		return false, 1.0, 1.0
	}
	if d, ok := displayColorSeen[w.env.DisplayID]; ok {
		return resolveDisplayHDR(w.env.Displays, w.env.DisplayID, true, d.hdr, d.sdrWhiteLevel, d.maxLuminance)
	}
	return resolveDisplayHDR(w.env.Displays, w.env.DisplayID, false, false, 0, 0)
}

func (w *window) wantsHDRImage(v *view) bool {
	if w == nil || v == nil || v.deleted || v.kind != driver.KindImage {
		return false
	}
	if !v.imageConfig().HDR || !v.source.pic.hasGainMap() {
		return false
	}
	if v.hdrImage != nil && v.hdrImage.failedGen == gfxGeneration {
		return false
	}
	hdr, headroom, _ := w.displayHDR()
	return hdr && headroom > 1.0
}

func (w *window) canDrawHDRImage(v *view, tint driver.Color, r rectF) bool {
	if tint != 0 || r.empty() || !w.wantsHDRImage(v) {
		return false
	}
	if v.source.alpha(time.Now()) < 1 {
		return false
	}
	return v.hdrImage != nil && v.hdrImage.portal != nil
}

// syncImageHDRView ensures v has an HDR portal when it wants HDR display on
// an HDR screen, or releases it otherwise.
func (w *window) syncImageHDRView(v *view) {
	if w == nil || v == nil {
		return
	}
	if !w.wantsHDRImage(v) {
		w.releaseImageHDR(v)
		return
	}
	if v.hdrImage == nil {
		v.hdrImage = &hdrImageSurface{w: w, dirty: true}
	}
	if v.hdrImage.portal == nil {
		p, err := w.newPortal()
		if err != nil {
			v.hdrImage.failedGen = gfxGeneration
			w.releaseImageHDR(v)
			return
		}
		v.hdrImage.portal = p
	}
	v.hdrImage.dirty = true
	if w.hdrImages == nil {
		w.hdrImages = map[*view]bool{}
	}
	w.hdrImages[v] = true
	w.watchSDRWhite()
	w.redrawAll()
}

func (w *window) releaseImageHDR(v *view) {
	if v == nil || v.hdrImage == nil {
		return
	}
	hs := v.hdrImage
	v.hdrImage = nil
	if w != nil {
		delete(w.hdrImages, v)
		w.composedHDRImages = slices.DeleteFunc(w.composedHDRImages, func(x *view) bool { return x == v })
		w.watchSDRWhite()
	}
	hs.release()
}

func (w *window) closeImageHDR(v *view) {
	w.releaseImageHDR(v)
}

func (w *window) syncAllHDRImages() {
	if w == nil {
		return
	}
	changed := false
	for _, v := range w.views {
		if v == nil || v.deleted || v.kind != driver.KindImage {
			continue
		}
		if w.wantsHDRImage(v) {
			if v.hdrImage == nil || v.hdrImage.portal == nil {
				w.syncImageHDRView(v)
				changed = true
			} else {
				_, headroom, whiteScale := w.displayHDR()
				if math.Abs(float64(v.hdrImage.drawnHeadroom-headroom)) > 1e-3 ||
					math.Abs(float64(v.hdrImage.drawnWhiteScale-whiteScale)) > 1e-3 {
					v.hdrImage.dirty = true
					changed = true
				}
			}
		} else if v.hdrImage != nil {
			w.releaseImageHDR(v)
			changed = true
		}
	}
	if changed {
		w.redrawAll()
	}
}

func (w *window) hdrImagesDeviceLost() {
	if w == nil {
		return
	}
	for v := range w.hdrImages {
		if v != nil && v.hdrImage != nil {
			v.hdrImage.deviceLost()
		}
	}
}

func (hs *hdrImageSurface) deviceLost() {
	if hs == nil {
		return
	}
	if hs.portal != nil && hs.portal.inner != nil {
		hs.portal.inner.call(visualSetContent, 0)
	}
	hs.boundSwap = nil
	releaseAll(&hs.blur, &hs.bmp, &hs.target, &hs.swap)
	hs.swapW, hs.swapH, hs.scale = 0, 0, 0
	hs.bmpPic, hs.drawnPic = nil, nil
	hs.dirty = true
}

func (hs *hdrImageSurface) release() {
	if hs == nil {
		return
	}
	if hs.portal != nil {
		if hs.portal.inner != nil {
			hs.portal.inner.call(visualSetContent, 0)
		}
		hs.portal.release()
		hs.portal = nil
	}
	hs.boundSwap = nil
	releaseAll(&hs.blur, &hs.bmp, &hs.target, &hs.swap)
	hs.bmpPic, hs.drawnPic = nil, nil
	hs.w = nil
}

func (hs *hdrImageSurface) detachVisual() {
	if hs == nil || hs.portal == nil {
		return
	}
	if hs.boundSwap != nil && hs.portal.inner != nil {
		hs.portal.inner.call(visualSetContent, 0)
		hs.boundSwap = nil
	}
	hs.portal.hidden()
}

// drawImageView routes KindImage views through the HDR scRGB portal when active
// on an HDR display, otherwise falling back to the standard SDR Direct2D path.
func (p *painter) drawImageView(v *view, world matrix, width, height, radius float32, tint driver.Color, r rectF) {
	if p.split != nil && p.w != nil && p.w.canDrawHDRImage(v, tint, r) {
		p.placeHDRImage(v, world, width, height, radius)
		return
	}
	p.drawImage(v, tint, r)
}

func (hs *hdrImageSurface) ensureSwap(g *gfx, width, height uint32, scale float32) error {
	width, height = max(width, 1), max(height, 1)
	if hs.generation != gfxGeneration {
		if hs.portal != nil && hs.portal.inner != nil && hs.boundSwap != nil {
			hs.portal.inner.call(visualSetContent, 0)
			hs.boundSwap = nil
		}
		releaseAll(&hs.blur, &hs.bmp, &hs.target, &hs.swap)
		hs.bmpPic, hs.drawnPic = nil, nil
	}
	if hs.swap == nil {
		swap, err := createHDRCompositionSwapChain(g, width, height, dxgiFmtR16G16B16A16Float, dxgiColorSpaceRGBFullG10NoneP709)
		if err != nil {
			return err
		}
		hs.swap, hs.swapW, hs.swapH, hs.generation = swap, width, height, gfxGeneration
		hs.dirty = true
	}
	if hs.swapW != width || hs.swapH != height {
		releaseAll(&hs.target)
		const formatUnknown = 0
		if hr := hs.swap.call(swapResizeBuffers, 0, uintptr(width), uintptr(height), formatUnknown, 0); failed(hr) {
			return hresultError("hdr image swapchain resize", hr)
		}
		hs.swapW, hs.swapH = width, height
		hs.dirty = true
	}
	if hs.scale != scale {
		releaseAll(&hs.target)
		hs.scale = scale
		hs.dirty = true
	}
	if hs.target != nil {
		return nil
	}
	var surface *comObject
	if hr := hs.swap.call(swapGetBuffer, 0, uintptr(unsafe.Pointer(&iidDXGISurface)), uintptr(unsafe.Pointer(&surface))); failed(hr) || surface == nil {
		return hresultError("hdr image swapchain buffer", hr)
	}
	defer surface.release()
	props := bitmapProperties1{
		format:    dxgiFmtR16G16B16A16Float,
		alphaMode: d2dAlphaPremultiplied,
		dpiX:      96 * scale,
		dpiY:      96 * scale,
		options:   d2dBitmapTarget | d2dBitmapCannotDraw,
	}
	if hr := g.dc.call(dcCreateBitmapFromDxgiSurface, surface.ptr(), uintptr(unsafe.Pointer(&props)), uintptr(unsafe.Pointer(&hs.target))); failed(hr) || hs.target == nil {
		hs.target = nil
		return hresultError("hdr image swapchain target", hr)
	}
	return nil
}

func (hs *hdrImageSurface) ensureBitmap(dc *comObject, pic *picture, headroom, whiteScale float32) *comObject {
	if pic == nil || !pic.hasGainMap() || len(pic.frames) == 0 {
		return nil
	}
	if hs.bmp != nil && hs.bmpGen == gfxGeneration && hs.bmpPic == pic &&
		math.Abs(float64(hs.bmpHeadroom-headroom)) <= 1e-3 &&
		math.Abs(float64(hs.bmpWhiteScale-whiteScale)) <= 1e-3 {
		return hs.bmp
	}
	releaseAll(&hs.bmp)
	dst := make([]byte, pic.width*pic.height*8)
	if err := hdrgainmap.CompositeBGRAtoRGBA16F(dst, pic.frames[0].Pix, pic.width, pic.height,
		pic.gainMap.pix, pic.gainMap.width, pic.gainMap.height, pic.gainMap.meta,
		float64(headroom), float64(whiteScale)); err != nil {
		return nil
	}
	props := bitmapProperties1{
		format:    dxgiFmtR16G16B16A16Float,
		alphaMode: d2dAlphaPremultiplied,
		dpiX:      96,
		dpiY:      96,
	}
	var bmp *comObject
	if failed(dc.callSize(dcCreateBitmap, uint32(pic.width), uint32(pic.height),
		uintptr(unsafe.Pointer(&dst[0])), uintptr(pic.width*8),
		uintptr(unsafe.Pointer(&props)), uintptr(unsafe.Pointer(&bmp)))) || bmp == nil {
		return nil
	}
	hs.bmp = bmp
	hs.bmpPic = pic
	hs.bmpHeadroom = headroom
	hs.bmpWhiteScale = whiteScale
	hs.bmpGen = gfxGeneration
	return hs.bmp
}

func (hs *hdrImageSurface) blurOf(dc *comObject) *comObject {
	if hs.blur != nil && hs.generation == gfxGeneration {
		return hs.blur
	}
	releaseAll(&hs.blur)
	if failed(dc.call(dcCreateEffect, uintptr(unsafe.Pointer(&clsidGaussianBlur)), uintptr(unsafe.Pointer(&hs.blur)))) {
		hs.blur = nil
		return nil
	}
	return hs.blur
}

func (hs *hdrImageSurface) renderAndPresent(g *gfx, v *view, at placement, headroom, whiteScale float32) bool {
	if hs == nil || hs.portal == nil || g == nil || g.dc == nil || v == nil || v.source.pic == nil {
		return false
	}
	scale := float32(max(hs.w.scale, 1e-6))
	pw, ph := uint32(max(at.width, 1)), uint32(max(at.height, 1))
	if err := hs.ensureSwap(g, pw, ph, scale); err != nil {
		hs.failedGen = gfxGeneration
		return false
	}
	box := rectF{0, 0, float32(v.frame.Size.Width), float32(v.frame.Size.Height)}
	fit := hs.w.fit(v, &v.source, box)
	sampling := v.imageConfig().Sampling
	blurRadius := v.imageConfig().BlurRadius
	pic := v.source.pic

	needDraw := hs.dirty || hs.drawnPic != pic || hs.drawnFit != fit ||
		hs.drawnSampling != sampling || hs.drawnBlur != blurRadius ||
		hs.drawnSwapW != pw || hs.drawnSwapH != ph || hs.drawnScale != scale ||
		math.Abs(float64(hs.drawnHeadroom-headroom)) > 1e-3 ||
		math.Abs(float64(hs.drawnWhiteScale-whiteScale)) > 1e-3

	if needDraw {
		bmp := hs.ensureBitmap(g.dc, pic, headroom, whiteScale)
		if bmp == nil {
			return false
		}
		dc := g.dc
		dc.call(dcSetTarget, hs.target.ptr())
		dc.callF(rtSetDpi, 0b11, f32(96*scale), f32(96*scale))
		dc.call(rtBeginDraw)
		id := identity.d2d()
		dc.call(rtSetTransform, uintptr(unsafe.Pointer(&id)))
		clear := colorF{}
		dc.call(rtClear, uintptr(unsafe.Pointer(&clear)))
		if !fit.empty() {
			interp := imageInterpolation(sampling)
			blur := max(float32(blurRadius), 0)
			if blur <= 0 {
				dc.callF(rtDrawBitmap, 0b100, bmp.ptr(), uintptr(unsafe.Pointer(&fit)), f32(1), interp, 0)
			} else if effect := hs.blurOf(dc); effect != nil {
				sx := float64(fit.right-fit.left) / float64(pic.width)
				sy := float64(fit.bottom-fit.top) / float64(pic.height)
				sigma := blur / float32(max(min(sx, sy), 1e-6))
				const standardDeviation, borderMode, borderHard = 0, 2, 1
				const d2dPropertyEnum = 11
				effect.call(effectSetValue, standardDeviation, d2dPropertyFloat, uintptr(unsafe.Pointer(&sigma)), 4)
				hard := uint32(borderHard)
				effect.call(effectSetValue, borderMode, d2dPropertyEnum, uintptr(unsafe.Pointer(&hard)), 4)
				effect.call(effectSetInput, 0, bmp.ptr(), 1)
				var out *comObject
				effect.call(effectGetOutput, uintptr(unsafe.Pointer(&out)))
				if out != nil {
					dc.call(rtPushAxisAlignedClip, uintptr(unsafe.Pointer(&fit)), d2dAntialiasPerPrimitive)
					m := scaling(sx, sy).then(translation(float64(fit.left), float64(fit.top))).d2d()
					dc.call(rtSetTransform, uintptr(unsafe.Pointer(&m)))
					dc.call(dcDrawImage, out.ptr(), 0, 0, interp, 0)
					dc.call(rtSetTransform, uintptr(unsafe.Pointer(&id)))
					dc.call(rtPopAxisAlignedClip)
					out.release()
				}
				effect.call(effectSetInput, 0, 0, 0)
			}
		}
		hr := dc.call(rtEndDraw, 0, 0)
		dc.call(dcSetTarget, 0)
		if failed(hr) {
			return false
		}
		if hr := hs.swap.call(swapPresent, 0, 0); failed(hr) {
			return false
		}
		hs.drawnPic = pic
		hs.drawnFit = fit
		hs.drawnSampling = sampling
		hs.drawnBlur = blurRadius
		hs.drawnHeadroom = headroom
		hs.drawnWhiteScale = whiteScale
		hs.drawnScale = scale
		hs.drawnSwapW = pw
		hs.drawnSwapH = ph
		hs.dirty = false
	}

	if hs.boundSwap != hs.swap {
		hs.portal.inner.call(visualSetContent, hs.swap.ptr())
		hs.boundSwap = hs.swap
	}
	hs.portal.place(at)
	return true
}

// placeHDRImages renders any dirty HDR image swap chains reached in the current
// frame, places their portals, and detaches HDR image portals not drawn this
// frame. Runs after the window's Direct2D EndDraw when g.dc has no active target.
func (w *window) placeHDRImages(g *gfx, drawn []composed) {
	old := w.composedHDRImages
	w.composedHDRImages = w.composedHDRImages[:0:0]
	_, headroom, whiteScale := w.displayHDR()
	fellBack := false
	for _, c := range drawn {
		if c.hdrImg == nil || c.hdrImg.deleted || c.hdrImg.hdrImage == nil {
			continue
		}
		v := c.hdrImg
		if !v.hdrImage.renderAndPresent(g, v, c.at, headroom, whiteScale) {
			w.releaseImageHDR(v)
			fellBack = true
			continue
		}
		w.composedHDRImages = append(w.composedHDRImages, v)
	}
	for _, v := range old {
		if v != nil && v.hdrImage != nil && !slices.Contains(w.composedHDRImages, v) {
			v.hdrImage.detachVisual()
		}
	}
	if fellBack {
		w.redrawAll()
	}
}
