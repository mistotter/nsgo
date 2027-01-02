// Package hdrgainmap parses Ultra HDR / ISO 21496-1 / Adobe XMP gain-map JPEG
// containers and composites SDR base images with their gain maps into scRGB
// RGBA16F pixels scaled to a display's HDR headroom and SDR white level.
package hdrgainmap

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
)

const (
	xmpHeader      = "http://ns.adobe.com/xap/1.0/\x00"
	mpfHeader      = "MPF\x00"
	iso21496Header = "urn:iso:std:iso:ts:21496:-1\x00"

	nsHDRGM     = "http://ns.adobe.com/hdr-gain-map/1.0/"
	nsContainer = "http://ns.google.com/photos/1.0/container/"
	nsItem      = "http://ns.google.com/photos/1.0/container/item/"

	defaultGainOffset = 1.0 / 64.0
)

// Metadata describes how a gain map transforms an SDR base image into HDR per
// ISO/TS 21496-1 and Adobe Gain Map 1.0 (hdrgm:). GainMapMin, GainMapMax,
// HDRCapacityMin and HDRCapacityMax are in base-2 logarithm units (stops).
type Metadata struct {
	GainMapMin         [3]float64
	GainMapMax         [3]float64
	Gamma              [3]float64
	OffsetSDR          [3]float64
	OffsetHDR          [3]float64
	HDRCapacityMin     float64
	HDRCapacityMax     float64
	BaseRenditionIsHDR bool
	MultiChannel       bool
}

// Container holds the secondary gain-map JPEG bytes and parsed metadata
// extracted from an Ultra HDR / ISO 21496-1 JPEG.
type Container struct {
	GainMapJPEG []byte
	Metadata    Metadata
}

func defaultMetadata() Metadata {
	return Metadata{
		Gamma:     [3]float64{1, 1, 1},
		OffsetSDR: [3]float64{defaultGainOffset, defaultGainOffset, defaultGainOffset},
		OffsetHDR: [3]float64{defaultGainOffset, defaultGainOffset, defaultGainOffset},
	}
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Valid reports whether m contains usable, finite gain-map parameters that
// can boost an SDR base image into HDR.
func (m Metadata) Valid() bool {
	if m.BaseRenditionIsHDR {
		return false
	}
	if !finite(m.HDRCapacityMin) || !finite(m.HDRCapacityMax) || m.HDRCapacityMax <= m.HDRCapacityMin {
		return false
	}
	hasBoost := false
	for i := range 3 {
		if !finite(m.GainMapMin[i]) || !finite(m.GainMapMax[i]) ||
			!finite(m.Gamma[i]) || m.Gamma[i] <= 0 ||
			!finite(m.OffsetSDR[i]) || !finite(m.OffsetHDR[i]) {
			return false
		}
		if m.GainMapMax[i] > 0 || m.GainMapMax[i] > m.GainMapMin[i] {
			hasBoost = true
		}
	}
	return hasBoost
}

// Weight returns the gain-map blend factor in [0, 1] for displayHeadroom
// (peak luminance / SDR reference white, 1.0 for SDR displays).
func Weight(meta Metadata, displayHeadroom float64) float64 {
	if !meta.Valid() || !finite(displayHeadroom) || displayHeadroom <= 1.0 {
		return 0
	}
	denom := meta.HDRCapacityMax - meta.HDRCapacityMin
	if denom <= 0 {
		return 0
	}
	w := (math.Log2(displayHeadroom) - meta.HDRCapacityMin) / denom
	if w <= 0 {
		return 0
	}
	if w >= 1 {
		return 1
	}
	return w
}

type mpfImage struct {
	offset int
	size   int
}

type containerItem struct {
	semantic string
	mime     string
	length   int
	padding  int
}

// ParseJPEG inspects a JPEG byte slice for an Ultra HDR / ISO 21496-1 / Adobe
// XMP gain-map container. Non-JPEG, SDR-only, or malformed inputs return
// (Container{}, false).
func ParseJPEG(data []byte) (Container, bool) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return Container{}, false
	}
	var (
		mpfEntries  []mpfImage
		primaryXMP  []byte
		primaryMeta Metadata
		hasPrimMeta bool
		items       []containerItem
	)
	scanJPEGMarkers(data, func(marker byte, payloadStart int, payload []byte) bool {
		switch marker {
		case 0xE1: // APP1
			if bytes.HasPrefix(payload, []byte(xmpHeader)) {
				xmp := payload[len(xmpHeader):]
				if primaryXMP == nil {
					primaryXMP = xmp
				}
				if parsedItems := parseContainerDirectory(xmp); len(parsedItems) > 0 {
					items = parsedItems
				}
				if meta, ok := parseXMPGainMap(xmp); ok {
					primaryMeta = meta
					hasPrimMeta = true
				}
			}
		case 0xE2: // APP2
			if bytes.HasPrefix(payload, []byte(mpfHeader)) {
				tiffBase := payloadStart + len(mpfHeader)
				if entries := parseMPF(payload[len(mpfHeader):], tiffBase, len(data)); len(entries) > 0 {
					mpfEntries = entries
				}
			}
		}
		return true
	})

	// Collect candidate secondary JPEG slices in priority order.
	candidates := candidateGainMapSlices(data, mpfEntries, items)
	for _, gmJPEG := range candidates {
		if meta, ok := parseSecondaryJPEGMetadata(gmJPEG); ok && meta.Valid() {
			return Container{GainMapJPEG: gmJPEG, Metadata: meta}, true
		}
		if hasPrimMeta && primaryMeta.Valid() {
			return Container{GainMapJPEG: gmJPEG, Metadata: primaryMeta}, true
		}
	}
	return Container{}, false
}

