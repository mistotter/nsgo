package gputest

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/gpu"
)

const stencilWGSL = `
struct VertexIn {
	@location(0) pos: vec3<f32>,
	@location(1) color: vec4<f32>,
}

struct VertexOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) color: vec4<f32>,
}

@vertex
fn vs_main(in: VertexIn) -> VertexOut {
	var out: VertexOut;
	out.pos = vec4<f32>(in.pos, 1.0);
	out.color = in.color;
	return out;
}

@fragment
fn fs_main(in: VertexOut) -> @location(0) vec4<f32> {
	return in.color;
}
`

const stencilSize = 32

// CheckStencil holds r to the software device on pipeline stencil testing (Features.StencilTest) across FormatDepth24PlusStencil8 and FormatStencil8: partial read/write masks, SetStencilReference updates, separate front/back stencil states, DepthFailOp, stencil wrap/invert/clamp ops, multi-pass LoadLoad/StoreStore preservation, clear after partial write mask, and 4x MSAA stencil attachments.
func CheckStencil(t *testing.T, r Renderer) {
	dev := r.Device()
	feats := dev.Features()
	if !feats.StencilTest {
		t.Fatalf("Features().StencilTest = false, want true")
	}
	sr := gpu.NewSoftwareRenderer(Width, Height, gpu.FormatUndefined)
	defer sr.Close()

	formats := []gpu.TextureFormat{gpu.FormatDepth24PlusStencil8}
	if dev.SupportsFormatUsage(gpu.FormatStencil8, gpu.FormatUsageRenderable) {
		formats = append(formats, gpu.FormatStencil8)
	} else {
		t.Errorf("SupportsFormatUsage(FormatStencil8, FormatUsageRenderable) = false, want true")
	}

	for _, dsFmt := range formats {
		t.Run(dsFmt.String()+"/mask_and_faces", func(t *testing.T) {
			want := drawStencilMaskScene(t, sr, dsFmt, 1)
			got := drawStencilMaskScene(t, r, dsFmt, 1)
			compare(t, got, want)
		})
		t.Run(dsFmt.String()+"/ops_and_multipass", func(t *testing.T) {
			want := drawStencilOpsAndMultiPass(t, sr, dsFmt)
			got := drawStencilOpsAndMultiPass(t, r, dsFmt)
			compare(t, got, want)
		})
		if feats.MSAA4x && dev.SupportsFormatUsage(dsFmt, gpu.FormatUsageMultisampled) {
			t.Run(dsFmt.String()+"/msaa4x", func(t *testing.T) {
				want := drawStencilMaskScene(t, sr, dsFmt, 4)
				got := drawStencilMaskScene(t, r, dsFmt, 4)
				compare(t, got, want)
			})
		}
	}

	t.Run("DepthFailOp", func(t *testing.T) {
		want := drawStencilDepthFail(t, sr)
		got := drawStencilDepthFail(t, r)
		compare(t, got, want)
	})
}

func packQuadVerts(x0, y0, x1, y1, z, r, g, b, a float32, cw bool) []byte {
	var verts [6][7]float32
	if cw {
		verts = [6][7]float32{
			{x0, y0, z, r, g, b, a},
			{x0, y1, z, r, g, b, a},
			{x1, y1, z, r, g, b, a},
			{x0, y0, z, r, g, b, a},
			{x1, y1, z, r, g, b, a},
			{x1, y0, z, r, g, b, a},
		}
	} else {
		verts = [6][7]float32{
			{x0, y0, z, r, g, b, a},
			{x1, y0, z, r, g, b, a},
			{x1, y1, z, r, g, b, a},
			{x0, y0, z, r, g, b, a},
			{x1, y1, z, r, g, b, a},
			{x0, y1, z, r, g, b, a},
		}
	}
	out := make([]byte, 0, len(verts)*7*4)
	for _, v := range verts {
		for _, f := range v {
			out = binary.LittleEndian.AppendUint32(out, math.Float32bits(f))
		}
	}
	return out
}

