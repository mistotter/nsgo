package gputest

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/gpu"
)

// Mesh3DWidth and Mesh3DHeight are the default offscreen pixel dimensions for
// CheckLitTextured3DMesh.
const (
	Mesh3DWidth  = 96
	Mesh3DHeight = 96
)

// Mesh3DFrameCount is the number of consecutive uniform-animated frames
// exercised by the cross-target 3D mesh parity checks.
const Mesh3DFrameCount = 4

// Mesh3DClearColor is the background clear color for the 3D mesh scene.
var Mesh3DClearColor = core.RGB(0x141e30)

const mesh3DWGSL = `
struct Uniforms {
	mvp: mat4x4<f32>,
	normalRot: mat4x4<f32>,
	lightDir: vec4<f32>,
}

@group(0) @binding(0) var<uniform> u: Uniforms;
@group(0) @binding(1) var tex: texture_2d<f32>;
@group(0) @binding(2) var samp: sampler;

struct VertexIn {
	@location(0) pos: vec3<f32>,
	@location(1) normal: vec3<f32>,
	@location(2) uv: vec2<f32>,
	@location(3) tint: vec4<f32>,
}

struct VertexOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) normal: vec3<f32>,
	@location(1) uv: vec2<f32>,
	@location(2) tint: vec4<f32>,
}

@vertex
fn vs_main(in: VertexIn) -> VertexOut {
	var out: VertexOut;
	out.pos = u.mvp * vec4<f32>(in.pos, 1.0);
	out.normal = (u.normalRot * vec4<f32>(in.normal, 0.0)).xyz;
	out.uv = in.uv;
	out.tint = in.tint;
	return out;
}

@fragment
fn fs_main(in: VertexOut) -> @location(0) vec4<f32> {
	let ndotl = max(dot(normalize(in.normal), normalize(u.lightDir.xyz)), 0.0);
	let light = 0.20 + 0.80 * ndotl;
	let texel = textureSample(tex, samp, in.uv);
	return vec4<f32>(texel.rgb * in.tint.rgb * light, 1.0);
}
`

const (
	mesh3DFovYRad      = float32(50.0 * math.Pi / 180.0)
	mesh3DNear         = float32(1.0)
	mesh3DFar          = float32(10.0)
	mesh3DCubeCenterZ  = float32(-3.5)
	mesh3DCubeHalf     = float32(0.62)
	mesh3DCubePitchRad = float32(0.22)
	mesh3DBackdropZ    = float32(-5.2)
	mesh3DBackdropHalf = float32(2.0)
)

var (
	mesh3DLightDir   = normalize3(-0.35, 0.25, 0.90)
	mesh3DFrameYaws  = [Mesh3DFrameCount]float32{-0.52, -0.18, 0.18, 0.52}
	mesh3DQuadColors = [4]color.RGBA{
		{R: 235, G: 60, B: 50, A: 255},   // top-left: warm red
		{R: 50, G: 225, B: 70, A: 255},   // top-right: vivid green
		{R: 55, G: 120, B: 240, A: 255},  // bottom-left: vivid blue
		{R: 245, G: 235, B: 205, A: 255}, // bottom-right: ivory
	}
)

// Mesh3DScene holds persistent GPU resources for a deterministic, depth-tested,
// textured, Lambertian-lit 3D scene (a rotating textured cube drawn before a
// larger static backdrop quad that must be rejected by the depth buffer where
// the cube overlaps it).
type Mesh3DScene struct {
	dev             *gpu.Device
	pipeline        *gpu.Pipeline
	cubeVertices    *gpu.Buffer
	cubeIndices     *gpu.Buffer
	backdropVerts   *gpu.Buffer
	backdropIndices *gpu.Buffer
	cubeUniforms    *gpu.Buffer
	backdropUniform *gpu.Buffer
	cubeGroup       *gpu.BindGroup
	backdropGroup   *gpu.BindGroup
	texture         *gpu.Texture
	sampler         *gpu.Sampler
}

