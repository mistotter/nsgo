//go:build js && wasm

package web

import (
	"encoding/binary"
	"errors"
	"image/color"
	"syscall/js"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/gpu"
	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/gputest"
	"github.com/nsgo-dev/nsgo/internal/platform/webgl"
)

const headlessDepthGeometryWGSL = `
struct VSOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) color: vec4<f32>,
}

@vertex
fn vs_main(@location(0) pos: vec3<f32>, @location(1) color: vec4<f32>) -> VSOut {
	var out: VSOut;
	out.pos = vec4<f32>(pos, 1.0);
	out.color = color;
	return out;
}

@fragment
fn fs_main(in: VSOut) -> @location(0) vec4<f32> {
	return in.color;
}
`

const headlessTexturedQuadWGSL = `
struct Tint {
	color: vec4<f32>,
}

struct VSOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) uv: vec2<f32>,
}

@group(0) @binding(0) var<uniform> tint: Tint;
@group(0) @binding(1) var tex: texture_2d<f32>;
@group(0) @binding(2) var samp: sampler;

@vertex
fn vs_main(@location(0) pos: vec2<f32>, @location(1) uv: vec2<f32>) -> VSOut {
	var out: VSOut;
	out.pos = vec4<f32>(pos, 0.0, 1.0);
	out.uv = uv;
	return out;
}

@fragment
fn fs_main(in: VSOut) -> @location(0) vec4<f32> {
	return textureSample(tex, samp, in.uv) * tint.color;
}
`

const headlessComputeWGSL = `
@group(0) @binding(0) var<storage, read_write> out: array<u32>;

@compute @workgroup_size(4)
fn main(@builtin(global_invocation_id) id: vec3<u32>) {
	out[id.x] = id.x * 3u + 5u;
}
`

func domCanvasCount() int {
	doc := js.Global().Get("document")
	if !doc.Truthy() {
		return 0
	}
	return doc.Call("querySelectorAll", "canvas").Get("length").Int()
}

func withForcedBackend(t *testing.T, backend webgl.BackendKind) {
	t.Helper()
	prev := gpuForceWebGL2
	gpuForceWebGL2 = backend == webgl.BackendWebGL2
	t.Cleanup(func() { gpuForceWebGL2 = prev })
}

func wantAPIForBackend(backend webgl.BackendKind) gpu.GraphicsAPI {
	if backend == webgl.BackendWebGL2 {
		return gpu.APIWebGL2
	}
	return gpu.APIWebGPU
}

func checkRGBA(t *testing.T, label string, got, want color.RGBA) {
	t.Helper()
	diff := func(a, b uint8) int {
		d := int(a) - int(b)
		if d < 0 {
			return -d
		}
		return d
	}
	if diff(got.R, want.R) > 1 || diff(got.G, want.G) > 1 || diff(got.B, want.B) > 1 || diff(got.A, want.A) > 1 {
		t.Errorf("%s = %v, want %v", label, got, want)
	}
}

