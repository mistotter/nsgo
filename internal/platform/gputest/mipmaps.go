package gputest

import (
	"encoding/binary"
	"image/color"
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/gpu"
)

const mipmapLODWGSL = `
struct Params {
	lod: f32,
	uvScale: f32,
	mode: f32,
	_pad: f32,
}

@group(0) @binding(0) var<uniform> params: Params;
@group(0) @binding(1) var tex: texture_2d<f32>;
@group(0) @binding(2) var samp: sampler;

struct VSOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) uv: vec2<f32>,
}

@vertex
fn vs_main(@builtin(vertex_index) vid: u32) -> VSOut {
	var out: VSOut;
	let u = f32((vid & 1u) << 1u);
	let v = f32(vid & 2u);
	out.pos = vec4<f32>(u * 2.0 - 1.0, 1.0 - v * 2.0, 0.0, 1.0);
	out.uv = vec2<f32>(u, v);
	return out;
}

@fragment
fn fs_main(in: VSOut) -> @location(0) vec4<f32> {
	if (params.mode > 0.5) {
		return textureSample(tex, samp, in.uv * params.uvScale);
	}
	return textureSampleLevel(tex, samp, in.uv, params.lod);
}
`

// CheckMipmapsAndLOD verifies device-side mipmap generation (Features.MipmapGeneration,
// Device.GenerateMipmaps) across 2D, 2D-array, cube, and 3D textures, and sampler
// MinLOD/MaxLOD clamping for both explicit and implicit LOD sampling (#5791).
func CheckMipmapsAndLOD(t *testing.T, r Renderer) {
	dev := r.Device()
	api := dev.Adapter().API
	if !dev.Features().MipmapGeneration {
		if api == gpu.APIVulkan && dev.Features().ComputeOnly {
			t.Skipf("%s compute-only device has no graphics queue for blitting", api)
		}
		t.Fatalf("%s: Features().MipmapGeneration = false, want true", api)
	}

	readPixel := func(t *testing.T, tex *gpu.Texture, region gpu.TextureRegion) []byte {
		t.Helper()
		var got []byte
		var readErr error
		dev.ReadTexture(tex, region, func(px []byte, err error) {
			got = px
			readErr = err
		})
		r.WaitIdle()
		if err := r.LastError(); err != nil {
			t.Fatalf("%s: device error: %v", api, err)
		}
		if readErr != nil {
			t.Fatalf("%s: ReadTexture(%+v): %v", api, region, readErr)
		}
		return got
	}

	nearRGBA := func(got, want color.RGBA, tol int) bool {
		diff := func(a, b uint8) int {
			d := int(a) - int(b)
			if d < 0 {
				return -d
			}
			return d
		}
		return diff(got.R, want.R) <= tol && diff(got.G, want.G) <= tol && diff(got.B, want.B) <= tol && diff(got.A, want.A) <= tol
	}

	fillSolid := func(w, h int, c color.RGBA) []byte {
		b := make([]byte, w*h*4)
		for i := 0; i < len(b); i += 4 {
			b[i], b[i+1], b[i+2], b[i+3] = c.R, c.G, c.B, c.A
		}
		return b
	}

	// 1. 2D 4-quadrant mipmap generation (without TextureRenderAttachment usage).
	t.Run("GenerateMipmaps/2D", func(t *testing.T) {
		tex, err := dev.CreateTexture(nil, gpu.TextureDesc{
			Label:     "gen-mips-2d",
			Dimension: gpu.Dim2D,
			Width:     4,
			Height:    4,
			MipLevels: 3,
			Format:    gpu.FormatRGBA8Unorm,
			Usage:     gpu.TextureSampled | gpu.TextureCopyDst | gpu.TextureCopySrc,
		})
		if err != nil {
			t.Fatalf("%s: CreateTexture 2D: %v", api, err)
		}
		defer tex.Close()

		// 4 quadrants: TL=Red, TR=Green, BL=Blue, BR=White.
		q := [4]color.RGBA{
			{255, 0, 0, 255},
			{0, 255, 0, 255},
			{0, 0, 255, 255},
			{255, 255, 255, 255},
		}
		lvl0 := make([]byte, 4*4*4)
		for y := range 4 {
			for x := range 4 {
				idx := 0
				if x >= 2 {
					idx |= 1
				}
				if y >= 2 {
					idx |= 2
				}
				c := q[idx]
				off := (y*4 + x) * 4
				lvl0[off], lvl0[off+1], lvl0[off+2], lvl0[off+3] = c.R, c.G, c.B, c.A
			}
		}
		dev.WriteTextureMip(tex, 0, 0, lvl0, 0)
		if err := dev.GenerateMipmaps(tex); err != nil {
			t.Fatalf("%s: GenerateMipmaps 2D: %v", api, err)
		}

		mip1 := readPixel(t, tex, gpu.TextureRegion{MipLevel: 1, Width: 2, Height: 2})
		if len(mip1) != 2*2*4 {
			t.Fatalf("%s: mip1 len = %d, want 16", api, len(mip1))
		}
		for i, want := range q {
			got := color.RGBA{mip1[i*4], mip1[i*4+1], mip1[i*4+2], mip1[i*4+3]}
			if !nearRGBA(got, want, 2) {
				t.Errorf("%s: mip1 texel %d = %+v, want %+v", api, i, got, want)
			}
		}
		mip2 := readPixel(t, tex, gpu.TextureRegion{MipLevel: 2, Width: 1, Height: 1})
		if len(mip2) != 4 {
			t.Fatalf("%s: mip2 len = %d, want 4", api, len(mip2))
		}
		got2 := color.RGBA{mip2[0], mip2[1], mip2[2], mip2[3]}
		want2 := color.RGBA{128, 128, 128, 255}
		if !nearRGBA(got2, want2, 2) {
			t.Errorf("%s: mip2 texel = %+v, want %+v", api, got2, want2)
		}
	})

	// 2. 2D array mipmap generation across independent layers.
	t.Run("GenerateMipmaps/2DArray", func(t *testing.T) {
		tex, err := dev.CreateTexture(nil, gpu.TextureDesc{
			Label:     "gen-mips-array",
			Dimension: gpu.Dim2DArray,
			Width:     4,
			Height:    4,
			Layers:    2,
			MipLevels: 3,
			Format:    gpu.FormatRGBA8Unorm,
			Usage:     gpu.TextureSampled | gpu.TextureCopyDst | gpu.TextureCopySrc,
		})
		if err != nil {
			t.Fatalf("%s: CreateTexture 2DArray: %v", api, err)
		}
		defer tex.Close()

		wantLayers := [2]color.RGBA{{200, 40, 20, 255}, {20, 200, 40, 255}}
		for layer, c := range wantLayers {
			dev.WriteTextureMip(tex, 0, uint32(layer), fillSolid(4, 4, c), 0)
		}
		if err := dev.GenerateMipmaps(tex); err != nil {
			t.Fatalf("%s: GenerateMipmaps 2DArray: %v", api, err)
		}
		for layer, want := range wantLayers {
			px := readPixel(t, tex, gpu.TextureRegion{MipLevel: 2, ArrayLayer: uint32(layer), Width: 1, Height: 1})
			got := color.RGBA{px[0], px[1], px[2], px[3]}
			if !nearRGBA(got, want, 2) {
				t.Errorf("%s: 2DArray layer %d mip2 = %+v, want %+v", api, layer, got, want)
			}
		}
	})

	// 3. Cubemap mipmap generation across all 6 faces.
	t.Run("GenerateMipmaps/Cube", func(t *testing.T) {
		tex, err := dev.CreateTexture(nil, gpu.TextureDesc{
			Label:     "gen-mips-cube",
			Dimension: gpu.DimCube,
			Width:     4,
			Height:    4,
			Layers:    6,
			MipLevels: 3,
			Format:    gpu.FormatRGBA8Unorm,
			Usage:     gpu.TextureSampled | gpu.TextureCopyDst | gpu.TextureCopySrc,
		})
		if err != nil {
			t.Fatalf("%s: CreateTexture Cube: %v", api, err)
		}
		defer tex.Close()

		faces := [6]color.RGBA{
			{240, 20, 20, 255},
			{20, 240, 20, 255},
			{20, 20, 240, 255},
			{240, 240, 20, 255},
			{20, 240, 240, 255},
			{240, 20, 240, 255},
		}
		for face, c := range faces {
			dev.WriteTextureMip(tex, 0, uint32(face), fillSolid(4, 4, c), 0)
		}
		if err := dev.GenerateMipmaps(tex); err != nil {
			t.Fatalf("%s: GenerateMipmaps Cube: %v", api, err)
		}
		for face, want := range faces {
			px := readPixel(t, tex, gpu.TextureRegion{MipLevel: 2, ArrayLayer: uint32(face), Width: 1, Height: 1})
			got := color.RGBA{px[0], px[1], px[2], px[3]}
			if !nearRGBA(got, want, 2) {
				t.Errorf("%s: Cube face %d mip2 = %+v, want %+v", api, face, got, want)
			}
		}
	})

	// 4. 3D volume mipmap generation (2x2x2 -> 1x1x1 averaging slices 0 and 1).
	if dev.SupportsTexture3D() {
		t.Run("GenerateMipmaps/3D", func(t *testing.T) {
			tex, err := dev.CreateTexture(nil, gpu.TextureDesc{
				Label:     "gen-mips-3d",
				Dimension: gpu.Dim3D,
				Width:     2,
				Height:    2,
				Depth:     2,
				MipLevels: 2,
				Format:    gpu.FormatRGBA8Unorm,
				Usage:     gpu.TextureSampled | gpu.TextureCopyDst | gpu.TextureCopySrc,
			})
			if err != nil {
				t.Fatalf("%s: CreateTexture 3D: %v", api, err)
			}
			defer tex.Close()

			dev.WriteTextureRegion(gpu.TextureWrite{Texture: tex, OriginZ: 0, Width: 2, Height: 2, Depth: 1}, fillSolid(2, 2, color.RGBA{200, 0, 0, 255}), gpu.DataLayout{})
			dev.WriteTextureRegion(gpu.TextureWrite{Texture: tex, OriginZ: 1, Width: 2, Height: 2, Depth: 1}, fillSolid(2, 2, color.RGBA{0, 200, 0, 255}), gpu.DataLayout{})
			if err := dev.GenerateMipmaps(tex); err != nil {
				t.Fatalf("%s: GenerateMipmaps 3D: %v", api, err)
			}
			px := readPixel(t, tex, gpu.TextureRegion{MipLevel: 1, Z: 0, Width: 1, Height: 1})
			got := color.RGBA{px[0], px[1], px[2], px[3]}
			want := color.RGBA{100, 100, 0, 255}
			if !nearRGBA(got, want, 2) {
				t.Errorf("%s: 3D mip1 = %+v, want %+v", api, got, want)
			}
		})
	}

	// 5. Sampler MinLOD / MaxLOD clamping in render passes (explicit and implicit LOD).
	if !dev.SupportsRenderPasses() {
		return
	}
	t.Run("SamplerLODClamp", func(t *testing.T) {
		mod := gpu.MustCompileWGSL(mipmapLODWGSL)
		bgl, err := dev.CreateBindGroupLayout(nil, []gpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: gpu.StageFragment, Type: gpu.BindingUniform},
			{Binding: 1, Visibility: gpu.StageFragment, Type: gpu.BindingTexture},
			{Binding: 2, Visibility: gpu.StageFragment, Type: gpu.BindingSampler},
		})
		if err != nil {
			t.Fatalf("%s: CreateBindGroupLayout: %v", api, err)
		}
		defer bgl.Close()

		pipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
			Label:    "mipmap-lod-clamp",
			Vertex:   gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
			Fragment: gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
			Layouts:  []*gpu.BindGroupLayout{bgl},
			Targets:  []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm}},
		})
		if err != nil {
			t.Fatalf("%s: CreatePipeline: %v", api, err)
		}
		defer pipe.Close()

		target, err := dev.CreateTexture(nil, gpu.TextureDesc{
			Label:     "lod-target",
			Dimension: gpu.Dim2D,
			Width:     8,
			Height:    8,
			MipLevels: 1,
			Format:    gpu.FormatRGBA8Unorm,
			Usage:     gpu.TextureRenderAttachment | gpu.TextureCopySrc,
		})
		if err != nil {
			t.Fatalf("%s: CreateTexture target: %v", api, err)
		}
		defer target.Close()

		uBuf, err := dev.CreateBuffer(nil, gpu.BufferDesc{
			Size:  16,
			Usage: gpu.UsageUniform | gpu.UsageCopyDst,
		})
		if err != nil {
			t.Fatalf("%s: CreateBuffer uniform: %v", api, err)
		}
		defer uBuf.Close()

		mipTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
			Label:     "lod-mips",
			Dimension: gpu.Dim2D,
			Width:     8,
			Height:    8,
			MipLevels: 4,
			Format:    gpu.FormatRGBA8Unorm,
			Usage:     gpu.TextureSampled | gpu.TextureCopyDst,
		})
		if err != nil {
			t.Fatalf("%s: CreateTexture mipTex: %v", api, err)
		}
		defer mipTex.Close()

		mipColors := [4]color.RGBA{
			{255, 0, 0, 255},     // mip 0 (8x8): Red
			{0, 255, 0, 255},     // mip 1 (4x4): Green
			{0, 0, 255, 255},     // mip 2 (2x2): Blue
			{255, 255, 255, 255}, // mip 3 (1x1): White
		}
		for lvl, c := range mipColors {
			mw, mh := gpu.MipSize(8, 8, uint32(lvl))
			dev.WriteTextureMip(mipTex, uint32(lvl), 0, fillSolid(int(mw), int(mh), c), 0)
		}

		pack4 := func(a, b, c, d float32) []byte {
			var out [16]byte
			binary.LittleEndian.PutUint32(out[0:4], math.Float32bits(a))
			binary.LittleEndian.PutUint32(out[4:8], math.Float32bits(b))
			binary.LittleEndian.PutUint32(out[8:12], math.Float32bits(c))
			binary.LittleEndian.PutUint32(out[12:16], math.Float32bits(d))
			return out[:]
		}

		renderSample := func(tex *gpu.Texture, sdesc gpu.SamplerDesc, lod, uvScale, mode float32) color.RGBA {
			s, err := dev.CreateSampler(nil, sdesc)
			if err != nil {
				t.Fatalf("%s: CreateSampler: %v", api, err)
			}
			defer s.Close()
			bg, err := dev.CreateBindGroup(nil, bgl, []gpu.BindGroupEntry{
				{Binding: 0, Buffer: uBuf},
				{Binding: 1, Texture: tex},
				{Binding: 2, Sampler: s},
			})
			if err != nil {
				t.Fatalf("%s: CreateBindGroup: %v", api, err)
			}
			defer bg.Close()
			dev.WriteBuffer(uBuf, 0, pack4(lod, uvScale, mode, 0))
			enc := dev.BeginEncoder()
			pass := enc.BeginRenderPass(gpu.RenderPassDesc{
				ColorAttachments: []gpu.ColorAttachment{{
					Texture:    target,
					LoadOp:     gpu.LoadClear,
					StoreOp:    gpu.StoreStore,
					ClearColor: core.RGB(0x000000),
				}},
			})
			pass.SetViewport(0, 0, 8, 8, 0, 1)
			pass.SetPipeline(pipe)
			pass.SetBindGroup(0, bg)
			pass.Draw(3, 0)
			pass.End()
			dev.Submit(enc.Finish())
			px := readPixel(t, target, gpu.TextureRegion{X: 4, Y: 4, Width: 1, Height: 1})
			return color.RGBA{px[0], px[1], px[2], px[3]}
		}

		unbounded := gpu.SamplerDesc{
			MinFilter:    gpu.FilterNearest,
			MagFilter:    gpu.FilterNearest,
			MipmapFilter: gpu.FilterNearest,
			AddressU:     gpu.AddressRepeat,
			AddressV:     gpu.AddressRepeat,
		}
		if got := renderSample(mipTex, unbounded, 0, 1, 0); !nearRGBA(got, mipColors[0], 1) {
			t.Errorf("%s: unbounded explicit LOD 0 = %+v, want mip 0 Red %+v", api, got, mipColors[0])
		}
		if got := renderSample(mipTex, unbounded, 3, 1, 0); !nearRGBA(got, mipColors[3], 1) {
			t.Errorf("%s: unbounded explicit LOD 3 = %+v, want mip 3 White %+v", api, got, mipColors[3])
		}

		clamped := gpu.SamplerDesc{
			MinFilter:    gpu.FilterNearest,
			MagFilter:    gpu.FilterNearest,
			MipmapFilter: gpu.FilterNearest,
			AddressU:     gpu.AddressRepeat,
			AddressV:     gpu.AddressRepeat,
			MinLOD:       1.0,
			MaxLOD:       2.0,
		}
		// Explicit LOD clamps: 0 -> mip 1 (Green), 3 -> mip 2 (Blue).
		if got := renderSample(mipTex, clamped, 0, 1, 0); !nearRGBA(got, mipColors[1], 1) {
			t.Errorf("%s: clamped explicit LOD 0 = %+v, want mip 1 Green %+v", api, got, mipColors[1])
		}
		if got := renderSample(mipTex, clamped, 3, 1, 0); !nearRGBA(got, mipColors[2], 1) {
			t.Errorf("%s: clamped explicit LOD 3 = %+v, want mip 2 Blue %+v", api, got, mipColors[2])
		}
		// Implicit LOD clamps: magnified (uvScale=0.25 -> LOD<0) clamps up to mip 1 (Green);
		// minified (uvScale=8.0 -> LOD=3) clamps down to mip 2 (Blue).
		if got := renderSample(mipTex, clamped, 0, 0.25, 1); !nearRGBA(got, mipColors[1], 1) {
			t.Errorf("%s: clamped implicit magnified = %+v, want mip 1 Green %+v", api, got, mipColors[1])
		}
		if got := renderSample(mipTex, clamped, 0, 8.0, 1); !nearRGBA(got, mipColors[2], 1) {
			t.Errorf("%s: clamped implicit minified = %+v, want mip 2 Blue %+v", api, got, mipColors[2])
		}

		// Verify generated 2D mipmaps sampled via MinLOD=MaxLOD=2.0.
		genTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
			Label:     "lod-gen-2d",
			Dimension: gpu.Dim2D,
			Width:     4,
			Height:    4,
			MipLevels: 3,
			Format:    gpu.FormatRGBA8Unorm,
			Usage:     gpu.TextureSampled | gpu.TextureCopyDst,
		})
		if err != nil {
			t.Fatalf("%s: CreateTexture genTex: %v", api, err)
		}
		defer genTex.Close()
		lvl0 := make([]byte, 4*4*4)
		for y := range 4 {
			for x := range 4 {
				c := color.RGBA{255, 0, 0, 255}
				if x >= 2 && y < 2 {
					c = color.RGBA{0, 255, 0, 255}
				} else if x < 2 && y >= 2 {
					c = color.RGBA{0, 0, 255, 255}
				} else if x >= 2 && y >= 2 {
					c = color.RGBA{255, 255, 255, 255}
				}
				off := (y*4 + x) * 4
				lvl0[off], lvl0[off+1], lvl0[off+2], lvl0[off+3] = c.R, c.G, c.B, c.A
			}
		}
		dev.WriteTextureMip(genTex, 0, 0, lvl0, 0)
		if err := dev.GenerateMipmaps(genTex); err != nil {
			t.Fatalf("%s: GenerateMipmaps genTex: %v", api, err)
		}
		pinMip2 := gpu.SamplerDesc{
			MinFilter:    gpu.FilterNearest,
			MagFilter:    gpu.FilterNearest,
			MipmapFilter: gpu.FilterNearest,
			MinLOD:       2.0,
			MaxLOD:       2.0,
		}
		if got := renderSample(genTex, pinMip2, 0, 1, 0); !nearRGBA(got, color.RGBA{128, 128, 128, 255}, 2) {
			t.Errorf("%s: generated mip2 sampled with MinLOD=MaxLOD=2 = %+v, want {128 128 128 255}", api, got)
		}
	})
}