// NewMesh3DScene allocates the persistent pipeline, buffers, procedural 4-quadrant
// RGBA texture, sampler, and bind groups for rendering the 3D mesh scene into
// targets with colorFormat and depthFormat.
func NewMesh3DScene(cx *core.Scope, dev *gpu.Device, colorFormat, depthFormat gpu.TextureFormat) (*Mesh3DScene, error) {
	mod, err := gpu.CompileWGSL(mesh3DWGSL)
	if err != nil {
		return nil, fmt.Errorf("CompileWGSL: %w", err)
	}

	bgl, err := dev.CreateBindGroupLayout(cx, []gpu.BindGroupLayoutEntry{
		{Binding: 0, Visibility: gpu.StageVertex | gpu.StageFragment, Type: gpu.BindingUniform},
		{Binding: 1, Visibility: gpu.StageFragment, Type: gpu.BindingTexture},
		{Binding: 2, Visibility: gpu.StageFragment, Type: gpu.BindingSampler},
	})
	if err != nil {
		return nil, fmt.Errorf("CreateBindGroupLayout: %w", err)
	}

	pipe, err := dev.CreatePipeline(cx, gpu.PipelineDesc{
		Label:    "gputest-mesh3d",
		Vertex:   gpu.ShaderStage{Module: mod, EntryPoint: "vs_main"},
		Fragment: gpu.ShaderStage{Module: mod, EntryPoint: "fs_main"},
		Layouts:  []*gpu.BindGroupLayout{bgl},
		VertexBuffers: []gpu.VertexBufferLayout{{
			Stride: 12 * 4,
			Attributes: []gpu.VertexAttribute{
				{Location: 0, Format: gpu.VertexFloat32x3, Offset: 0},
				{Location: 1, Format: gpu.VertexFloat32x3, Offset: 12},
				{Location: 2, Format: gpu.VertexFloat32x2, Offset: 24},
				{Location: 3, Format: gpu.VertexFloat32x4, Offset: 32},
			},
		}},
		Primitive: gpu.PrimitiveState{
			Topology:  gpu.TopologyTriangleList,
			FrontFace: gpu.FrontCCW,
			CullMode:  gpu.CullBack,
		},
		DepthStencil: &gpu.DepthStencilState{
			Format:       depthFormat,
			DepthWrite:   true,
			DepthCompare: gpu.CompareLess,
		},
		Targets: []gpu.ColorTargetState{{Format: colorFormat}},
	})
	if err != nil {
		return nil, fmt.Errorf("CreatePipeline: %w", err)
	}

	cubeVData, cubeIData := buildCubeMesh(mesh3DCubeHalf)
	cubeVerts, err := dev.CreateBuffer(cx, gpu.BufferDesc{Label: "mesh3d-cube-vb", Usage: gpu.UsageVertex, Data: cubeVData})
	if err != nil {
		return nil, fmt.Errorf("CreateBuffer cube vb: %w", err)
	}
	cubeIdx, err := dev.CreateBuffer(cx, gpu.BufferDesc{Label: "mesh3d-cube-ib", Usage: gpu.UsageIndex, Data: cubeIData})
	if err != nil {
		return nil, fmt.Errorf("CreateBuffer cube ib: %w", err)
	}

	backVData, backIData := buildBackdropQuad(mesh3DBackdropHalf, mesh3DBackdropZ)
	backVerts, err := dev.CreateBuffer(cx, gpu.BufferDesc{Label: "mesh3d-backdrop-vb", Usage: gpu.UsageVertex, Data: backVData})
	if err != nil {
		return nil, fmt.Errorf("CreateBuffer backdrop vb: %w", err)
	}
	backIdx, err := dev.CreateBuffer(cx, gpu.BufferDesc{Label: "mesh3d-backdrop-ib", Usage: gpu.UsageIndex, Data: backIData})
	if err != nil {
		return nil, fmt.Errorf("CreateBuffer backdrop ib: %w", err)
	}

	cubeUniforms, err := dev.CreateBuffer(cx, gpu.BufferDesc{
		Label: "mesh3d-cube-ubo",
		Usage: gpu.UsageUniform | gpu.UsageCopyDst,
		Data:  packMesh3DUniforms(1.0, 0, true),
	})
	if err != nil {
		return nil, fmt.Errorf("CreateBuffer cube ubo: %w", err)
	}
	backUniforms, err := dev.CreateBuffer(cx, gpu.BufferDesc{
		Label: "mesh3d-backdrop-ubo",
		Usage: gpu.UsageUniform | gpu.UsageCopyDst,
		Data:  packMesh3DUniforms(1.0, 0, false),
	})
	if err != nil {
		return nil, fmt.Errorf("CreateBuffer backdrop ubo: %w", err)
	}

	tex, err := dev.CreateTexture(cx, gpu.TextureDesc{
		Label:  "mesh3d-quadrant-tex",
		Width:  16,
		Height: 16,
		Format: gpu.FormatRGBA8Unorm,
		Usage:  gpu.TextureSampled | gpu.TextureCopyDst,
	})
	if err != nil {
		return nil, fmt.Errorf("CreateTexture: %w", err)
	}
	dev.WriteTextureRGBA(tex, 0, 0, buildQuadrantTexture(16))

	samp, err := dev.CreateSampler(cx, gpu.SamplerDesc{
		MinFilter: gpu.FilterNearest,
		MagFilter: gpu.FilterNearest,
		AddressU:  gpu.AddressClampToEdge,
		AddressV:  gpu.AddressClampToEdge,
	})
	if err != nil {
		return nil, fmt.Errorf("CreateSampler: %w", err)
	}

	cubeGroup, err := dev.CreateBindGroup(cx, bgl, []gpu.BindGroupEntry{
		{Binding: 0, Buffer: cubeUniforms},
		{Binding: 1, Texture: tex},
		{Binding: 2, Sampler: samp},
	})
	if err != nil {
		return nil, fmt.Errorf("CreateBindGroup cube: %w", err)
	}
	backGroup, err := dev.CreateBindGroup(cx, bgl, []gpu.BindGroupEntry{
		{Binding: 0, Buffer: backUniforms},
		{Binding: 1, Texture: tex},
		{Binding: 2, Sampler: samp},
	})
	if err != nil {
		return nil, fmt.Errorf("CreateBindGroup backdrop: %w", err)
	}

	return &Mesh3DScene{
		dev:             dev,
		pipeline:        pipe,
		cubeVertices:    cubeVerts,
		cubeIndices:     cubeIdx,
		backdropVerts:   backVerts,
		backdropIndices: backIdx,
		cubeUniforms:    cubeUniforms,
		backdropUniform: backUniforms,
		cubeGroup:       cubeGroup,
		backdropGroup:   backGroup,
		texture:         tex,
		sampler:         samp,
	}, nil
}