// TestWebHardwareRendererOffscreenDrawAndReadback exercises the real web headless GPU host (WebGPU primary + WebGL 2 fallback) without mounting any DOM gpu.View: solid clear, depth-tested geometry, textured quad to an offscreen texture with ReadTexture, and leak-free teardown.
func TestWebHardwareRendererOffscreenDrawAndReadback(t *testing.T) {
	onEachGPUBackend(t, func(t *testing.T, backend webgl.BackendKind) {
		withForcedBackend(t, backend)
		canvasesBefore := domCanvasCount()

		r, err := gpu.NewHardwareRendererFromConfig(32, 24, gpu.HardwareRendererConfig{
			DepthFormat: gpu.FormatDepth24Plus,
			Adapter:     gpu.AdapterHardwareFirst,
		})
		if err != nil {
			t.Fatalf("NewHardwareRendererFromConfig(%s): %v", backend, err)
		}
		defer r.Close()

		if got := domCanvasCount(); got != canvasesBefore {
			t.Errorf("DOM canvas count while renderer open = %d, want %d (must not mount into DOM)", got, canvasesBefore)
		}

		dev := r.Device()
		if got, want := dev.Adapter().API, wantAPIForBackend(backend); got != want {
			t.Fatalf("Adapter().API = %q, want %q (adapter=%+v)", got, want, dev.Adapter())
		}
		if got := dev.SurfaceFormat(); got != gpu.FormatRGBA8Unorm {
			t.Errorf("SurfaceFormat() = %v, want %v", got, gpu.FormatRGBA8Unorm)
		}
		if w, h := dev.SurfaceSize(); w != 32 || h != 24 {
			t.Errorf("SurfaceSize() = %dx%d, want 32x24", w, h)
		}

		// 1. Solid clear and Image() readback.
		{
			enc := dev.BeginEncoder()
			pass := enc.BeginRenderPass(gpu.RenderPassDesc{})
			pass.ClearColor(core.RGB(0x336699))
			pass.ClearDepth(1)
			pass.End()
			dev.Submit(enc.Finish())

			img, err := r.Image()
			if err != nil {
				t.Fatalf("Image() after clear: %v", err)
			}
			if err := r.LastError(); err != nil {
				t.Fatalf("LastError() after clear: %v", err)
			}
			checkRGBA(t, "clear(0,0)", img.RGBAAt(0, 0), color.RGBA{0x33, 0x66, 0x99, 0xff})
			checkRGBA(t, "clear(16,12)", img.RGBAAt(16, 12), color.RGBA{0x33, 0x66, 0x99, 0xff})
			checkRGBA(t, "clear(31,23)", img.RGBAAt(31, 23), color.RGBA{0x33, 0x66, 0x99, 0xff})
		}

		// 2. Depth-tested overlapping geometry on the offscreen surface.
		{
			mod := gpu.MustCompileWGSL(headlessDepthGeometryWGSL)
			// Near green quad covering center [-0.5, 0.5] at z=0.2; far red fullscreen triangle at z=0.8 submitted second.
			verts := packF32(
				// Near green (2 triangles)
				-0.5, -0.5, 0.2, 0.0, 1.0, 0.0, 1.0,
				0.5, -0.5, 0.2, 0.0, 1.0, 0.0, 1.0,
				0.5, 0.5, 0.2, 0.0, 1.0, 0.0, 1.0,
				-0.5, -0.5, 0.2, 0.0, 1.0, 0.0, 1.0,
				0.5, 0.5, 0.2, 0.0, 1.0, 0.0, 1.0,
				-0.5, 0.5, 0.2, 0.0, 1.0, 0.0, 1.0,
				// Far red fullscreen triangle
				-1.0, -1.0, 0.8, 1.0, 0.0, 0.0, 1.0,
				3.0, -1.0, 0.8, 1.0, 0.0, 0.0, 1.0,
				-1.0, 3.0, 0.8, 1.0, 0.0, 0.0, 1.0,
			)
			vbuf, err := dev.CreateBuffer(nil, gpu.BufferDesc{
				Usage: gpu.UsageVertex,
				Data:  verts,
			})
			if err != nil {
				t.Fatalf("CreateBuffer(verts): %v", err)
			}
			pipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
				Vertex:   gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
				Fragment: gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
				VertexBuffers: []gpu.VertexBufferLayout{{
					Stride: 7 * 4,
					Attributes: []gpu.VertexAttribute{
						{Format: gpu.VertexFloat32x3, Offset: 0, Location: 0},
						{Format: gpu.VertexFloat32x4, Offset: 3 * 4, Location: 1},
					},
				}},
				DepthStencil: &gpu.DepthStencilState{
					Format:       gpu.FormatDepth24Plus,
					DepthWrite:   true,
					DepthCompare: gpu.CompareLess,
				},
				Targets: []gpu.ColorTargetState{{Format: dev.SurfaceFormat()}},
			})
			if err != nil {
				t.Fatalf("CreatePipeline(depth): %v", err)
			}
			enc := dev.BeginEncoder()
			pass := enc.BeginRenderPass(gpu.RenderPassDesc{})
			pass.ClearColor(core.RGB(0x0000ff))
			pass.ClearDepth(1.0)
			pass.SetPipeline(pipe)
			pass.SetVertexBuffer(0, vbuf, 0)
			pass.Draw(9, 0)
			pass.End()
			dev.Submit(enc.Finish())

			img, err := r.Image()
			if err != nil {
				t.Fatalf("Image() after depth draw: %v", err)
			}
			if err := r.LastError(); err != nil {
				t.Fatalf("LastError() after depth draw: %v", err)
			}
			// Center pixel must be near green (depth test rejects later far red).
			checkRGBA(t, "depth center", img.RGBAAt(16, 12), color.RGBA{0x00, 0xff, 0x00, 0xff})
			// Corner pixel must be far red.
			checkRGBA(t, "depth corner", img.RGBAAt(1, 1), color.RGBA{0xff, 0x00, 0x00, 0xff})
			_ = pipe.Close()
			_ = vbuf.Close()
		}

		// 3. Textured quad rendered into an offscreen TextureRenderAttachment + ReadTexture.
		{
			mod := gpu.MustCompileWGSL(headlessTexturedQuadWGSL)
			// 2x2 RGBA texture: top-left red, top-right green, bottom-left blue, bottom-right white.
			texPixels := []byte{
				0xff, 0x00, 0x00, 0xff, 0x00, 0xff, 0x00, 0xff,
				0x00, 0x00, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
			}
			srcTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
				Dimension: gpu.Dim2D,
				Width:     2,
				Height:    2,
				Format:    gpu.FormatRGBA8Unorm,
				Usage:     gpu.TextureSampled | gpu.TextureCopyDst,
			})
			if err != nil {
				t.Fatalf("CreateTexture(src): %v", err)
			}
			dev.WriteTexture(srcTex, gpu.TextureCopy{}, texPixels, gpu.DataLayout{BytesPerRow: 8, RowsPerImage: 2})

			rt, err := dev.CreateTexture(nil, gpu.TextureDesc{
				Dimension: gpu.Dim2D,
				Width:     16,
				Height:    16,
				Format:    gpu.FormatRGBA8Unorm,
				Usage:     gpu.TextureRenderAttachment | gpu.TextureCopySrc,
			})
			if err != nil {
				t.Fatalf("CreateTexture(rt): %v", err)
			}
			samp, err := dev.CreateSampler(nil, gpu.SamplerDesc{
				MinFilter: gpu.FilterNearest,
				MagFilter: gpu.FilterNearest,
				AddressU:  gpu.AddressClampToEdge,
				AddressV:  gpu.AddressClampToEdge,
			})
			if err != nil {
				t.Fatalf("CreateSampler: %v", err)
			}
			ubo, err := dev.CreateBuffer(nil, gpu.BufferDesc{
				Usage: gpu.UsageUniform,
				Data:  packF32(1, 1, 1, 1),
			})
			if err != nil {
				t.Fatalf("CreateBuffer(ubo): %v", err)
			}
			quadVerts := packF32(
				-1, 1, 0, 0,
				1, 1, 1, 0,
				1, -1, 1, 1,
				-1, 1, 0, 0,
				1, -1, 1, 1,
				-1, -1, 0, 1,
			)
			vbuf, err := dev.CreateBuffer(nil, gpu.BufferDesc{
				Usage: gpu.UsageVertex,
				Data:  quadVerts,
			})
			if err != nil {
				t.Fatalf("CreateBuffer(quad): %v", err)
			}
			bgl, err := dev.CreateBindGroupLayout(nil, []gpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: gpu.StageFragment, Type: gpu.BindingUniform},
				{Binding: 1, Visibility: gpu.StageFragment, Type: gpu.BindingTexture},
				{Binding: 2, Visibility: gpu.StageFragment, Type: gpu.BindingSampler},
			})
			if err != nil {
				t.Fatalf("CreateBindGroupLayout: %v", err)
			}
			bg, err := dev.CreateBindGroup(nil, bgl, []gpu.BindGroupEntry{
				{Binding: 0, Buffer: ubo},
				{Binding: 1, Texture: srcTex},
				{Binding: 2, Sampler: samp},
			})
			if err != nil {
				t.Fatalf("CreateBindGroup: %v", err)
			}
			pipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
				Vertex:   gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
				Fragment: gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
				Layouts:  []*gpu.BindGroupLayout{bgl},
				VertexBuffers: []gpu.VertexBufferLayout{{
					Stride: 4 * 4,
					Attributes: []gpu.VertexAttribute{
						{Format: gpu.VertexFloat32x2, Offset: 0, Location: 0},
						{Format: gpu.VertexFloat32x2, Offset: 2 * 4, Location: 1},
					},
				}},
				Targets: []gpu.ColorTargetState{{Format: gpu.FormatRGBA8Unorm}},
			})
			if err != nil {
				t.Fatalf("CreatePipeline(quad): %v", err)
			}

			enc := dev.BeginEncoder()
			pass := enc.BeginRenderPass(gpu.RenderPassDesc{
				ColorAttachments: []gpu.ColorAttachment{{
					Texture: rt,
					LoadOp:  gpu.LoadClear,
					StoreOp: gpu.StoreStore,
				}},
			})
			pass.SetPipeline(pipe)
			pass.SetBindGroup(0, bg)
			pass.SetVertexBuffer(0, vbuf, 0)
			pass.Draw(6, 0)
			pass.End()
			dev.Submit(enc.Finish())

			var pixels []byte
			var readErr error
			dev.ReadTexture(rt, gpu.TextureRegion{Width: 16, Height: 16}, func(rgba []byte, err error) {
				pixels, readErr = rgba, err
			})
			r.WaitIdle()
			if readErr != nil {
				t.Fatalf("ReadTexture: %v", readErr)
			}
			if err := r.LastError(); err != nil {
				t.Fatalf("LastError after textured quad: %v", err)
			}
			if len(pixels) != 16*16*4 {
				t.Fatalf("ReadTexture len = %d, want %d", len(pixels), 16*16*4)
			}
			pixelAt := func(x, y int) color.RGBA {
				off := (y*16 + x) * 4
				return color.RGBA{pixels[off], pixels[off+1], pixels[off+2], pixels[off+3]}
			}
			checkRGBA(t, "quad top-left", pixelAt(3, 3), color.RGBA{0xff, 0x00, 0x00, 0xff})
			checkRGBA(t, "quad top-right", pixelAt(12, 3), color.RGBA{0x00, 0xff, 0x00, 0xff})
			checkRGBA(t, "quad bottom-left", pixelAt(3, 12), color.RGBA{0x00, 0x00, 0xff, 0xff})
			checkRGBA(t, "quad bottom-right", pixelAt(12, 12), color.RGBA{0xff, 0xff, 0xff, 0xff})
		}

		// 4. Clean idempotent teardown and zero leaked DOM canvases.
		probeBuf, err := dev.CreateBuffer(nil, gpu.BufferDesc{Size: 16, Usage: gpu.UsageUniform})
		if err != nil {
			t.Fatalf("CreateBuffer(probe): %v", err)
		}
		if !probeBuf.Valid() {
			t.Error("probeBuf.Valid() = false before Close(), want true")
		}
		r.Close()
		r.Close()
		if probeBuf.Valid() {
			t.Error("probeBuf.Valid() = true after Close(), want false")
		}
		if _, err := dev.CreateBuffer(nil, gpu.BufferDesc{Size: 16, Usage: gpu.UsageUniform}); !errors.Is(err, gpu.ErrDeviceLost) {
			t.Errorf("CreateBuffer after Close() = %v, want ErrDeviceLost", err)
		}
		if got := domCanvasCount(); got != canvasesBefore {
			t.Errorf("DOM canvas count after Close() = %d, want %d", got, canvasesBefore)
		}
	})
}

