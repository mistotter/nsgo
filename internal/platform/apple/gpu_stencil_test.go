//go:build darwin

package apple_test

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/gpu"
	_ "github.com/nsgo-dev/nsgo/gpu/headless"
	"github.com/nsgo-dev/nsgo/internal/platform/gputest"
)

// TestMetalStencil runs the shared stencil suite against the live Metal GPU under Metal's API validation layer, and checks swapchain stencil attachments for both FormatDepth24PlusStencil8 and FormatStencil8.
func TestMetalStencil(t *testing.T) {
	if os.Getenv("MTL_DEBUG_LAYER") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), "MTL_DEBUG_LAYER=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}

	r, err := gpu.NewHardwareRenderer(gputest.Width, gputest.Height, gpu.FormatUndefined)
	if errors.Is(err, gpu.ErrUnsupported) {
		t.Skip("Metal unavailable:", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	gputest.CheckStencil(t, r)

	for _, dsFmt := range []gpu.TextureFormat{gpu.FormatDepth24PlusStencil8, gpu.FormatStencil8} {
		t.Run("swapchain/"+dsFmt.String(), func(t *testing.T) {
			checkMetalSwapchainStencil(t, dsFmt)
		})
	}
}

func checkMetalSwapchainStencil(t *testing.T, dsFmt gpu.TextureFormat) {
	t.Helper()
	r, err := gpu.NewHardwareRenderer(16, 16, dsFmt)
	if err != nil {
		t.Fatalf("NewHardwareRenderer(%s): %v", dsFmt, err)
	}
	defer r.Close()
	dev := r.Device()

	const shader = `
struct VIn { @location(0) pos: vec3<f32>, @location(1) col: vec4<f32> }
struct VOut { @builtin(position) pos: vec4<f32>, @location(0) col: vec4<f32> }
@vertex fn vs(in: VIn) -> VOut { return VOut(vec4<f32>(in.pos, 1.0), in.col); }
@fragment fn fs(in: VOut) -> @location(0) vec4<f32> { return in.col; }
`
	mod := gpu.MustCompileWGSL(shader)
	vbLayout := []gpu.VertexBufferLayout{{
		Stride: 7 * 4,
		Attributes: []gpu.VertexAttribute{
			{Location: 0, Offset: 0, Format: gpu.VertexFloat32x3},
			{Location: 1, Offset: 3 * 4, Format: gpu.VertexFloat32x4},
		},
	}}
	quad := func(x0, y0, x1, y1, r, g, b float32) []byte {
		pts := [6][7]float32{
			{x0, y0, 0.5, r, g, b, 1}, {x1, y0, 0.5, r, g, b, 1}, {x1, y1, 0.5, r, g, b, 1},
			{x0, y0, 0.5, r, g, b, 1}, {x1, y1, 0.5, r, g, b, 1}, {x0, y1, 0.5, r, g, b, 1},
		}
		buf := make([]byte, 0, len(pts)*7*4)
		for _, p := range pts {
			for _, f := range p {
				buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(f))
			}
		}
		return buf
	}
	maskVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: quad(-0.5, -0.5, 0.5, 0.5, 1, 0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	fillVB, err := dev.CreateBuffer(nil, gpu.BufferDesc{Usage: gpu.UsageVertex, Data: quad(-1, -1, 1, 1, 0, 1, 0)})
	if err != nil {
		t.Fatal(err)
	}
	maskPipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
		Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs"},
		Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs"},
		VertexBuffers: vbLayout,
		DepthStencil: &gpu.DepthStencilState{
			Format:       dsFmt,
			DepthCompare: gpu.CompareAlways,
			StencilFront: gpu.StencilFaceState{Compare: gpu.CompareAlways, PassOp: gpu.StencilReplace},
		},
		Targets: []gpu.ColorTargetState{{Format: dev.SurfaceFormat(), WriteMask: gpu.ColorWriteNone}},
	})
	if err != nil {
		t.Fatal(err)
	}
	fillPipe, err := dev.CreatePipeline(nil, gpu.PipelineDesc{
		Vertex:        gpu.ShaderStage{Module: mod, EntryPoint: "vs"},
		Fragment:      gpu.ShaderStage{Module: mod, EntryPoint: "fs"},
		VertexBuffers: vbLayout,
		DepthStencil: &gpu.DepthStencilState{
			Format:       dsFmt,
			DepthCompare: gpu.CompareAlways,
			StencilFront: gpu.StencilFaceState{Compare: gpu.CompareEqual, PassOp: gpu.StencilKeep},
		},
		Targets: []gpu.ColorTargetState{{Format: dev.SurfaceFormat()}},
	})
	if err != nil {
		t.Fatal(err)
	}

	enc := dev.BeginEncoder()
	pass := enc.BeginRenderPass(gpu.RenderPassDesc{})
	pass.ClearColor(core.RGB(0x102030))
	pass.ClearDepth(1.0)
	pass.ClearStencil(0)
	pass.SetPipeline(maskPipe)
	pass.SetStencilReference(7)
	pass.SetVertexBuffer(0, maskVB, 0)
	pass.Draw(6, 0)
	pass.SetPipeline(fillPipe)
	pass.SetStencilReference(7)
	pass.SetVertexBuffer(0, fillVB, 0)
	pass.Draw(6, 0)
	pass.End()
	dev.Submit(enc.Finish())

	var pixels []byte
	var readErr error
	dev.ReadSurface(func(rgba []byte, err error) {
		pixels, readErr = rgba, err
	})
	r.WaitIdle()
	if err := r.LastError(); err != nil {
		t.Fatalf("LastError: %v", err)
	}
	if readErr != nil {
		t.Fatalf("ReadSurface: %v", readErr)
	}
	at := func(x, y int) [4]byte {
		off := (y*16 + x) * 4
		return [4]byte(pixels[off : off+4])
	}
	if got := at(1, 1); got != [4]byte{0x10, 0x20, 0x30, 0xFF} {
		t.Errorf("outer pixel (1,1) = %v, want [16 32 48 255]", got)
	}
	if got := at(8, 8); got != [4]byte{0, 255, 0, 255} {
		t.Errorf("center pixel (8,8) = %v, want [0 255 0 255]", got)
	}
}