// UpdateUniforms writes the cube and backdrop camera/model uniforms for frameIndex
// and target dimensions (width, height) using Device.WriteBuffer without touching
// any UI state.
func (s *Mesh3DScene) UpdateUniforms(frameIndex, width, height int) {
	aspect := float32(1.0)
	if width > 0 && height > 0 {
		aspect = float32(width) / float32(height)
	}
	s.dev.WriteBuffer(s.cubeUniforms, 0, packMesh3DUniforms(aspect, frameIndex, true))
	s.dev.WriteBuffer(s.backdropUniform, 0, packMesh3DUniforms(aspect, frameIndex, false))
}

// RecordDraws records the two indexed draw calls into pass: first the rotating
// lit textured cube, then the larger static backdrop quad behind it (which must
// be occluded by the cube via CompareLess depth testing).
func (s *Mesh3DScene) RecordDraws(pass *gpu.RenderPass) {
	pass.SetPipeline(s.pipeline)

	pass.SetBindGroup(0, s.cubeGroup)
	pass.SetVertexBuffer(0, s.cubeVertices, 0)
	pass.SetIndexBuffer(s.cubeIndices, gpu.IndexUint16, 0)
	pass.DrawIndexed(36, 0, 0)

	pass.SetBindGroup(0, s.backdropGroup)
	pass.SetVertexBuffer(0, s.backdropVerts, 0)
	pass.SetIndexBuffer(s.backdropIndices, gpu.IndexUint16, 0)
	pass.DrawIndexed(6, 0, 0)
}

// RenderOffscreen updates uniforms for frameIndex and encodes one render pass
// into colorTex and depthTex on enc.
func (s *Mesh3DScene) RenderOffscreen(enc *gpu.Encoder, colorTex, depthTex *gpu.Texture, width, height, frameIndex int) {
	s.UpdateUniforms(frameIndex, width, height)
	pass := enc.BeginRenderPass(gpu.RenderPassDesc{
		ColorAttachments: []gpu.ColorAttachment{{
			Texture:    colorTex,
			LoadOp:     gpu.LoadClear,
			StoreOp:    gpu.StoreStore,
			ClearColor: Mesh3DClearColor,
		}},
		DepthStencil: &gpu.DepthStencilAttachment{
			Texture:      depthTex,
			DepthLoadOp:  gpu.LoadClear,
			DepthStoreOp: gpu.StoreDiscard,
			ClearDepth:   1.0,
		},
	})
	s.RecordDraws(pass)
	pass.End()
}