// TestWebHardwareRendererCompute verifies gpu.NewComputeRendererFromConfig runs WGSL compute passes and ReadBuffer on WebGPU and returns ErrUnsupported when forced to WebGL 2.
func TestWebHardwareRendererCompute(t *testing.T) {
	requireDocument(t)

	t.Run("webgpu", func(t *testing.T) {
		withForcedBackend(t, webgl.BackendWebGPU)
		r, err := gpu.NewComputeRendererFromConfig(gpu.ComputeRendererConfig{Adapter: gpu.AdapterHardwareFirst})
		if err != nil {
			t.Fatalf("NewComputeRendererFromConfig(webgpu): %v", err)
		}
		defer r.Close()
		dev := r.Device()
		if dev.Adapter().API != gpu.APIWebGPU {
			t.Fatalf("Adapter().API = %q, want %q", dev.Adapter().API, gpu.APIWebGPU)
		}
		if !dev.SupportsCompute() {
			t.Fatal("SupportsCompute() = false on WebGPU compute renderer")
		}
		layout, err := dev.CreateBindGroupLayout(nil, []gpu.BindGroupLayoutEntry{{
			Binding: 0, Visibility: gpu.StageCompute, Type: gpu.BindingStorage,
		}})
		if err != nil {
			t.Fatal(err)
		}
		pipe, err := dev.CreateComputePipeline(nil, gpu.ComputePipelineDesc{
			Compute: gpu.ShaderStage{Module: gpu.MustCompileWGSL(headlessComputeWGSL), EntryPoint: "main"},
			Layouts: []*gpu.BindGroupLayout{layout},
		})
		if err != nil {
			t.Fatal(err)
		}
		buf, err := dev.CreateBuffer(nil, gpu.BufferDesc{Size: 16 * 4, Usage: gpu.UsageStorage | gpu.UsageCopySrc})
		if err != nil {
			t.Fatal(err)
		}
		bg, err := dev.CreateBindGroup(nil, layout, []gpu.BindGroupEntry{{Binding: 0, Buffer: buf}})
		if err != nil {
			t.Fatal(err)
		}
		enc := dev.BeginEncoder()
		cp := enc.BeginComputePass()
		cp.SetPipeline(pipe)
		cp.SetBindGroup(0, bg)
		if err := cp.Dispatch(4, 1, 1); err != nil {
			t.Fatal(err)
		}
		cp.End()
		dev.Submit(enc.Finish())

		var data []byte
		var readErr error
		dev.ReadBuffer(buf, 0, 16*4, func(b []byte, err error) { data, readErr = b, err })
		r.WaitIdle()
		if err := errors.Join(readErr, r.LastError()); err != nil {
			t.Fatalf("compute readback failed: %v", err)
		}
		if len(data) != 64 {
			t.Fatalf("read %d bytes, want 64", len(data))
		}
		for i := range uint32(16) {
			if got := binary.LittleEndian.Uint32(data[i*4:]); got != i*3+5 {
				t.Fatalf("out[%d] = %d, want %d", i, got, i*3+5)
			}
		}
	})

	t.Run("webgl2_unsupported", func(t *testing.T) {
		withForcedBackend(t, webgl.BackendWebGL2)
		r, err := gpu.NewComputeRendererFromConfig(gpu.ComputeRendererConfig{Adapter: gpu.AdapterHardwareFirst})
		if err == nil {
			r.Close()
			t.Fatal("NewComputeRendererFromConfig under forced WebGL 2 succeeded, want ErrUnsupported")
		}
		if !errors.Is(err, gpu.ErrUnsupported) {
			t.Fatalf("NewComputeRendererFromConfig error = %v, want ErrUnsupported", err)
		}
	})
}