func stencilVBLayout() []gpu.VertexBufferLayout {
	return []gpu.VertexBufferLayout{{
		Stride: 7 * 4,
		Attributes: []gpu.VertexAttribute{
			{Location: 0, Offset: 0, Format: gpu.VertexFloat32x3},
			{Location: 1, Offset: 3 * 4, Format: gpu.VertexFloat32x4},
		},
	}}
}

// drawStencilMaskScene writes a stencil mask with partial write mask (0x0F over clear 0xA0 -> 0xA5), draws green through CompareEqual + partial read mask (0x0F) while incrementing stencil (0xA5 -> 0xA6), then draws a back-facing (CW) blue center quad matching 0xA6 via StencilBack.
func drawStencilMaskScene(t *testing.T, r Renderer, dsFmt gpu.TextureFormat, samples int) picture {
	t.Helper()
	dev := r.Device()
	mod := gpu.MustCompileWGSL(stencilWGSL)
	vbLayout := stencilVBLayout()

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	outTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Width: stencilSize, Height: stencilSize, Format: gpu.FormatRGBA8Unorm,
		Usage: gpu.TextureRenderAttachment | gpu.TextureCopySrc,
	})
	must(err)
	defer outTex.Close()

	colorAtt := gpu.ColorAttachment{
		Texture:    outTex,
		LoadOp:     gpu.LoadClear,
		StoreOp:    gpu.StoreStore,
		ClearColor: core.RGB(0x102030),
	}
	if samples > 1 {
		msaaColor, err := dev.CreateTexture(nil, gpu.TextureDesc{
			Width: stencilSize, Height: stencilSize, SampleCount: samples, Format: gpu.FormatRGBA8Unorm,
			Usage: gpu.TextureRenderAttachment,
		})
		must(err)
		defer msaaColor.Close()
		colorAtt.Texture = msaaColor
		colorAtt.ResolveTarget = outTex
	}

	dsTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Width: stencilSize, Height: stencilSize, SampleCount: samples, Format: dsFmt,
		Usage: gpu.TextureRenderAttachment,
	})
	must(err)
	defer dsTex.Close()

	maskVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: packQuadVerts(-0.5, -0.5, 0.5, 0.5, 0.5, 1, 0, 0, 1, false)})
	must(err)
	defer maskVB.Close()
	fullVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: packQuadVerts(-1, -1, 1, 1, 0.5, 0, 1, 0, 1, false)})
	must(err)
	defer fullVB.Close()
	cwVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: packQuadVerts(-0.25, -0.25, 0.25, 0.25, 0.5, 0, 0, 1, 1, true)})
	must(err)
	defer cwVB.Close()

	maskPipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
		Label:         "stencil-mask",
		Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
		Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
		VertexBuffers: vbLayout,
		SampleCount:   samples,
		DepthStencil: &gpu.DepthStencilState{
			Format:       dsFmt,
			DepthWrite:   false,
			DepthCompare: gpu.CompareAlways,
			StencilFront: gpu.StencilFaceState{
				Compare: gpu.CompareAlways,
				PassOp:  gpu.StencilReplace,
			},
			StencilReadMask:  0xFF,
			StencilWriteMask: 0x0F,
		},
		Targets: []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm, WriteMask: gpu.ColorWriteNone}},
	})
	must(err)
	defer maskPipe.Close()

	maskedPipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
		Label:         "stencil-masked-fill",
		Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
		Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
		VertexBuffers: vbLayout,
		SampleCount:   samples,
		DepthStencil: &gpu.DepthStencilState{
			Format:       dsFmt,
			DepthWrite:   false,
			DepthCompare: gpu.CompareAlways,
			StencilFront: gpu.StencilFaceState{
				Compare: gpu.CompareEqual,
				PassOp:  gpu.StencilIncrementClamp,
			},
			StencilReadMask:  0x0F,
			StencilWriteMask: 0xFF,
		},
		Targets: []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm}},
	})
	must(err)
	defer maskedPipe.Close()

	backPipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
		Label:         "stencil-back-face",
		Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
		Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
		VertexBuffers: vbLayout,
		SampleCount:   samples,
		Primitive:     gpu.PrimitiveState{FrontFace: gpu.FrontFaceCCW, CullMode: gpu.CullNone},
		DepthStencil: &gpu.DepthStencilState{
			Format:       dsFmt,
			DepthWrite:   false,
			DepthCompare: gpu.CompareAlways,
			StencilFront: gpu.StencilFaceState{Compare: gpu.CompareNever},
			StencilBack:  gpu.StencilFaceState{Compare: gpu.CompareEqual, PassOp: gpu.StencilKeep},
		},
		Targets: []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm}},
	})
	must(err)
	defer backPipe.Close()

	enc := dev.BeginEncoder()
	pass := enc.BeginRenderPass(gpu.RenderPassDesc{
		ColorAttachments: []gpu.ColorAttachment{colorAtt},
		DepthStencil: &gpu.DepthStencilAttachment{
			Texture:        dsTex,
			DepthLoadOp:    gpu.LoadClear,
			DepthStoreOp:   gpu.StoreStore,
			ClearDepth:     1.0,
			StencilLoadOp:  gpu.LoadClear,
			StencilStoreOp: gpu.StoreStore,
			ClearStencil:   0xA0,
		},
	})
	pass.SetPipeline(maskPipe)
	pass.SetStencilReference(0x05)
	pass.SetVertexBuffer(0, maskVB, 0)
	pass.Draw(6, 0)

	pass.SetPipeline(maskedPipe)
	pass.SetStencilReference(0x05)
	pass.SetVertexBuffer(0, fullVB, 0)
	pass.Draw(6, 0)

	pass.SetPipeline(backPipe)
	pass.SetStencilReference(0xA6)
	pass.SetVertexBuffer(0, cwVB, 0)
	pass.Draw(6, 0)
	pass.End()
	dev.Submit(enc.Finish())

	var pixels []byte
	var readErr error
	dev.ReadTexture(outTex, gpu.TextureRegion{Width: stencilSize, Height: stencilSize}, func(rgba []byte, err error) {
		pixels, readErr = rgba, err
	})
	r.WaitIdle()
	must(r.LastError())
	must(readErr)
	return picture{name: dsFmt.String(), w: stencilSize, pixels: pixels}
}