// RenderSurface updates uniforms for frameIndex and encodes one render pass
// directly into the view's swapchain color and depth attachments.
func (s *Mesh3DScene) RenderSurface(frame *gpu.Frame, width, height, frameIndex int) {
	s.UpdateUniforms(frameIndex, width, height)
	pass := frame.BeginRenderPass(gpu.RenderPassDesc{
		ColorAttachments: []gpu.ColorAttachment{{
			LoadOp:     gpu.LoadClear,
			StoreOp:    gpu.StoreStore,
			ClearColor: Mesh3DClearColor,
		}},
		DepthStencil: &gpu.DepthStencilAttachment{
			DepthLoadOp:  gpu.LoadClear,
			DepthStoreOp: gpu.StoreDiscard,
			ClearDepth:   1.0,
		},
	})
	s.RecordDraws(pass)
	pass.End()
}

// Mesh3DReference renders frameIndex of the 3D scene on NSGo's software GPU at
// width×height and returns tightly packed RGBA8 pixels.
func Mesh3DReference(t *testing.T, width, height, frameIndex int) []byte {
	t.Helper()
	sr := gpu.NewSoftwareRenderer(width, height, gpu.FormatDepth24Plus)
	defer sr.Close()
	return renderMesh3DOnRenderer(t, sr, width, height, []int{frameIndex})[0]
}

// CheckLitTextured3DMesh renders the depth-tested, textured, Lambertian-lit 3D
// mesh scene across multiple uniform-animated frames on r and holds its pixels
// to the software device reference and semantic depth/lighting/UV invariants.
func CheckLitTextured3DMesh(t *testing.T, r Renderer) {
	t.Helper()
	frames := []int{0, 1, 2, 3}
	sr := gpu.NewSoftwareRenderer(Mesh3DWidth, Mesh3DHeight, gpu.FormatDepth24Plus)
	defer sr.Close()

	want := renderMesh3DOnRenderer(t, sr, Mesh3DWidth, Mesh3DHeight, frames)
	got := renderMesh3DOnRenderer(t, r, Mesh3DWidth, Mesh3DHeight, frames)

	for i, fi := range frames {
		t.Run(fmt.Sprintf("frame_%d", fi), func(t *testing.T) {
			CompareMesh3D(t, fmt.Sprintf("%s frame %d", r.Device().Adapter().API, fi), got[i], want[i], Mesh3DWidth, Mesh3DHeight, 4)
			if fi == 0 {
				CheckMesh3DSemantics(t, got[i], Mesh3DWidth, Mesh3DHeight)
			}
		})
	}
	CheckMesh3DFramesDiffer(t, got[0], got[len(got)-1], Mesh3DWidth, Mesh3DHeight)
}

func renderMesh3DOnRenderer(t *testing.T, r Renderer, width, height int, frames []int) [][]byte {
	t.Helper()
	dev := r.Device()
	check := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %s: %v", dev.Adapter().API, what, err)
		}
	}

	colorTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Label:  "mesh3d-color",
		Width:  uint32(width),
		Height: uint32(height),
		Format: gpu.FormatRGBA8Unorm,
		Usage:  gpu.TextureRenderAttachment | gpu.TextureCopySrc,
	})
	check("CreateTexture color", err)
	defer colorTex.Close()

	depthTex, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Label:  "mesh3d-depth",
		Width:  uint32(width),
		Height: uint32(height),
		Format: gpu.FormatDepth24Plus,
		Usage:  gpu.TextureRenderAttachment,
	})
	check("CreateTexture depth", err)
	defer depthTex.Close()

	scene, err := NewMesh3DScene(nil, dev, gpu.FormatRGBA8Unorm, gpu.FormatDepth24Plus)
	check("NewMesh3DScene", err)

	out := make([][]byte, len(frames))
	for i, fi := range frames {
		enc := dev.BeginEncoder()
		scene.RenderOffscreen(enc, colorTex, depthTex, width, height, fi)
		dev.Submit(enc.Finish())

		var readErr error
		var got []byte
		done := false
		dev.ReadTexture(colorTex, gpu.TextureRegion{Width: uint32(width), Height: uint32(height)}, func(rgba []byte, err error) {
			readErr = err
			got = append([]byte(nil), rgba...)
			done = true
		})
		r.WaitIdle()
		check("LastError", r.LastError())
		check(fmt.Sprintf("ReadTexture frame %d", fi), readErr)
		if !done {
			t.Fatalf("%s: frame %d was not read back", dev.Adapter().API, fi)
		}
		out[i] = got
	}
	return out
}