// TestWebHardwareRendererAdapterSelection verifies AdapterHardware, AdapterHardwareFirst, and AdapterSoftware match Adapter().Software on both WebGPU and WebGL 2.
func TestWebHardwareRendererAdapterSelection(t *testing.T) {
	onEachGPUBackend(t, func(t *testing.T, backend webgl.BackendKind) {
		withForcedBackend(t, backend)

		var haveHardware, haveSoftware bool
		for _, tc := range []struct {
			name   string
			choice gpu.AdapterChoice
		}{
			{"hardware", gpu.AdapterHardware},
			{"software", gpu.AdapterSoftware},
			{"hardware_first", gpu.AdapterHardwareFirst},
		} {
			r, err := gpu.NewHardwareRendererFromConfig(8, 8, gpu.HardwareRendererConfig{Adapter: tc.choice})
			if err != nil {
				if !errors.Is(err, gpu.ErrUnsupported) {
					t.Fatalf("%s: unexpected error %v", tc.name, err)
				}
				if tc.choice == gpu.AdapterHardwareFirst && (haveHardware || haveSoftware) {
					t.Fatalf("hardware_first failed despite available adapter: %v", err)
				}
				continue
			}
			a := r.Device().Adapter()
			r.Close()
			if a.API != wantAPIForBackend(backend) {
				t.Errorf("%s: Adapter().API = %q, want %q", tc.name, a.API, wantAPIForBackend(backend))
			}
			switch tc.choice {
			case gpu.AdapterHardware:
				if a.Software {
					t.Errorf("AdapterHardware returned software adapter %+v", a)
				}
				haveHardware = true
			case gpu.AdapterSoftware:
				if !a.Software {
					t.Errorf("AdapterSoftware returned hardware adapter %+v", a)
				}
				haveSoftware = true
			case gpu.AdapterHardwareFirst:
				wantSoft := !haveHardware
				if a.Software != wantSoft {
					t.Errorf("AdapterHardwareFirst Software = %v, want %v (adapter=%+v)", a.Software, wantSoft, a)
				}
			}
		}
		if !haveHardware && !haveSoftware {
			t.Fatalf("neither hardware nor software %s adapter was available", backend)
		}
	})
}