// scanJPEGMarkers walks JPEG marker segments from offset 2 up to SOS (0xDA) or
// EOI (0xD9). payloadStart is the index into data where payload begins.
func scanJPEGMarkers(data []byte, fn func(marker byte, payloadStart int, payload []byte) bool) {
	i := 2
	n := len(data)
	for i < n {
		if data[i] != 0xFF {
			return
		}
		for i < n && data[i] == 0xFF {
			i++
		}
		if i >= n {
			return
		}
		marker := data[i]
		i++
		// SOS or EOI terminates header marker scanning.
		if marker == 0xDA || marker == 0xD9 {
			return
		}
		// Standalone markers without length field.
		if marker == 0x00 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD8) {
			continue
		}
		if i+2 > n {
			return
		}
		segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
		if segLen < 2 || i+segLen > n {
			return
		}
		payloadStart := i + 2
		payloadEnd := i + segLen
		if !fn(marker, payloadStart, data[payloadStart:payloadEnd]) {
			return
		}
		i = payloadEnd
	}
}

func candidateGainMapSlices(data []byte, mpf []mpfImage, items []containerItem) [][]byte {
	var out [][]byte
	seen := make(map[[2]int]struct{})
	add := func(start, end int) {
		if start <= 0 || end <= start+2 || end > len(data) {
			return
		}
		if data[start] != 0xFF || data[start+1] != 0xD8 {
			return
		}
		key := [2]int{start, end}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, data[start:end])
	}

	// If GContainer names a GainMap length, prefer matching MPF entries first.
	gainMapLen := 0
	for _, it := range items {
		if strings.EqualFold(it.semantic, "GainMap") && it.length > 0 {
			gainMapLen = it.length
			break
		}
	}
	if gainMapLen > 0 {
		for _, e := range mpf {
			if e.size == gainMapLen {
				add(e.offset, e.offset+e.size)
			}
		}
	}
	for _, e := range mpf {
		add(e.offset, e.offset+e.size)
	}

	// Fallback: GContainer trailing items measured from the end of the file.
	if len(items) > 1 {
		pos := len(data)
		for i := len(items) - 1; i >= 1; i-- {
			it := items[i]
			if it.length <= 0 || it.length > pos {
				break
			}
			start := pos - it.length
			if strings.EqualFold(it.semantic, "GainMap") {
				add(start, pos)
			}
			pos = start
			if it.padding > 0 && it.padding <= pos {
				pos -= it.padding
			}
		}
	}
	return out
}