// CompareMesh3D holds got RGBA8 pixels to the software reference want within tol
// per channel: interior pixels must match at the exact coordinate, while edge or
// texture-seam pixels must match at least one pixel in want's 3×3 neighborhood
// so cross-GPU rasterizer edge tie-breaking never causes false failures.
func CompareMesh3D(t *testing.T, label string, got, want []byte, w, h, tol int) {
	t.Helper()
	if len(got) != w*h*4 || len(want) != w*h*4 {
		t.Fatalf("%s: got %d bytes, want %d bytes for %dx%d", label, len(got), len(want), w, h)
	}
	interiorChecked := 0
	for y := range h {
		for x := range w {
			gp := pixelAt(got, w, x, y)
			wp := pixelAt(want, w, x, y)
			if isUniformNeighborhood(want, w, h, x, y, 1, 2) {
				interiorChecked++
				if maxRGBADiff(gp, wp) > tol {
					t.Fatalf("%s: interior pixel (%d, %d) = %v, software reference drew %v (tol %d)", label, x, y, gp, wp, tol)
				}
				continue
			}
			// Edge or UV seam pixel: allow 1-pixel rasterization shift in 3×3 neighborhood.
			if !matchesNeighborhood(gp, want, w, h, x, y, 1, tol) {
				t.Fatalf("%s: edge pixel (%d, %d) = %v did not match any pixel in software 3x3 neighborhood around %v (tol %d)", label, x, y, gp, wp, tol)
			}
		}
	}
	if interiorChecked < (w*h)/4 {
		t.Fatalf("%s: too few interior pixels checked (%d of %d)", label, interiorChecked, w*h)
	}
}

// CompareMesh3DCapture compares a window-composited RGBA capture (e.g. from
// nsgotest.App.GPUReadPixels) against the software reference over interior
// regions, avoiding outer view borders and allowing display color-profile drift.
func CompareMesh3DCapture(t *testing.T, label string, got *image.RGBA, want []byte, wantW, wantH, tol int) {
	t.Helper()
	if diff := DiffMesh3DCapture(label, got, want, wantW, wantH, tol); diff != "" {
		t.Fatal(diff)
	}
}

// DiffMesh3DCapture returns an empty string when got's interior regions match
// want within tol per channel, or a diagnostic mismatch description otherwise.
func DiffMesh3DCapture(label string, got *image.RGBA, want []byte, wantW, wantH, tol int) string {
	gb := got.Bounds()
	gw, gh := gb.Dx(), gb.Dy()
	if gw < 16 || gh < 16 {
		return fmt.Sprintf("%s: capture too small (%dx%d)", label, gw, gh)
	}
	checked := 0
	// Avoid the top-left corner (where an optional HUD label may sit) and 2px outer border.
	for y := 2; y < gh-2; y++ {
		for x := 2; x < gw-2; x++ {
			if x < gw/3 && y < gh/4 {
				continue
			}
			wx := x * wantW / gw
			wy := y * wantH / gh
			if !isUniformNeighborhood(want, wantW, wantH, wx, wy, 2, 2) {
				continue
			}
			checked++
			gp := got.RGBAAt(gb.Min.X+x, gb.Min.Y+y)
			wp := pixelAt(want, wantW, wx, wy)
			if maxRGBADiff(gp, wp) > tol {
				return fmt.Sprintf("%s: captured interior pixel (%d, %d) = %v, software reference at (%d, %d) drew %v (tol %d)", label, x, y, gp, wx, wy, wp, tol)
			}
		}
	}
	if checked < (gw*gh)/8 {
		return fmt.Sprintf("%s: too few captured interior pixels checked (%d of %d)", label, checked, gw*gh)
	}
	return ""
}