// TestWebHardwareRendererDetachedCanvasFallback verifies that when OffscreenCanvas is unavailable, the WebGL 2 headless renderer falls back to a detached <canvas> without adding it to the DOM.
func TestWebHardwareRendererDetachedCanvasFallback(t *testing.T) {
	requireDocument(t)
	withForcedBackend(t, webgl.BackendWebGL2)

	g := js.Global()
	prevOffscreen := g.Get("OffscreenCanvas")
	g.Set("OffscreenCanvas", js.Undefined())
	defer g.Set("OffscreenCanvas", prevOffscreen)

	canvasesBefore := domCanvasCount()
	r, err := gpu.NewHardwareRendererFromConfig(16, 16, gpu.HardwareRendererConfig{Adapter: gpu.AdapterHardwareFirst})
	if err != nil {
		t.Fatalf("detached canvas WebGL 2 renderer failed: %v", err)
	}
	defer r.Close()

	if got := domCanvasCount(); got != canvasesBefore {
		t.Errorf("DOM canvas count = %d, want %d (detached canvas must not be appended)", got, canvasesBefore)
	}
	enc := r.Device().BeginEncoder()
	p := enc.BeginRenderPass(gpu.RenderPassDesc{})
	p.ClearColor(core.RGB(0x11aa55))
	p.End()
	r.Device().Submit(enc.Finish())

	img, err := r.Image()
	if err != nil {
		t.Fatalf("Image(): %v", err)
	}
	checkRGBA(t, "detached clear", img.RGBAAt(8, 8), color.RGBA{0x11, 0xaa, 0x55, 0xff})
}

