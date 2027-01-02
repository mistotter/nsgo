package hdrgainmap

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"testing"
)

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeAppSegment(marker byte, payload []byte) []byte {
	seg := make([]byte, 4+len(payload))
	seg[0] = 0xFF
	seg[1] = marker
	binary.BigEndian.PutUint16(seg[2:4], uint16(len(payload)+2))
	copy(seg[4:], payload)
	return seg
}

func injectAfterSOI(jpegBytes []byte, segments ...[]byte) []byte {
	var out bytes.Buffer
	out.Write(jpegBytes[:2]) // SOI
	for _, s := range segments {
		out.Write(s)
	}
	out.Write(jpegBytes[2:])
	return out.Bytes()
}

// buildMPFSegment constructs a valid big-endian MPF APP2 segment pointing to
// primary (size primarySize) and secondary (at relOff from TIFF header, size gainSize).
func buildMPFSegment(primarySize, gainSize, gainRelOffset uint32) []byte {
	// TIFF layout:
	//   0..7:   "MM\x00\x2A" + IFD0 offset (8)
	//   8..9:   IFD0 entry count (2)
	//  10..21:  Tag 0xB001 (NumberOfImages), type 4, count 1, val 2
	//  22..33:  Tag 0xB002 (MPEntry), type 7, count 32, off 38
	//  34..37:  next IFD offset (0)
	//  38..53:  MP Entry 0 (primary): attr 0x030000, size primarySize, off 0
	//  54..69:  MP Entry 1 (gainmap): attr 0x000000, size gainSize, off gainRelOffset
	tiff := make([]byte, 70)
	copy(tiff[0:2], "MM")
	binary.BigEndian.PutUint16(tiff[2:4], 0x002A)
	binary.BigEndian.PutUint32(tiff[4:8], 8)
	binary.BigEndian.PutUint16(tiff[8:10], 2)
	// Tag 0xB001
	binary.BigEndian.PutUint16(tiff[10:12], 0xB001)
	binary.BigEndian.PutUint16(tiff[12:14], 4)
	binary.BigEndian.PutUint32(tiff[14:18], 1)
	binary.BigEndian.PutUint32(tiff[18:22], 2)
	// Tag 0xB002
	binary.BigEndian.PutUint16(tiff[22:24], 0xB002)
	binary.BigEndian.PutUint16(tiff[24:26], 7)
	binary.BigEndian.PutUint32(tiff[26:30], 32)
	binary.BigEndian.PutUint32(tiff[30:34], 38)
	// MP Entry 0
	binary.BigEndian.PutUint32(tiff[38:42], 0x00030000)
	binary.BigEndian.PutUint32(tiff[42:46], primarySize)
	binary.BigEndian.PutUint32(tiff[46:50], 0)
	// MP Entry 1
	binary.BigEndian.PutUint32(tiff[54:58], 0x00000000)
	binary.BigEndian.PutUint32(tiff[58:62], gainSize)
	binary.BigEndian.PutUint32(tiff[62:66], gainRelOffset)

	payload := append([]byte(mpfHeader), tiff...)
	return makeAppSegment(0xE2, payload)
}

func buildISO21496Segment(m Metadata) []byte {
	channels := 1
	var flags byte
	if m.MultiChannel {
		channels = 3
		flags |= 0x80
	}
	const scale = 1000000
	body := make([]byte, 21+channels*40)
	// min_version = 0, writer_version = 0
	body[4] = flags
	putU := func(off int, v float64) {
		binary.BigEndian.PutUint32(body[off:off+4], uint32(math.Round(v*scale)))
		binary.BigEndian.PutUint32(body[off+4:off+8], scale)
	}
	putS := func(off int, v float64) {
		binary.BigEndian.PutUint32(body[off:off+4], uint32(int32(math.Round(v*scale))))
		binary.BigEndian.PutUint32(body[off+4:off+8], scale)
	}
	putU(5, m.HDRCapacityMin)
	putU(13, m.HDRCapacityMax)
	off := 21
	for c := range channels {
		putS(off, m.GainMapMin[c])
		putS(off+8, m.GainMapMax[c])
		putU(off+16, m.Gamma[c])
		putS(off+24, m.OffsetSDR[c])
		putS(off+32, m.OffsetHDR[c])
		off += 40
	}
	payload := append([]byte(iso21496Header), body...)
	return makeAppSegment(0xE2, payload)
}