// CheckMesh3DSemantics verifies deterministic probes of frame 0 directly on rgba:
// background clear color, visible far backdrop rim, depth-tested front face
// textured quadrants (proving depth rejection of the later-drawn backdrop and
// non-flipped U/V), and noticeably darker Lambertian-shadowed side face.
func CheckMesh3DSemantics(t *testing.T, rgba []byte, w, h int) {
	t.Helper()
	aspect := float32(w) / float32(h)

	// 1. Bottom-right background clear corner (away from any top-left HUD).
	bgX, bgY := int(float32(w)*0.94), int(float32(h)*0.94)
	bg := pixelAt(rgba, w, bgX, bgY)
	if bg.R > 40 || bg.G > 50 || bg.B > 70 || bg.A < 250 {
		t.Errorf("background corner (%d,%d) = %v, want dark clear color near (20,30,48,255)", bgX, bgY, bg)
	}

	// 2. Far backdrop rim to the left of the cube (proves far quad actually drew).
	rimX, rimY := int(float32(w)*0.15), int(float32(h)*0.50)
	rim := pixelAt(rgba, w, rimX, rimY)
	if rim.G < 140 || rim.B < 130 || rim.R > 115 {
		t.Errorf("backdrop rim (%d,%d) = %v, want cyan-teal far backdrop quad", rimX, rimY, rim)
	}

	// 3. Project the +Z front face quadrant centers for frame 0 (yaw = -0.52) so
	// probes always land squarely inside each quadrant at any resolution/aspect.
	mvpCube := cubeMVP(aspect, 0)
	tlX, tlY := projectPoint(mvpCube, -0.45*mesh3DCubeHalf, 0.45*mesh3DCubeHalf, mesh3DCubeHalf, w, h)
	trX, trY := projectPoint(mvpCube, 0.45*mesh3DCubeHalf, 0.45*mesh3DCubeHalf, mesh3DCubeHalf, w, h)
	blX, blY := projectPoint(mvpCube, -0.45*mesh3DCubeHalf, -0.45*mesh3DCubeHalf, mesh3DCubeHalf, w, h)

	frontTL := pixelAt(rgba, w, tlX, tlY)
	frontTR := pixelAt(rgba, w, trX, trY)
	frontBL := pixelAt(rgba, w, blX, blY)

	if frontTL.R < 160 || frontTL.G > 95 || frontTL.B > 85 {
		t.Errorf("front +Z TL quadrant (%d,%d) = %v, want brightly lit red (depth test must reject cyan backdrop)", tlX, tlY, frontTL)
	}
	if frontTR.G < 150 || frontTR.R > 90 || frontTR.B > 105 {
		t.Errorf("front +Z TR quadrant (%d,%d) = %v, want brightly lit green (checks U orientation)", trX, trY, frontTR)
	}
	if frontBL.B < 160 || frontBL.R > 95 {
		t.Errorf("front +Z BL quadrant (%d,%d) = %v, want brightly lit blue (checks V orientation)", blX, blY, frontBL)
	}

	// 4. Project the +X shadowed side face (TL red quadrant) and confirm directional
	// Lambertian lighting makes it significantly darker than the lit +Z face.
	sideX, sideY := projectPoint(mvpCube, mesh3DCubeHalf, 0.45*mesh3DCubeHalf, 0.45*mesh3DCubeHalf, w, h)
	sideTL := pixelAt(rgba, w, sideX, sideY)
	if sideTL.R < 35 || sideTL.R > 110 || sideTL.G > 45 || sideTL.B > 45 {
		t.Errorf("shadowed +X side face TL (%d,%d) = %v, want darkened red (~67,17,14) from directional lighting", sideX, sideY, sideTL)
	}
	if int(frontTL.R)-int(sideTL.R) < 90 {
		t.Errorf("directional lighting contrast too small: frontTL.R=%d vs sideTL.R=%d", frontTL.R, sideTL.R)
	}
}

// CheckMesh3DFramesDiffer asserts that uniform-driven rotation changed a
// substantial number of pixels between frameA and frameB.
func CheckMesh3DFramesDiffer(t *testing.T, frameA, frameB []byte, w, h int) {
	t.Helper()
	if len(frameA) != w*h*4 || len(frameB) != w*h*4 {
		t.Fatalf("frame size mismatch: %d vs %d for %dx%d", len(frameA), len(frameB), w, h)
	}
	changed := 0
	for y := range h {
		for x := range w {
			if maxRGBADiff(pixelAt(frameA, w, x, y), pixelAt(frameB, w, x, y)) > 40 {
				changed++
			}
		}
	}
	minChanged := (w * h) / 20
	if changed < minChanged {
		t.Fatalf("only %d pixels changed by >40 between animated frames (want >= %d)", changed, minChanged)
	}
}

func pixelAt(rgba []byte, w, x, y int) color.RGBA {
	i := (y*w + x) * 4
	return color.RGBA{R: rgba[i], G: rgba[i+1], B: rgba[i+2], A: rgba[i+3]}
}