// drawStencilOpsAndMultiPass checks Invert, DecrementWrap (0 -> 255), IncrementWrap (255 -> 0), DecrementClamp, Zero, preserving stencil across passes (LoadLoad/StoreStore), and clearing stencil cleanly after a pass whose last pipeline used a partial StencilWriteMask.
func drawStencilOpsAndMultiPass(t *testing.T, r Renderer, dsFmt gpu.TextureFormat) picture {
	t.Helper()
	dev := r.Device()
	mod := gpu.MustCompileWGSL(stencilWGSL)
	vbLayout := stencilVBLayout()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	outTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Width: stencilSize, Height: stencilSize, Format: gpu.FormatRGBA8Unorm,
		Usage: gpu.TextureRenderAttachment | gpu.TextureCopySrc,
	})
	must(err)
	defer outTex.Close()

	dsTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Width: stencilSize, Height: stencilSize, Format: dsFmt,
		Usage: gpu.TextureRenderAttachment,
	})
	must(err)
	defer dsTex.Close()

	leftVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: packQuadVerts(-1, -1, 0, 1, 0.5, 1, 0, 0, 1, false)})
	must(err)
	defer leftVB.Close()
	rightVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: packQuadVerts(0, -1, 1, 1, 0.5, 0, 1, 0, 1, false)})
	must(err)
	defer rightVB.Close()
	fullVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: packQuadVerts(-1, -1, 1, 1, 0.5, 1, 1, 0, 1, false)})
	must(err)
	defer fullVB.Close()

	makePipe := func(label string, ds gpu.DepthStencilState, mask gpu.ColorWriteMask) *gpu.Pipeline {
		ds.Format = dsFmt
		ds.DepthCompare = gpu.CompareAlways
		p, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
			Label:         label,
			Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
			Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
			VertexBuffers: vbLayout,
			DepthStencil:  &ds,
			Targets:       []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm, WriteMask: mask}},
		})
		must(err)
		return p
	}

	// Pass 0: leave a partial write mask (0x01) active at pass end to verify the next pass's ClearStencil clears all 8 bits.
	partialPipe := makePipe("partial-mask", gpu.DepthStencilState{
		StencilFront:     gpu.StencilFaceState{Compare: gpu.CompareAlways, PassOp: gpu.StencilReplace},
		StencilWriteMask: 0x01,
	}, gpu.ColorWriteNone)
	defer partialPipe.Close()

	// Pass 1: ClearStencil(0x00). Left half: DecrementWrap (0 -> 0xFF), then Invert (0xFF -> 0x00), then DecrementWrap (0 -> 0xFF), then DecrementClamp (0xFF -> 0xFE).
	// Right half: Invert (0 -> 0xFF), then IncrementWrap (0xFF -> 0x00), then Replace(0x12).
	decWrap := makePipe("dec-wrap", gpu.DepthStencilState{
		StencilFront: gpu.StencilFaceState{Compare: gpu.CompareAlways, PassOp: gpu.StencilDecrementWrap},
	}, gpu.ColorWriteNone)
	defer decWrap.Close()
	invert := makePipe("invert", gpu.DepthStencilState{
		StencilFront: gpu.StencilFaceState{Compare: gpu.CompareAlways, PassOp: gpu.StencilInvert},
	}, gpu.ColorWriteNone)
	defer invert.Close()
	decClamp := makePipe("dec-clamp", gpu.DepthStencilState{
		StencilFront: gpu.StencilFaceState{Compare: gpu.CompareAlways, PassOp: gpu.StencilDecrementClamp},
	}, gpu.ColorWriteNone)
	defer decClamp.Close()
	incWrap := makePipe("inc-wrap", gpu.DepthStencilState{
		StencilFront: gpu.StencilFaceState{Compare: gpu.CompareAlways, PassOp: gpu.StencilIncrementWrap},
	}, gpu.ColorWriteNone)
	defer incWrap.Close()
	replace := makePipe("replace", gpu.DepthStencilState{
		StencilFront: gpu.StencilFaceState{Compare: gpu.CompareAlways, PassOp: gpu.StencilReplace},
	}, gpu.ColorWriteNone)
	defer replace.Close()

	// Pass 2 (LoadLoad): draw red where stencil == 0xFE (left half) and zero it; draw green where stencil == 0x12 (right half).
	drawEq := makePipe("draw-eq", gpu.DepthStencilState{
		StencilFront: gpu.StencilFaceState{Compare: gpu.CompareEqual, PassOp: gpu.StencilZero},
	}, gpu.ColorWriteAll)
	defer drawEq.Close()

	enc := dev.BeginEncoder()

	p0 := enc.BeginRenderPass(gpu.RenderPassDesc{
		ColorAttachments: []gpu.ColorAttachment{{Texture: outTex, LoadOp: gpu.LoadClear, StoreOp: gpu.StoreStore, ClearColor: core.RGB(0x000000)}},
		DepthStencil:     &gpu.DepthStencilAttachment{Texture: dsTex, DepthLoadOp: gpu.LoadClear, DepthStoreOp: gpu.StoreStore, ClearDepth: 1, StencilLoadOp: gpu.LoadClear, StencilStoreOp: gpu.StoreStore, ClearStencil: 0xFF},
	})
	p0.SetPipeline(partialPipe)
	p0.SetStencilReference(0x01)
	p0.SetVertexBuffer(0, fullVB, 0)
	p0.Draw(6, 0)
	p0.End()

	p1 := enc.BeginRenderPass(gpu.RenderPassDesc{
		ColorAttachments: []gpu.ColorAttachment{{Texture: outTex, LoadOp: gpu.LoadClear, StoreOp: gpu.StoreStore, ClearColor: core.RGB(0x101010)}},
		DepthStencil:     &gpu.DepthStencilAttachment{Texture: dsTex, DepthLoadOp: gpu.LoadClear, DepthStoreOp: gpu.StoreStore, ClearDepth: 1, StencilLoadOp: gpu.LoadClear, StencilStoreOp: gpu.StoreStore, ClearStencil: 0x00},
	})
	p1.SetVertexBuffer(0, leftVB, 0)
	p1.SetPipeline(decWrap)
	p1.Draw(6, 0) // 0 -> 0xFF
	p1.SetPipeline(invert)
	p1.Draw(6, 0) // 0xFF -> 0x00
	p1.SetPipeline(decWrap)
	p1.Draw(6, 0) // 0 -> 0xFF
	p1.SetPipeline(decClamp)
	p1.Draw(6, 0) // 0xFF -> 0xFE

	p1.SetVertexBuffer(0, rightVB, 0)
	p1.SetPipeline(invert)
	p1.Draw(6, 0) // 0 -> 0xFF
	p1.SetPipeline(incWrap)
	p1.Draw(6, 0) // 0xFF -> 0x00
	p1.SetPipeline(replace)
	p1.SetStencilReference(0x12)
	p1.Draw(6, 0) // 0x00 -> 0x12
	p1.End()

	p2 := enc.BeginRenderPass(gpu.RenderPassDesc{
		ColorAttachments: []gpu.ColorAttachment{{Texture: outTex, LoadOp: gpu.LoadLoad, StoreOp: gpu.StoreStore}},
		DepthStencil:     &gpu.DepthStencilAttachment{Texture: dsTex, DepthLoadOp: gpu.LoadLoad, DepthStoreOp: gpu.StoreStore, StencilLoadOp: gpu.LoadLoad, StencilStoreOp: gpu.StoreStore},
	})
	p2.SetPipeline(drawEq)
	p2.SetStencilReference(0xFE)
	p2.SetVertexBuffer(0, leftVB, 0)
	p2.Draw(6, 0) // left turns red and stencil becomes 0

	p2.SetStencilReference(0x12)
	p2.SetVertexBuffer(0, rightVB, 0)
	p2.Draw(6, 0) // right turns green and stencil becomes 0

	// Second draw with ref 0xFE should now fail because PassOp was StencilZero!
	p2.SetStencilReference(0xFE)
	p2.SetVertexBuffer(0, fullVB, 0)
	p2.Draw(6, 0)
	p2.End()

	dev.Submit(enc.Finish())

	var pixels []byte
	var readErr error
	dev.ReadTexture(outTex, gpu.TextureRegion{Width: stencilSize, Height: stencilSize}, func(rgba []byte, err error) {
		pixels, readErr = rgba, err
	})
	r.WaitIdle()
	must(r.LastError())
	must(readErr)
	return picture{name: dsFmt.String() + "/ops", w: stencilSize, pixels: pixels}
}