func buildUltraHDRJPEG(t *testing.T, primary, gainMap image.Image, gainMetaSeg []byte, includeMPF bool) []byte {
	t.Helper()
	gmBase := encodeJPEG(t, gainMap)
	gmJPEG := injectAfterSOI(gmBase, gainMetaSeg)

	primXMP := fmt.Sprintf(`<x:xmpmeta xmlns:x="adobe:ns:meta/">
<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
<rdf:Description xmlns:hdrgm="http://ns.adobe.com/hdr-gain-map/1.0/"
 xmlns:Container="http://ns.google.com/photos/1.0/container/"
 xmlns:Item="http://ns.google.com/photos/1.0/container/item/"
 hdrgm:Version="1.0">
<Container:Directory><rdf:Seq>
<rdf:li rdf:parseType="Resource"><Container:Item Item:Semantic="Primary" Item:Mime="image/jpeg"/></rdf:li>
<rdf:li rdf:parseType="Resource"><Container:Item Item:Semantic="GainMap" Item:Mime="image/jpeg" Item:Length="%d"/></rdf:li>
</rdf:Seq></Container:Directory>
</rdf:Description></rdf:RDF></x:xmpmeta>`, len(gmJPEG))
	primXMPSeg := makeAppSegment(0xE1, append([]byte(xmpHeader), []byte(primXMP)...))

	primBase := encodeJPEG(t, primary)
	if !includeMPF {
		prim := injectAfterSOI(primBase, primXMPSeg)
		return append(prim, gmJPEG...)
	}

	// Build with placeholder MPF first to know exact primary length and TIFF header offset.
	dummyMPF := buildMPFSegment(0, 0, 0)
	primWithDummy := injectAfterSOI(primBase, primXMPSeg, dummyMPF)
	// TIFF header starts at: SOI(2) + len(primXMPSeg) + marker+len(4) + len("MPF\x00")(4)
	tiffBase := 2 + len(primXMPSeg) + 4 + len(mpfHeader)
	gainAbsOffset := len(primWithDummy)
	gainRelOffset := uint32(gainAbsOffset - tiffBase)
	realMPF := buildMPFSegment(uint32(len(primWithDummy)), uint32(len(gmJPEG)), gainRelOffset)
	prim := injectAfterSOI(primBase, primXMPSeg, realMPF)
	return append(prim, gmJPEG...)
}

func solidRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func imageToBGRA(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := (y*w + x) * 4
			out[i] = byte(bl >> 8)
			out[i+1] = byte(g >> 8)
			out[i+2] = byte(r >> 8)
			out[i+3] = byte(a >> 8)
		}
	}
	return out
}

func readHalfPixel(buf []byte, w, x, y int) (r, g, b, a float32) {
	i := (y*w + x) * 8
	return HalfToFloat32(binary.LittleEndian.Uint16(buf[i : i+2])),
		HalfToFloat32(binary.LittleEndian.Uint16(buf[i+2 : i+4])),
		HalfToFloat32(binary.LittleEndian.Uint16(buf[i+4 : i+6])),
		HalfToFloat32(binary.LittleEndian.Uint16(buf[i+6 : i+8]))
}

func TestParseJPEG_XMPAndMPF(t *testing.T) {
	prim := solidRGBA(8, 8, color.RGBA{255, 255, 255, 255})
	gm := solidRGBA(8, 8, color.RGBA{255, 255, 255, 255})
	xmp := `<x:xmpmeta xmlns:x="adobe:ns:meta/">
<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
<rdf:Description xmlns:hdrgm="http://ns.adobe.com/hdr-gain-map/1.0/"
 hdrgm:Version="1.0"
 hdrgm:GainMapMin="0.0"
 hdrgm:GainMapMax="2.0"
 hdrgm:Gamma="1.0"
 hdrgm:OffsetSDR="0.015625"
 hdrgm:OffsetHDR="0.015625"
 hdrgm:HDRCapacityMin="0.0"
 hdrgm:HDRCapacityMax="2.0"/>
</rdf:RDF></x:xmpmeta>`
	gmSeg := makeAppSegment(0xE1, append([]byte(xmpHeader), []byte(xmp)...))

	for _, includeMPF := range []bool{true, false} {
		name := "MPF+XMP"
		if !includeMPF {
			name = "GContainerFallback"
		}
		t.Run(name, func(t *testing.T) {
			data := buildUltraHDRJPEG(t, prim, gm, gmSeg, includeMPF)
			c, ok := ParseJPEG(data)
			if !ok {
				t.Fatal("ParseJPEG returned ok=false, want true")
			}
			if len(c.GainMapJPEG) < 4 || c.GainMapJPEG[0] != 0xFF || c.GainMapJPEG[1] != 0xD8 {
				t.Fatalf("invalid GainMapJPEG prefix: %x", c.GainMapJPEG[:min(4, len(c.GainMapJPEG))])
			}
			if _, err := jpeg.Decode(bytes.NewReader(c.GainMapJPEG)); err != nil {
				t.Fatalf("extracted GainMapJPEG failed jpeg.Decode: %v", err)
			}
			if c.Metadata.GainMapMax[0] != 2.0 || c.Metadata.HDRCapacityMax != 2.0 || c.Metadata.Gamma[0] != 1.0 {
				t.Fatalf("unexpected metadata: %+v", c.Metadata)
			}
		})
	}
}