func maxRGBADiff(a, b color.RGBA) int {
	abs := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return max(abs(a.R, b.R), abs(a.G, b.G), abs(a.B, b.B), abs(a.A, b.A))
}

func isUniformNeighborhood(rgba []byte, w, h, x, y, radius, tol int) bool {
	if x < radius || y < radius || x >= w-radius || y >= h-radius {
		return false
	}
	center := pixelAt(rgba, w, x, y)
	for dy := -radius; dy <= radius; dy++ {
		for dx := -radius; dx <= radius; dx++ {
			if maxRGBADiff(center, pixelAt(rgba, w, x+dx, y+dy)) > tol {
				return false
			}
		}
	}
	return true
}

func matchesNeighborhood(got color.RGBA, want []byte, w, h, x, y, radius, tol int) bool {
	for dy := -radius; dy <= radius; dy++ {
		ny := y + dy
		if ny < 0 || ny >= h {
			continue
		}
		for dx := -radius; dx <= radius; dx++ {
			nx := x + dx
			if nx < 0 || nx >= w {
				continue
			}
			if maxRGBADiff(got, pixelAt(want, w, nx, ny)) <= tol {
				return true
			}
		}
	}
	return false
}

func buildQuadrantTexture(size int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	half := size / 2
	for y := range size {
		for x := range size {
			idx := 0
			if x >= half {
				idx |= 1
			}
			if y >= half {
				idx |= 2
			}
			img.SetRGBA(x, y, mesh3DQuadColors[idx])
		}
	}
	return img
}

func buildCubeMesh(h float32) ([]byte, []byte) {
	type face struct {
		normal [3]float32
		verts  [4][3]float32 // TL, BL, BR, TR in CCW order
	}
	faces := []face{
		// +Z front
		{normal: [3]float32{0, 0, 1}, verts: [4][3]float32{{-h, h, h}, {-h, -h, h}, {h, -h, h}, {h, h, h}}},
		// +X right
		{normal: [3]float32{1, 0, 0}, verts: [4][3]float32{{h, h, h}, {h, -h, h}, {h, -h, -h}, {h, h, -h}}},
		// -X left
		{normal: [3]float32{-1, 0, 0}, verts: [4][3]float32{{-h, h, -h}, {-h, -h, -h}, {-h, -h, h}, {-h, h, h}}},
		// -Z back
		{normal: [3]float32{0, 0, -1}, verts: [4][3]float32{{h, h, -h}, {h, -h, -h}, {-h, -h, -h}, {-h, h, -h}}},
		// +Y top
		{normal: [3]float32{0, 1, 0}, verts: [4][3]float32{{-h, h, -h}, {-h, h, h}, {h, h, h}, {h, h, -h}}},
		// -Y bottom
		{normal: [3]float32{0, -1, 0}, verts: [4][3]float32{{-h, -h, h}, {-h, -h, -h}, {h, -h, -h}, {h, -h, h}}},
	}
	uvs := [4][2]float32{{0, 0}, {0, 1}, {1, 1}, {1, 0}}

	var vbuf, ibuf []byte
	for fi, f := range faces {
		base := uint16(fi * 4)
		for vi, p := range f.verts {
			vbuf = appendMesh3DVertex(vbuf, p, f.normal, uvs[vi], [4]float32{1, 1, 1, 1})
		}
		for _, idx := range [6]uint16{base, base + 1, base + 2, base, base + 2, base + 3} {
			ibuf = binary.LittleEndian.AppendUint16(ibuf, idx)
		}
	}
	return vbuf, ibuf
}

func buildBackdropQuad(h, z float32) ([]byte, []byte) {
	// Samples the bright ivory BR quadrant (0.75, 0.75) multiplied by cyan-teal tint
	// so the backdrop rim is uniform and unmistakably distinct from cube and clear color.
	normal := [3]float32{0, 0, 1}
	uv := [2]float32{0.75, 0.75}
	tint := [4]float32{0.35, 0.88, 0.92, 1.0}
	verts := [4][3]float32{{-h, h, z}, {-h, -h, z}, {h, -h, z}, {h, h, z}}

	var vbuf, ibuf []byte
	for _, p := range verts {
		vbuf = appendMesh3DVertex(vbuf, p, normal, uv, tint)
	}
	for _, idx := range [6]uint16{0, 1, 2, 0, 2, 3} {
		ibuf = binary.LittleEndian.AppendUint16(ibuf, idx)
	}
	return vbuf, ibuf
}

