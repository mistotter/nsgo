package gpu_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/gpu"
	"github.com/nsgo-dev/nsgo/internal/platform/gputest"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestHardwareRendererLitTextured3DMesh holds the host's hardware GPU to the
// software device on a depth-tested, textured, Lambertian-lit 3D mesh across
// uniform-animated frames (#5791).
func TestHardwareRendererLitTextured3DMesh(t *testing.T) {
	gputest.CheckLitTextured3DMesh(t, newHardwareRenderer(t, gputest.Mesh3DWidth, gputest.Mesh3DHeight))
}

// TestGPUViewLitTextured3DMeshZeroCommits mounts a depth-tested, textured,
// lit 3D mesh inside gpu.View with a native HUD child, steps consecutive
// uniform-animated frames off-commit, verifies zero UI view-tree commits per
// frame, and holds rendered pixels to the software reference (#5791).
func TestGPUViewLitTextured3DMeshZeroCommits(t *testing.T) {
	var (
		hudText    *core.Signal[string]
		scene      *gputest.Mesh3DScene
		frameStep  int
		readFrames = map[int][]byte{}
		readErrs   []error
		gpuErrs    []gpu.Error
	)

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hudText = core.NewSignal(cx, "HUD")
		return gpu.View(cx, gpu.ViewProps{
			TestID:      "viewport",
			DepthFormat: gpu.FormatDepth24Plus,
			Style: core.Style{
				Width:  core.Pt(gputest.Mesh3DWidth),
				Height: core.Pt(gputest.Mesh3DHeight),
			},
			Children: []core.Node{
				core.Text{
					TestID:      "hud",
					ContentFunc: hudText.Get,
					Style: core.Style{
						Position: core.Absolute,
						Left:     core.Pt(2),
						Top:      core.Pt(2),
						FontSize: 10,
					},
				},
			},
			OnReady: func(dev *gpu.Device) {
				var err error
				scene, err = gputest.NewMesh3DScene(cx, dev, dev.SurfaceFormat(), gpu.FormatDepth24Plus)
				if err != nil {
					t.Errorf("NewMesh3DScene: %v", err)
				}
			},
			OnFrame: func(frame *gpu.Frame) {
				if scene == nil {
					return
				}
				step := frameStep
				if step >= gputest.Mesh3DFrameCount {
					step = gputest.Mesh3DFrameCount - 1
				}
				w, h := frame.Device().SurfaceSize()
				scene.RenderSurface(frame, w, h, step)
				frame.Submit()
				if frameStep == 0 || frameStep == gputest.Mesh3DFrameCount-1 {
					fi := frameStep
					frame.Device().ReadSurface(func(rgba []byte, err error) {
						if err != nil {
							readErrs = append(readErrs, err)
							return
						}
						readFrames[fi] = append([]byte(nil), rgba...)
					})
				}
				frameStep++
			},
			OnError: func(err gpu.Error) { gpuErrs = append(gpuErrs, err) },
		})
	}, nsgotest.Size(gputest.Mesh3DWidth, gputest.Mesh3DHeight), nsgotest.ManualFrames())

	app.Find("id:hud")
	commitsBefore := app.CommitCount()
	if commitsBefore < 1 {
		t.Fatalf("CommitCount() after initial mount = %d, want >= 1", commitsBefore)
	}

	// Drive consecutive animated GPU frames; only GPU uniforms change inside OnFrame.
	for range gputest.Mesh3DFrameCount {
		app.Advance(16 * time.Millisecond)
	}

	if got := app.CommitCount(); got != commitsBefore {
		t.Fatalf("view-tree commits during %d animated GPU frames = %d (before=%d, after=%d), want 0", gputest.Mesh3DFrameCount, got-commitsBefore, commitsBefore, got)
	}
	if frameStep < gputest.Mesh3DFrameCount {
		t.Fatalf("frameStep = %d, want >= %d", frameStep, gputest.Mesh3DFrameCount)
	}
	if len(gpuErrs) != 0 {
		t.Fatalf("OnError: %v", gpuErrs)
	}
	if len(readErrs) != 0 {
		t.Fatalf("ReadSurface errors: %v", readErrs)
	}

	frames := app.GPUFrames()
	rendered := 0
	for _, fr := range frames {
		if fr.DrawsCount >= 2 {
			rendered++
		}
	}
	if rendered < gputest.Mesh3DFrameCount {
		t.Fatalf("recorded GPU frames with >=2 draws = %d, want >= %d (all=%+v)", rendered, gputest.Mesh3DFrameCount, frames)
	}

	for _, fi := range []int{0, gputest.Mesh3DFrameCount - 1} {
		got := readFrames[fi]
		if len(got) == 0 {
			t.Fatalf("ReadSurface missing frame %d", fi)
		}
		want := gputest.Mesh3DReference(t, gputest.Mesh3DWidth, gputest.Mesh3DHeight, fi)
		gputest.CompareMesh3D(t, "headless gpu.View", got, want, gputest.Mesh3DWidth, gputest.Mesh3DHeight, 2)
		if fi == 0 {
			gputest.CheckMesh3DSemantics(t, got, gputest.Mesh3DWidth, gputest.Mesh3DHeight)
		}
	}
	gputest.CheckMesh3DFramesDiffer(t, readFrames[0], readFrames[gputest.Mesh3DFrameCount-1], gputest.Mesh3DWidth, gputest.Mesh3DHeight)

	// GPUReadPixels must also match the final frame's software reference.
	img, err := app.GPUReadPixels("id:viewport")
	if err != nil {
		t.Fatalf("GPUReadPixels: %v", err)
	}
	wantLast := gputest.Mesh3DReference(t, gputest.Mesh3DWidth, gputest.Mesh3DHeight, gputest.Mesh3DFrameCount-1)
	gputest.CompareMesh3D(t, "headless GPUReadPixels", img.Pix, wantLast, gputest.Mesh3DWidth, gputest.Mesh3DHeight, 2)

	// Updating the HUD signal proves CommitCount detects real UI commits.
	app.Post(func() { hudText.Set("HUD-updated") })
	app.Settle()
	if got := app.CommitCount(); got <= commitsBefore {
		t.Fatalf("CommitCount() after HUD signal update = %d, want > %d", got, commitsBefore)
	}
	app.Find("text:HUD-updated")
}