func TestParseJPEG_XMPMultiChannelSeq(t *testing.T) {
	prim := solidRGBA(4, 4, color.RGBA{200, 200, 200, 255})
	gm := solidRGBA(4, 4, color.RGBA{255, 128, 0, 255})
	xmp := `<x:xmpmeta xmlns:x="adobe:ns:meta/">
<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
<rdf:Description xmlns:hdrgm="http://ns.adobe.com/hdr-gain-map/1.0/" hdrgm:Version="1.0" hdrgm:HDRCapacityMin="0.0" hdrgm:HDRCapacityMax="2.5">
  <hdrgm:GainMapMin><rdf:Seq><rdf:li>-0.5</rdf:li><rdf:li>0.0</rdf:li><rdf:li>0.25</rdf:li></rdf:Seq></hdrgm:GainMapMin>
  <hdrgm:GainMapMax><rdf:Seq><rdf:li>2.5</rdf:li><rdf:li>2.0</rdf:li><rdf:li>1.5</rdf:li></rdf:Seq></hdrgm:GainMapMax>
  <hdrgm:Gamma><rdf:Seq><rdf:li>1.0</rdf:li><rdf:li>1.2</rdf:li><rdf:li>0.8</rdf:li></rdf:Seq></hdrgm:Gamma>
</rdf:Description></rdf:RDF></x:xmpmeta>`
	gmSeg := makeAppSegment(0xE1, append([]byte(xmpHeader), []byte(xmp)...))
	data := buildUltraHDRJPEG(t, prim, gm, gmSeg, true)

	c, ok := ParseJPEG(data)
	if !ok {
		t.Fatal("ParseJPEG returned ok=false")
	}
	if !c.Metadata.MultiChannel {
		t.Fatal("MultiChannel = false, want true")
	}
	if c.Metadata.GainMapMax != [3]float64{2.5, 2.0, 1.5} {
		t.Fatalf("GainMapMax = %v, want [2.5 2 1.5]", c.Metadata.GainMapMax)
	}
	if c.Metadata.GainMapMin != [3]float64{-0.5, 0.0, 0.25} {
		t.Fatalf("GainMapMin = %v, want [-0.5 0 0.25]", c.Metadata.GainMapMin)
	}
}

func TestParseJPEG_ISO21496(t *testing.T) {
	prim := solidRGBA(8, 8, color.RGBA{255, 255, 255, 255})
	gm := solidRGBA(8, 8, color.RGBA{255, 255, 255, 255})
	want := Metadata{
		GainMapMin:     [3]float64{-0.5, 0.0, 0.25},
		GainMapMax:     [3]float64{2.0, 1.5, 1.0},
		Gamma:          [3]float64{1.0, 1.25, 0.75},
		OffsetSDR:      [3]float64{0.015625, 0.015625, 0.015625},
		OffsetHDR:      [3]float64{0.015625, 0.015625, 0.015625},
		HDRCapacityMin: 0.0,
		HDRCapacityMax: 2.0,
		MultiChannel:   true,
	}
	data := buildUltraHDRJPEG(t, prim, gm, buildISO21496Segment(want), true)
	c, ok := ParseJPEG(data)
	if !ok {
		t.Fatal("ParseJPEG returned ok=false for ISO 21496-1 container")
	}
	for i := range 3 {
		if math.Abs(c.Metadata.GainMapMin[i]-want.GainMapMin[i]) > 1e-5 ||
			math.Abs(c.Metadata.GainMapMax[i]-want.GainMapMax[i]) > 1e-5 ||
			math.Abs(c.Metadata.Gamma[i]-want.Gamma[i]) > 1e-5 {
			t.Fatalf("ISO 21496-1 channel %d mismatch: got %+v, want %+v", i, c.Metadata, want)
		}
	}
}