func appendMesh3DVertex(dst []byte, pos, normal [3]float32, uv [2]float32, tint [4]float32) []byte {
	for _, v := range [12]float32{
		pos[0], pos[1], pos[2],
		normal[0], normal[1], normal[2],
		uv[0], uv[1],
		tint[0], tint[1], tint[2], tint[3],
	} {
		dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(v))
	}
	return dst
}

func packMesh3DUniforms(aspect float32, frameIndex int, rotatingCube bool) []byte {
	proj := perspectiveRH(mesh3DFovYRad, aspect, mesh3DNear, mesh3DFar)
	var mvp, rot [16]float32
	if rotatingCube {
		rot = cubeRotation(frameIndex)
		mvp = mulMat4(proj, mulMat4(translateMat4(0, 0, mesh3DCubeCenterZ), rot))
	} else {
		rot = identityMat4()
		mvp = proj
	}

	out := make([]byte, 0, (16+16+4)*4)
	for _, v := range mvp {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(v))
	}
	for _, v := range rot {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(v))
	}
	for _, v := range [4]float32{mesh3DLightDir[0], mesh3DLightDir[1], mesh3DLightDir[2], 0} {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(v))
	}
	return out
}

func cubeRotation(frameIndex int) [16]float32 {
	yaw := mesh3DFrameYaws[frameIndex%len(mesh3DFrameYaws)]
	return mulMat4(rotXMat4(mesh3DCubePitchRad), rotYMat4(yaw))
}

func cubeMVP(aspect float32, frameIndex int) [16]float32 {
	proj := perspectiveRH(mesh3DFovYRad, aspect, mesh3DNear, mesh3DFar)
	return mulMat4(proj, mulMat4(translateMat4(0, 0, mesh3DCubeCenterZ), cubeRotation(frameIndex)))
}

func projectPoint(mvp [16]float32, x, y, z float32, w, h int) (int, int) {
	cx := mvp[0]*x + mvp[4]*y + mvp[8]*z + mvp[12]
	cy := mvp[1]*x + mvp[5]*y + mvp[9]*z + mvp[13]
	cw := mvp[3]*x + mvp[7]*y + mvp[11]*z + mvp[15]
	ndcX := cx / cw
	ndcY := cy / cw
	px := int(math.Round(float64((ndcX*0.5 + 0.5) * float32(w))))
	py := int(math.Round(float64((0.5 - ndcY*0.5) * float32(h))))
	return min(max(px, 0), w-1), min(max(py, 0), h-1)
}

func normalize3(x, y, z float32) [3]float32 {
	l := float32(math.Sqrt(float64(x*x + y*y + z*z)))
	return [3]float32{x / l, y / l, z / l}
}

func identityMat4() [16]float32 {
	return [16]float32{
		1, 0, 0, 0,
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}
}

func translateMat4(tx, ty, tz float32) [16]float32 {
	return [16]float32{
		1, 0, 0, 0,
		0, 1, 0, 0,
		0, 0, 1, 0,
		tx, ty, tz, 1,
	}
}

func rotXMat4(rad float32) [16]float32 {
	c, s := float32(math.Cos(float64(rad))), float32(math.Sin(float64(rad)))
	return [16]float32{
		1, 0, 0, 0,
		0, c, s, 0,
		0, -s, c, 0,
		0, 0, 0, 1,
	}
}

func rotYMat4(rad float32) [16]float32 {
	c, s := float32(math.Cos(float64(rad))), float32(math.Sin(float64(rad)))
	return [16]float32{
		c, 0, -s, 0,
		0, 1, 0, 0,
		s, 0, c, 0,
		0, 0, 0, 1,
	}
}

func perspectiveRH(fovYRad, aspect, near, far float32) [16]float32 {
	f := float32(1.0 / math.Tan(float64(fovYRad)/2.0))
	return [16]float32{
		f / aspect, 0, 0, 0,
		0, f, 0, 0,
		0, 0, far / (near - far), -1,
		0, 0, (far * near) / (near - far), 0,
	}
}

func mulMat4(a, b [16]float32) [16]float32 {
	var out [16]float32
	for c := range 4 {
		for r := range 4 {
			var sum float32
			for k := range 4 {
				sum += a[k*4+r] * b[c*4+k]
			}
			out[c*4+r] = sum
		}
	}
	return out
}