func parseMPF(tiff []byte, tiffBase, fileLen int) []mpfImage {
	if len(tiff) < 8 {
		return nil
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return nil
	}
	if order.Uint16(tiff[2:4]) != 0x002A {
		return nil
	}
	ifdOff := int(order.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return nil
	}
	count := int(order.Uint16(tiff[ifdOff : ifdOff+2]))
	var numImages, mpEntryOff, mpEntryBytes int
	pos := ifdOff + 2
	for range count {
		if pos+12 > len(tiff) {
			break
		}
		tag := order.Uint16(tiff[pos : pos+2])
		valCount := int(order.Uint32(tiff[pos+4 : pos+8]))
		valOrOff := int(order.Uint32(tiff[pos+8 : pos+12]))
		switch tag {
		case 0xB001: // NumberOfImages
			numImages = valOrOff
		case 0xB002: // MPEntry
			mpEntryBytes = valCount
			mpEntryOff = valOrOff
		}
		pos += 12
	}
	if numImages < 2 || mpEntryOff < 0 || mpEntryBytes < 32 || mpEntryOff+mpEntryBytes > len(tiff) {
		return nil
	}
	entries := min(numImages, mpEntryBytes/16)
	var out []mpfImage
	for i := 1; i < entries; i++ {
		base := mpEntryOff + i*16
		size := int(order.Uint32(tiff[base+4 : base+8]))
		relOff := int(order.Uint32(tiff[base+8 : base+12]))
		if size <= 0 || relOff <= 0 {
			continue
		}
		absOff := tiffBase + relOff
		if absOff <= 0 || absOff >= fileLen || size > fileLen-absOff {
			continue
		}
		out = append(out, mpfImage{offset: absOff, size: size})
	}
	return out
}

func parseSecondaryJPEGMetadata(gmJPEG []byte) (Metadata, bool) {
	var (
		isoMeta Metadata
		hasISO  bool
		xmpMeta Metadata
		hasXMP  bool
	)
	scanJPEGMarkers(gmJPEG, func(marker byte, _ int, payload []byte) bool {
		switch marker {
		case 0xE2: // APP2 ISO 21496-1
			if bytes.HasPrefix(payload, []byte(iso21496Header)) {
				if m, ok := parseISO21496(payload[len(iso21496Header):]); ok {
					isoMeta = m
					hasISO = true
				}
			}
		case 0xE1: // APP1 XMP hdrgm:
			if bytes.HasPrefix(payload, []byte(xmpHeader)) {
				if m, ok := parseXMPGainMap(payload[len(xmpHeader):]); ok {
					xmpMeta = m
					hasXMP = true
				}
			}
		}
		return true
	})
	if hasISO {
		return isoMeta, true
	}
	if hasXMP {
		return xmpMeta, true
	}
	return Metadata{}, false
}

// parseISO21496 parses an ISO/TS 21496-1 binary gain-map metadata payload
// (after the "urn:iso:std:iso:ts:21496:-1\x00" signature).
func parseISO21496(b []byte) (Metadata, bool) {
	// Header: min_version(2) + writer_version(2) + flags(1) + base_headroom(8) + alt_headroom(8) = 21 bytes.
	if len(b) < 21 {
		return Metadata{}, false
	}
	minVersion := binary.BigEndian.Uint16(b[0:2])
	if minVersion != 0 {
		return Metadata{}, false
	}
	flags := b[4]
	multiChannel := flags&0x80 != 0
	channels := 1
	if multiChannel {
		channels = 3
	}
	need := 21 + channels*40
	if len(b) < need {
		return Metadata{}, false
	}
	uFrac := func(off int) (float64, bool) {
		num := binary.BigEndian.Uint32(b[off : off+4])
		den := binary.BigEndian.Uint32(b[off+4 : off+8])
		if den == 0 {
			return 0, false
		}
		return float64(num) / float64(den), true
	}
	sFrac := func(off int) (float64, bool) {
		num := int32(binary.BigEndian.Uint32(b[off : off+4]))
		den := binary.BigEndian.Uint32(b[off+4 : off+8])
		if den == 0 {
			return 0, false
		}
		return float64(num) / float64(den), true
	}

	baseHeadroom, ok1 := uFrac(5)
	altHeadroom, ok2 := uFrac(13)
	if !ok1 || !ok2 {
		return Metadata{}, false
	}
	m := Metadata{
		HDRCapacityMin:     baseHeadroom,
		HDRCapacityMax:     altHeadroom,
		BaseRenditionIsHDR: baseHeadroom > altHeadroom,
		MultiChannel:       multiChannel,
	}
	off := 21
	for c := range channels {
		gMin, okA := sFrac(off)
		gMax, okB := sFrac(off + 8)
		gamma, okC := uFrac(off + 16)
		baseOff, okD := sFrac(off + 24)
		altOff, okE := sFrac(off + 32)
		if !okA || !okB || !okC || !okD || !okE || gamma <= 0 {
			return Metadata{}, false
		}
		m.GainMapMin[c] = gMin
		m.GainMapMax[c] = gMax
		m.Gamma[c] = gamma
		m.OffsetSDR[c] = baseOff
		m.OffsetHDR[c] = altOff
		off += 40
	}
	if !multiChannel {
		for c := 1; c < 3; c++ {
			m.GainMapMin[c] = m.GainMapMin[0]
			m.GainMapMax[c] = m.GainMapMax[0]
			m.Gamma[c] = m.Gamma[0]
			m.OffsetSDR[c] = m.OffsetSDR[0]
			m.OffsetHDR[c] = m.OffsetHDR[0]
		}
	}
	return m, true
}