// drawStencilDepthFail verifies StencilFaceState.DepthFailOp: a left-half occluder at z=0.25 causes a fullscreen quad at z=0.5 to fail the depth test on the left and trigger DepthFailOp (StencilReplace 0x33), while passing depth on the right (StencilKeep 0).
func drawStencilDepthFail(t *testing.T, r Renderer) picture {
	t.Helper()
	dev := r.Device()
	mod := gpu.MustCompileWGSL(stencilWGSL)
	vbLayout := stencilVBLayout()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	outTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Width: stencilSize, Height: stencilSize, Format: gpu.FormatRGBA8Unorm,
		Usage: gpu.TextureRenderAttachment | gpu.TextureCopySrc,
	})
	must(err)
	defer outTex.Close()

	dsTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Width: stencilSize, Height: stencilSize, Format: gpu.FormatDepth24PlusStencil8,
		Usage: gpu.TextureRenderAttachment,
	})
	must(err)
	defer dsTex.Close()

	occluderVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: packQuadVerts(-1, -1, 0, 1, 0.25, 1, 0, 0, 1, false)})
	must(err)
	defer occluderVB.Close()
	probeVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: packQuadVerts(-1, -1, 1, 1, 0.5, 0, 1, 1, 1, false)})
	must(err)
	defer probeVB.Close()

	depthWritePipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
		Label:         "depth-occluder",
		Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
		Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
		VertexBuffers: vbLayout,
		DepthStencil: &gpu.DepthStencilState{
			Format:       gpu.FormatDepth24PlusStencil8,
			DepthWrite:   true,
			DepthCompare: gpu.CompareLess,
		},
		Targets: []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm, WriteMask: gpu.ColorWriteNone}},
	})
	must(err)
	defer depthWritePipe.Close()

	depthFailPipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
		Label:         "stencil-depth-fail",
		Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
		Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
		VertexBuffers: vbLayout,
		DepthStencil: &gpu.DepthStencilState{
			Format:       gpu.FormatDepth24PlusStencil8,
			DepthWrite:   false,
			DepthCompare: gpu.CompareLess,
			StencilFront: gpu.StencilFaceState{
				Compare:     gpu.CompareAlways,
				DepthFailOp: gpu.StencilReplace,
				PassOp:      gpu.StencilKeep,
			},
		},
		Targets: []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm, WriteMask: gpu.ColorWriteNone}},
	})
	must(err)
	defer depthFailPipe.Close()

	fillPipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
		Label:         "stencil-fill-depth-fail",
		Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
		Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
		VertexBuffers: vbLayout,
		DepthStencil: &gpu.DepthStencilState{
			Format:       gpu.FormatDepth24PlusStencil8,
			DepthWrite:   false,
			DepthCompare: gpu.CompareAlways,
			StencilFront: gpu.StencilFaceState{
				Compare: gpu.CompareEqual,
				PassOp:  gpu.StencilKeep,
			},
		},
		Targets: []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm}},
	})
	must(err)
	defer fillPipe.Close()

	enc := dev.BeginEncoder()
	pass := enc.BeginRenderPass(gpu.RenderPassDesc{
		ColorAttachments: []gpu.ColorAttachment{{Texture: outTex, LoadOp: gpu.LoadClear, StoreOp: gpu.StoreStore, ClearColor: core.RGB(0x201030)}},
		DepthStencil: &gpu.DepthStencilAttachment{
			Texture:        dsTex,
			DepthLoadOp:    gpu.LoadClear,
			DepthStoreOp:   gpu.StoreStore,
			ClearDepth:     1.0,
			StencilLoadOp:  gpu.LoadClear,
			StencilStoreOp: gpu.StoreStore,
			ClearStencil:   0,
		},
	})
	pass.SetPipeline(depthWritePipe)
	pass.SetVertexBuffer(0, occluderVB, 0)
	pass.Draw(6, 0)

	pass.SetPipeline(depthFailPipe)
	pass.SetStencilReference(0x33)
	pass.SetVertexBuffer(0, probeVB, 0)
	pass.Draw(6, 0)

	pass.SetPipeline(fillPipe)
	pass.SetStencilReference(0x33)
	pass.SetVertexBuffer(0, probeVB, 0)
	pass.Draw(6, 0)
	pass.End()
	dev.Submit(enc.Finish())

	var pixels []byte
	var readErr error
	dev.ReadTexture(outTex, gpu.TextureRegion{Width: stencilSize, Height: stencilSize}, func(rgba []byte, err error) {
		pixels, readErr = rgba, err
	})
	r.WaitIdle()
	must(r.LastError())
	must(readErr)
	return picture{name: "DepthFailOp", w: stencilSize, pixels: pixels}
}