func TestComposite_SDRBaselineExactAndHDRHeadroom(t *testing.T) {
	// Primary image: left half mid-gray (128, 128, 128), right half white (255, 255, 255).
	base := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for y := range 2 {
		for x := range 4 {
			if x < 2 {
				base.SetRGBA(x, y, color.RGBA{128, 128, 128, 255})
			} else {
				base.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
			}
		}
	}
	// Gain map: max boost (255) everywhere.
	gm := solidRGBA(4, 2, color.RGBA{255, 255, 255, 255})
	meta := Metadata{
		GainMapMin:     [3]float64{0, 0, 0},
		GainMapMax:     [3]float64{2, 2, 2}, // up to 4x boost
		Gamma:          [3]float64{1, 1, 1},
		OffsetSDR:      [3]float64{0, 0, 0},
		OffsetHDR:      [3]float64{0, 0, 0},
		HDRCapacityMin: 0,
		HDRCapacityMax: 2, // 4x display headroom
	}
	baseBGRA := imageToBGRA(base)
	gmBGRA := imageToBGRA(gm)
	dst := make([]byte, 4*2*8)

	// 1. SDR display (headroom = 1.0): exact SDR linear values, no boost or shift.
	if err := CompositeBGRAtoRGBA16F(dst, baseBGRA, 4, 2, gmBGRA, 4, 2, meta, 1.0, 1.0); err != nil {
		t.Fatalf("Composite SDR: %v", err)
	}
	rGray, gGray, bGray, aGray := readHalfPixel(dst, 4, 0, 0)
	wantGray := float32(srgbToLinearLUT[128])
	if math.Abs(float64(rGray-wantGray)) > 1e-3 || rGray != gGray || gGray != bGray || aGray != 1.0 {
		t.Fatalf("SDR gray = (%g, %g, %g, %g), want ~%g", rGray, gGray, bGray, aGray, wantGray)
	}
	rWhite, _, _, _ := readHalfPixel(dst, 4, 3, 0)
	if rWhite != 1.0 {
		t.Fatalf("SDR white = %g, want exact 1.0", rWhite)
	}

	// 2. HDR display at headroom = 2.0 (W = 0.5 -> gain = 2.0).
	if err := CompositeBGRAtoRGBA16F(dst, baseBGRA, 4, 2, gmBGRA, 4, 2, meta, 2.0, 1.0); err != nil {
		t.Fatalf("Composite HDR 2x: %v", err)
	}
	rWhite2, _, _, _ := readHalfPixel(dst, 4, 3, 0)
	if math.Abs(float64(rWhite2-2.0)) > 1e-2 {
		t.Fatalf("HDR 2x white = %g, want ~2.0", rWhite2)
	}

	// 3. HDR display at headroom = 4.0 (W = 1.0 -> gain = 4.0), sdrWhiteScale = 2.5 (200 nits / 80 nits).
	if err := CompositeBGRAtoRGBA16F(dst, baseBGRA, 4, 2, gmBGRA, 4, 2, meta, 4.0, 2.5); err != nil {
		t.Fatalf("Composite HDR 4x: %v", err)
	}
	rWhite4, gWhite4, bWhite4, aWhite4 := readHalfPixel(dst, 4, 3, 0)
	if math.Abs(float64(rWhite4-10.0)) > 0.05 || rWhite4 != gWhite4 || gWhite4 != bWhite4 || aWhite4 != 1.0 {
		t.Fatalf("HDR 4x white @200nit = (%g, %g, %g, %g), want ~(10, 10, 10, 1)", rWhite4, gWhite4, bWhite4, aWhite4)
	}
	// Above-4.0 headroom clamps W at 1.0.
	if err := CompositeBGRAtoRGBA16F(dst, baseBGRA, 4, 2, gmBGRA, 4, 2, meta, 8.0, 1.0); err != nil {
		t.Fatalf("Composite HDR 8x: %v", err)
	}
	rWhite8, _, _, _ := readHalfPixel(dst, 4, 3, 0)
	if math.Abs(float64(rWhite8-4.0)) > 0.02 {
		t.Fatalf("HDR 8x clamped white = %g, want ~4.0", rWhite8)
	}
}