func parseContainerDirectory(xmp []byte) []containerItem {
	dec := xml.NewDecoder(bytes.NewReader(xmp))
	dec.Strict = false
	var items []containerItem
	inDir := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "Directory" && (t.Name.Space == nsContainer || strings.HasSuffix(t.Name.Space, "/container/")) {
				inDir = true
				continue
			}
			if !inDir {
				continue
			}
			if t.Name.Local == "Item" {
				var it containerItem
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "Semantic":
						it.semantic = strings.TrimSpace(a.Value)
					case "Mime":
						it.mime = strings.TrimSpace(a.Value)
					case "Length":
						if v, err := strconv.Atoi(strings.TrimSpace(a.Value)); err == nil && v >= 0 {
							it.length = v
						}
					case "Padding":
						if v, err := strconv.Atoi(strings.TrimSpace(a.Value)); err == nil && v >= 0 {
							it.padding = v
						}
					}
				}
				if it.semantic != "" || it.length > 0 {
					items = append(items, it)
				}
			}
		case xml.EndElement:
			if t.Name.Local == "Directory" {
				inDir = false
			}
		}
	}
	return items
}

func isHDRGMNS(space string) bool {
	return space == nsHDRGM || space == "hdrgm"
}

func parseXMPGainMap(xmp []byte) (Metadata, bool) {
	dec := xml.NewDecoder(bytes.NewReader(xmp))
	dec.Strict = false
	m := defaultMetadata()
	var (
		hasMax   bool
		hasCapMx bool
		hasVer   bool
		badVer   bool
	)
	apply := func(name string, vals []string) {
		if len(vals) == 0 {
			return
		}
		switch name {
		case "Version":
			hasVer = true
			if strings.TrimSpace(vals[0]) != "1.0" {
				badVer = true
			}
		case "GainMapMin":
			if f, multi, ok := parseChannelFloats(vals); ok {
				m.GainMapMin = f
				if multi {
					m.MultiChannel = true
				}
			}
		case "GainMapMax":
			if f, multi, ok := parseChannelFloats(vals); ok {
				m.GainMapMax = f
				hasMax = true
				if multi {
					m.MultiChannel = true
				}
			}
		case "Gamma":
			if f, multi, ok := parseChannelFloats(vals); ok {
				m.Gamma = f
				if multi {
					m.MultiChannel = true
				}
			}
		case "OffsetSDR":
			if f, multi, ok := parseChannelFloats(vals); ok {
				m.OffsetSDR = f
				if multi {
					m.MultiChannel = true
				}
			}
		case "OffsetHDR":
			if f, multi, ok := parseChannelFloats(vals); ok {
				m.OffsetHDR = f
				if multi {
					m.MultiChannel = true
				}
			}
		case "HDRCapacityMin":
			if v, err := strconv.ParseFloat(strings.TrimSpace(vals[0]), 64); err == nil {
				m.HDRCapacityMin = v
			}
		case "HDRCapacityMax":
			if v, err := strconv.ParseFloat(strings.TrimSpace(vals[0]), 64); err == nil {
				m.HDRCapacityMax = v
				hasCapMx = true
			}
		case "BaseRenditionIsHDR":
			m.BaseRenditionIsHDR = strings.EqualFold(strings.TrimSpace(vals[0]), "true")
		}
	}

	var curProp string
	var seqVals []string
	var textBuf strings.Builder
	inLi := false
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			for _, a := range t.Attr {
				if isHDRGMNS(a.Name.Space) {
					apply(a.Name.Local, []string{a.Value})
				}
			}
			if curProp == "" && isHDRGMNS(t.Name.Space) {
				curProp = t.Name.Local
				seqVals = seqVals[:0]
				textBuf.Reset()
				inLi = false
			} else if curProp != "" && t.Name.Local == "li" {
				inLi = true
				textBuf.Reset()
			}
		case xml.CharData:
			if curProp != "" {
				textBuf.Write(t)
			}
		case xml.EndElement:
			if curProp != "" && inLi && t.Name.Local == "li" {
				if s := strings.TrimSpace(textBuf.String()); s != "" {
					seqVals = append(seqVals, s)
				}
				textBuf.Reset()
				inLi = false
			} else if curProp != "" && t.Name.Local == curProp && isHDRGMNS(t.Name.Space) {
				if len(seqVals) > 0 {
					apply(curProp, seqVals)
				} else if s := strings.TrimSpace(textBuf.String()); s != "" {
					apply(curProp, []string{s})
				}
				curProp = ""
				seqVals = seqVals[:0]
				textBuf.Reset()
			}
		}
	}
	if badVer || !hasMax || !hasCapMx {
		return Metadata{}, false
	}
	_ = hasVer
	return m, true
}