// TestWebHardwareRendererGPUTestChecks runs the shared gputest orientation and channel-order suites directly against the real web headless renderer on both WebGPU and WebGL 2.
func TestWebHardwareRendererGPUTestChecks(t *testing.T) {
	onEachGPUBackend(t, func(t *testing.T, backend webgl.BackendKind) {
		withForcedBackend(t, backend)
		r, err := gpu.NewHardwareRendererFromConfig(gputest.Width, gputest.Height, gpu.HardwareRendererConfig{
			Adapter: gpu.AdapterHardwareFirst,
		})
		if err != nil {
			t.Fatalf("NewHardwareRendererFromConfig(%s): %v", backend, err)
		}
		defer r.Close()
		gputest.CheckOrientation(t, r)
		gputest.CheckChannelOrder(t, r)
	})
}

// TestWebHardwareRendererTeardownAndUnsupported verifies Release() leaves zero pending js.Funcs and loses the WebGL 2 context, and NewHardwareRendererFromConfig returns ErrUnsupported when neither WebGPU nor WebGL 2 is available.
func TestWebHardwareRendererTeardownAndUnsupported(t *testing.T) {
	onEachGPUBackend(t, func(t *testing.T, backend webgl.BackendKind) {
		withForcedBackend(t, backend)
		cfg := driver.GPUViewConfig{
			ColorFormat:    driver.GPUFormatRGBA8Unorm,
			SampleCount:    1,
			FramesInFlight: gpu.DefaultFramesInFlight,
		}
		h, err := newGPUHeadless(cfg, 8, 8, false, false, func(*driver.GPUEvent) {})
		if err != nil {
			h, err = newGPUHeadless(cfg, 8, 8, true, false, func(*driver.GPUEvent) {})
		}
		if err != nil {
			t.Fatalf("newGPUHeadless(%s): %v", backend, err)
		}
		gl := h.gl
		g := h.g
		h.Release()
		if g.ctrl.State != webgl.StateDestroyed {
			t.Errorf("ctrl.State = %v after Release, want StateDestroyed", g.ctrl.State)
		}
		if g.backend != nil {
			t.Error("g.backend != nil after Release")
		}
		if n := len(g.pendingFuncs); n != 0 {
			t.Errorf("pendingFuncs = %d after Release, want 0", n)
		}
		if backend == webgl.BackendWebGL2 && gl.Truthy() && !gl.Call("isContextLost").Bool() {
			t.Error("WebGL 2 context still alive after Release, want lost")
		}
	})

	t.Run("neither_api_available", func(t *testing.T) {
		requireDocument(t)
		withForcedBackend(t, webgl.BackendWebGL2)

		g := js.Global()
		prevOffscreen := g.Get("OffscreenCanvas")
		proto := g.Get("HTMLCanvasElement").Get("prototype")
		prevGetContext := proto.Get("getContext")
		stub := js.FuncOf(func(js.Value, []js.Value) any { return js.Null() })
		defer func() {
			g.Set("OffscreenCanvas", prevOffscreen)
			proto.Set("getContext", prevGetContext)
			stub.Release()
		}()
		g.Set("OffscreenCanvas", js.Undefined())
		proto.Set("getContext", stub)

		r, err := gpu.NewHardwareRendererFromConfig(8, 8, gpu.HardwareRendererConfig{Adapter: gpu.AdapterHardwareFirst})
		if err == nil {
			r.Close()
			t.Fatal("NewHardwareRendererFromConfig succeeded without WebGPU or WebGL 2, want ErrUnsupported")
		}
		if !errors.Is(err, gpu.ErrUnsupported) {
			t.Fatalf("error = %v, want ErrUnsupported", err)
		}
	})
}