func TestComposite_HalfResGainMapBilinear(t *testing.T) {
	base := solidRGBA(4, 2, color.RGBA{255, 255, 255, 255})
	// 2x1 gain map: left=0 (1x gain), right=255 (4x gain).
	gm := image.NewRGBA(image.Rect(0, 0, 2, 1))
	gm.SetRGBA(0, 0, color.RGBA{0, 0, 0, 255})
	gm.SetRGBA(1, 0, color.RGBA{255, 255, 255, 255})
	meta := Metadata{
		GainMapMin:     [3]float64{0, 0, 0},
		GainMapMax:     [3]float64{2, 2, 2},
		Gamma:          [3]float64{1, 1, 1},
		HDRCapacityMin: 0,
		HDRCapacityMax: 2,
	}
	dst := make([]byte, 4*2*8)
	if err := CompositeBGRAtoRGBA16F(dst, imageToBGRA(base), 4, 2, imageToBGRA(gm), 2, 1, meta, 4.0, 1.0); err != nil {
		t.Fatalf("Composite half-res: %v", err)
	}
	r0, _, _, _ := readHalfPixel(dst, 4, 0, 0)
	r1, _, _, _ := readHalfPixel(dst, 4, 1, 0)
	r2, _, _, _ := readHalfPixel(dst, 4, 2, 0)
	r3, _, _, _ := readHalfPixel(dst, 4, 3, 0)
	// Strictly monotonic ramp from 1.0 to 4.0 across bilinearly interpolated gain map.
	if !(r0 < r1 && r1 < r2 && r2 < r3 && r0 >= 1.0 && r3 <= 4.05) {
		t.Fatalf("expected monotonic HDR ramp [1..4], got [%g, %g, %g, %g]", r0, r1, r2, r3)
	}
}

func TestParseJPEG_NonHDRAndMalformedFallback(t *testing.T) {
	plainJPEG := encodeJPEG(t, solidRGBA(8, 8, color.RGBA{120, 160, 200, 255}))
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, solidRGBA(4, 4, color.RGBA{255, 0, 0, 255})); err != nil {
		t.Fatal(err)
	}
	// ISO 21496-1 with zero denominator.
	badISO := make([]byte, 21+40)
	badISO = append([]byte(iso21496Header), badISO...)
	badISOContainer := buildUltraHDRJPEG(t, solidRGBA(4, 4, color.RGBA{255, 255, 255, 255}), solidRGBA(4, 4, color.RGBA{255, 255, 255, 255}), makeAppSegment(0xE2, badISO), true)
	// BaseRenditionIsHDR = true (not SDR base).
	hdrBaseXMP := `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description xmlns:hdrgm="http://ns.adobe.com/hdr-gain-map/1.0/" hdrgm:Version="1.0" hdrgm:GainMapMax="2.0" hdrgm:HDRCapacityMax="2.0" hdrgm:BaseRenditionIsHDR="True"/></rdf:RDF></x:xmpmeta>`
	hdrBaseContainer := buildUltraHDRJPEG(t, solidRGBA(4, 4, color.RGBA{255, 255, 255, 255}), solidRGBA(4, 4, color.RGBA{255, 255, 255, 255}), makeAppSegment(0xE1, append([]byte(xmpHeader), []byte(hdrBaseXMP)...)), true)

	cases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"short", []byte{0xFF, 0xD8}},
		{"plainJPEG", plainJPEG},
		{"PNG", pngBuf.Bytes()},
		{"truncatedMarker", []byte{0xFF, 0xD8, 0xFF, 0xE2, 0x00, 0x50, 0x01}},
		{"badMPFOffset", injectAfterSOI(plainJPEG, buildMPFSegment(uint32(len(plainJPEG)), 99999, 99999))},
		{"zeroDenomISO21496", badISOContainer},
		{"baseRenditionIsHDR", hdrBaseContainer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if c, ok := ParseJPEG(tc.data); ok {
				t.Fatalf("ParseJPEG(%s) returned ok=true (%+v), want false", tc.name, c.Metadata)
			}
		})
	}
}

func TestFloat16RoundTrip(t *testing.T) {
	vals := []float32{0, 0.25, 0.5, 1.0, 1.5, 2.5, 4.0, 10.0, 100.0, -1.5, 1e-5}
	for _, v := range vals {
		h := Float32ToHalf(v)
		got := HalfToFloat32(h)
		tol := math.Abs(float64(v))*1e-3 + 1e-6
		if math.Abs(float64(got-v)) > tol {
			t.Errorf("Float32ToHalf(%g) -> 0x%04x -> %g (tol %g)", v, h, got, tol)
		}
	}
	if got := Float32ToHalf(float32(math.NaN())); got != 0 {
		t.Errorf("Float32ToHalf(NaN) = 0x%04x, want 0", got)
	}
	if got := HalfToFloat32(Float32ToHalf(1e9)); got != 65504 {
		t.Errorf("Float32ToHalf(1e9) = %g, want 65504", got)
	}
}