func parseChannelFloats(vals []string) ([3]float64, bool, bool) {
	if len(vals) == 1 {
		v, err := strconv.ParseFloat(strings.TrimSpace(vals[0]), 64)
		if err != nil || !finite(v) {
			return [3]float64{}, false, false
		}
		return [3]float64{v, v, v}, false, true
	}
	if len(vals) >= 3 {
		var out [3]float64
		for i := range 3 {
			v, err := strconv.ParseFloat(strings.TrimSpace(vals[i]), 64)
			if err != nil || !finite(v) {
				return [3]float64{}, false, false
			}
			out[i] = v
		}
		multi := out[0] != out[1] || out[1] != out[2]
		return out, multi, true
	}
	return [3]float64{}, false, false
}

var srgbToLinearLUT = func() [256]float64 {
	var lut [256]float64
	for i := range 256 {
		c := float64(i) / 255.0
		if c <= 0.04045 {
			lut[i] = c / 12.92
		} else {
			lut[i] = math.Pow((c+0.055)/1.055, 2.4)
		}
	}
	return lut
}()

func srgbToLinear(c float64) float64 {
	if c <= 0 {
		return 0
	}
	if c >= 1 {
		return 1
	}
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// CompositeBGRAtoRGBA16F composites an SDR premultiplied BGRA base image with
// a decoded premultiplied BGRA gain map into little-endian RGBA16F (8 bytes
// per pixel, premultiplied scRGB linear light) scaled for displayHeadroom and
// sdrWhiteScale (1.0 = 80 nits on Windows scRGB; e.g. SDRWhiteLevel / 80).
func CompositeBGRAtoRGBA16F(dst []byte, baseBGRA []byte, baseW, baseH int, gainBGRA []byte, gainW, gainH int, meta Metadata, displayHeadroom, sdrWhiteScale float64) error {
	if baseW <= 0 || baseH <= 0 || gainW <= 0 || gainH <= 0 {
		return errors.New("hdrgainmap: invalid image dimensions")
	}
	if len(baseBGRA) < baseW*baseH*4 || len(gainBGRA) < gainW*gainH*4 || len(dst) < baseW*baseH*8 {
		return errors.New("hdrgainmap: buffer too short")
	}
	if !finite(sdrWhiteScale) || sdrWhiteScale <= 0 {
		sdrWhiteScale = 1.0
	}
	w := Weight(meta, displayHeadroom)
	sameSize := baseW == gainW && baseH == gainH

	// Precompute 256-entry single-channel gain LUT when resolution matches and
	// the gain map is monochrome, avoiding per-pixel math.Pow/math.Exp2 calls.
	var monoGainLUT [256]float64
	useMonoLUT := sameSize && !meta.MultiChannel && w > 0
	if useMonoLUT {
		invGamma := 1.0 / meta.Gamma[0]
		span := meta.GainMapMax[0] - meta.GainMapMin[0]
		for i := range 256 {
			g := float64(i) / 255.0
			if meta.Gamma[0] != 1.0 {
				g = math.Pow(g, invGamma)
			}
			monoGainLUT[i] = math.Exp2((meta.GainMapMin[0] + span*g) * w)
		}
	}

	var invGamma [3]float64
	var span [3]float64
	for c := range 3 {
		invGamma[c] = 1.0 / meta.Gamma[c]
		span[c] = meta.GainMapMax[c] - meta.GainMapMin[c]
	}

	evalGain := func(g float64, c int) float64 {
		if g <= 0 {
			g = 0
		} else if g >= 1 {
			g = 1
		}
		if meta.Gamma[c] != 1.0 {
			g = math.Pow(g, invGamma[c])
		}
		return math.Exp2((meta.GainMapMin[c] + span[c]*g) * w)
	}

	for y := range baseH {
		var gy0, gy1 int
		var fy float64
		if !sameSize && w > 0 {
			gy := (float64(y)+0.5)*float64(gainH)/float64(baseH) - 0.5
			if gy <= 0 {
				gy0, gy1, fy = 0, 0, 0
			} else if gy >= float64(gainH-1) {
				gy0, gy1, fy = gainH-1, gainH-1, 0
			} else {
				gy0 = int(math.Floor(gy))
				gy1 = gy0 + 1
				fy = gy - float64(gy0)
			}
		}
		baseRow := y * baseW * 4
		dstRow := y * baseW * 8
		for x := range baseW {
			bi := baseRow + x*4
			a8 := baseBGRA[bi+3]
			di := dstRow + x*8
			if a8 == 0 {
				binary.LittleEndian.PutUint64(dst[di:di+8], 0)
				continue
			}
			var lr, lg, lb, alpha float64
			if a8 == 255 {
				alpha = 1.0
				lb = srgbToLinearLUT[baseBGRA[bi]]
				lg = srgbToLinearLUT[baseBGRA[bi+1]]
				lr = srgbToLinearLUT[baseBGRA[bi+2]]
			} else {
				alpha = float64(a8) / 255.0
				invA := 1.0 / float64(a8)
				lb = srgbToLinear(float64(baseBGRA[bi]) * invA)
				lg = srgbToLinear(float64(baseBGRA[bi+1]) * invA)
				lr = srgbToLinear(float64(baseBGRA[bi+2]) * invA)
			}

			if w > 0 {
				var gainR, gainG, gainB float64
				if useMonoLUT {
					g := monoGainLUT[gainBGRA[bi+2]]
					gainR, gainG, gainB = g, g, g
				} else if sameSize {
					if !meta.MultiChannel {
						g := evalGain(float64(gainBGRA[bi+2])/255.0, 0)
						gainR, gainG, gainB = g, g, g
					} else {
						gainB = evalGain(float64(gainBGRA[bi])/255.0, 2)
						gainG = evalGain(float64(gainBGRA[bi+1])/255.0, 1)
						gainR = evalGain(float64(gainBGRA[bi+2])/255.0, 0)
					}
				} else {
					gx := (float64(x)+0.5)*float64(gainW)/float64(baseW) - 0.5
					var gx0, gx1 int
					var fx float64
					if gx <= 0 {
						gx0, gx1, fx = 0, 0, 0
					} else if gx >= float64(gainW-1) {
						gx0, gx1, fx = gainW-1, gainW-1, 0
					} else {
						gx0 = int(math.Floor(gx))
						gx1 = gx0 + 1
						fx = gx - float64(gx0)
					}
					i00 := (gy0*gainW + gx0) * 4
					i10 := (gy0*gainW + gx1) * 4
					i01 := (gy1*gainW + gx0) * 4
					i11 := (gy1*gainW + gx1) * 4
					w00 := (1 - fx) * (1 - fy)
					w10 := fx * (1 - fy)
					w01 := (1 - fx) * fy
					w11 := fx * fy
					sample := func(ch int) float64 {
						return (float64(gainBGRA[i00+ch])*w00 +
							float64(gainBGRA[i10+ch])*w10 +
							float64(gainBGRA[i01+ch])*w01 +
							float64(gainBGRA[i11+ch])*w11) / 255.0
					}
					if !meta.MultiChannel {
						g := evalGain(sample(2), 0)
						gainR, gainG, gainB = g, g, g
					} else {
						gainR = evalGain(sample(2), 0)
						gainG = evalGain(sample(1), 1)
						gainB = evalGain(sample(0), 2)
					}
				}
				lr = max((lr+meta.OffsetSDR[0])*gainR-meta.OffsetHDR[0], 0)
				lg = max((lg+meta.OffsetSDR[1])*gainG-meta.OffsetHDR[1], 0)
				lb = max((lb+meta.OffsetSDR[2])*gainB-meta.OffsetHDR[2], 0)
			}

			scale := sdrWhiteScale * alpha
			binary.LittleEndian.PutUint16(dst[di:di+2], Float32ToHalf(float32(lr*scale)))
			binary.LittleEndian.PutUint16(dst[di+2:di+4], Float32ToHalf(float32(lg*scale)))
			binary.LittleEndian.PutUint16(dst[di+4:di+6], Float32ToHalf(float32(lb*scale)))
			binary.LittleEndian.PutUint16(dst[di+6:di+8], Float32ToHalf(float32(alpha)))
		}
	}
	return nil
}

// Float32ToHalf converts f to an IEEE 754 binary16 half-precision float using
// round-to-nearest-even, clamping NaN to 0 and overflowing magnitudes to the
// largest finite half (65504).
func Float32ToHalf(f float32) uint16 {
	bits := math.Float32bits(f)
	sign := uint16((bits >> 16) & 0x8000)
	exp := int((bits >> 23) & 0xFF)
	mant := bits & 0x007FFFFF

	if exp == 0xFF {
		if mant != 0 {
			return 0 // NaN -> 0
		}
		return sign | 0x7BFF // clamp +/-Inf to max finite half (65504)
	}
	// Unbias float32 (127) and rebias float16 (15).
	hExp := exp - 127 + 15
	if hExp >= 31 {
		return sign | 0x7BFF // overflow -> max finite half
	}
	if hExp <= 0 {
		if hExp < -10 {
			return sign
		}
		mant |= 0x00800000
		shift := uint(14 - hExp)
		half := uint16(mant >> shift)
		// Round-to-nearest-even.
		rem := mant & ((1 << shift) - 1)
		mid := uint32(1) << (shift - 1)
		if rem > mid || (rem == mid && half&1 != 0) {
			half++
		}
		return sign | half
	}
	half := uint16(hExp<<10) | uint16(mant>>13)
	rem := mant & 0x1FFF
	if rem > 0x1000 || (rem == 0x1000 && half&1 != 0) {
		half++
		if half&0x7FFF >= 0x7C00 {
			return sign | 0x7BFF
		}
	}
	return sign | half
}

// HalfToFloat32 converts an IEEE 754 binary16 half-precision float to float32.
func HalfToFloat32(h uint16) float32 {
	sign := uint32(h&0x8000) << 16
	exp := uint32((h >> 10) & 0x1F)
	mant := uint32(h & 0x03FF)
	switch exp {
	case 0:
		if mant == 0 {
			return math.Float32frombits(sign)
		}
		// Subnormal.
		e := uint32(127 - 14)
		for mant&0x0400 == 0 {
			mant <<= 1
			e--
		}
		mant &= 0x03FF
		return math.Float32frombits(sign | (e << 23) | (mant << 13))
	case 31:
		return math.Float32frombits(sign | 0x7F800000 | (mant << 13))
	default:
		return math.Float32frombits(sign | ((exp + 127 - 15) << 23) | (mant << 13))
	}
}
