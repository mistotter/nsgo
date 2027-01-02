package gpupixels_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/gpu"
	"github.com/nsgo-dev/nsgo/internal/platform/gputest"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestViewLitTextured3DMeshPixelParityAndZeroCommits mounts a depth-tested,
// textured, Lambertian-lit 3D mesh inside a real gpu.View with a native HUD
// child, advances uniform-driven rotation across consecutive frames with zero
// UI view-tree commits per frame, and compares both Device.ReadSurface and
// window-composited GPUReadPixels against the software GPU reference (#5791).
func TestViewLitTextured3DMeshPixelParityAndZeroCommits(t *testing.T) {
	type readResult struct {
		frame int
		w, h  int
		rgba  []byte
		err   error
	}

	var (
		supported      bool
		hudLabel       *core.Signal[string]
		ready          = make(chan struct{}, 1)
		animGate       atomic.Bool
		renderedFrames atomic.Int32
		readsDone      atomic.Int32
		mu             sync.Mutex
		reads          = map[int]readResult{}
		gpuErrs        []gpu.Error
		surfW, surfH   int
	)

	const lastFrame = gputest.Mesh3DFrameCount - 1

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		supported = cx.Env().SupportsGPU()
		hudLabel = core.NewSignal(cx, "3D")
		var scene *gputest.Mesh3DScene
		var step int
		return core.View{
			Style: core.Style{
				FlexGrow:   1,
				Padding:    core.All(16),
				Background: core.RGB(0x000000),
			},
			Children: []core.Node{
				gpu.View(cx, gpu.ViewProps{
					TestID:      "viewport",
					DepthFormat: gpu.FormatDepth24Plus,
					Style: core.Style{
						Width:  core.Pt(gputest.Mesh3DWidth),
						Height: core.Pt(gputest.Mesh3DHeight),
					},
					Children: []core.Node{
						core.Text{
							TestID:      "hud",
							ContentFunc: hudLabel.Get,
							Style: core.Style{
								Position: core.Absolute,
								Left:     core.Pt(2),
								Top:      core.Pt(2),
								FontSize: 10,
								Color:    core.RGB(0xffffff),
							},
						},
					},
					OnReady: func(dev *gpu.Device) {
						t.Logf("gpu.View adapter: %+v surface=%s", dev.Adapter(), dev.SurfaceFormat())
						var err error
						scene, err = gputest.NewMesh3DScene(cx, dev, dev.SurfaceFormat(), gpu.FormatDepth24Plus)
						if err != nil {
							t.Errorf("NewMesh3DScene: %v", err)
						}
						select {
						case ready <- struct{}{}:
						default:
						}
					},
					OnFrame: func(f *gpu.Frame) {
						if scene == nil {
							return
						}
						w, h := f.Device().SurfaceSize()
						if w <= 0 || h <= 0 {
							return
						}
						if !animGate.Load() {
							// Warm frame before the zero-commit measurement window starts.
							scene.RenderSurface(f, w, h, 0)
							f.Submit()
							return
						}
						fi := step
						if fi > lastFrame {
							fi = lastFrame
						}
						scene.RenderSurface(f, w, h, fi)
						f.Submit()
						if step == 0 || step == lastFrame {
							captureFrame := step
							cw, ch := w, h
							f.Device().ReadSurface(func(rgba []byte, err error) {
								mu.Lock()
								reads[captureFrame] = readResult{
									frame: captureFrame,
									w:     cw,
									h:     ch,
									rgba:  append([]byte(nil), rgba...),
									err:   err,
								}
								surfW, surfH = cw, ch
								mu.Unlock()
								readsDone.Add(1)
							})
						}
						if step < gputest.Mesh3DFrameCount {
							step++
							renderedFrames.Store(int32(step))
						}
					},
					OnError: func(err gpu.Error) {
						mu.Lock()
						gpuErrs = append(gpuErrs, err)
						mu.Unlock()
					},
				}),
			},
		}
	}, nsgotest.Size(300, 200), nsgotest.Measure())

	if !supported {
		t.Skip("gpu.View is not supported in this environment")
	}

	app.WaitUntil(15*time.Second, func() bool { return len(ready) == 1 })
	app.Find("id:hud")
	app.Settle()

	// Snapshot view-tree commits after initial mount & ready have completely settled,
	// then open the animation gate so 4 consecutive GPU frames run off-commit.
	commitsBefore := app.CommitCount()
	animGate.Store(true)

	if nsgotest.Target() == "" {
		for i := 0; i < gputest.Mesh3DFrameCount+2 && (renderedFrames.Load() < gputest.Mesh3DFrameCount || readsDone.Load() < 2); i++ {
			app.Advance(16 * time.Millisecond)
		}
	} else {
		app.WaitUntil(15*time.Second, func() bool {
			return renderedFrames.Load() >= gputest.Mesh3DFrameCount && readsDone.Load() >= 2
		})
	}

	commitsAfter := app.CommitCount()
	if commitsAfter != commitsBefore {
		t.Fatalf("UI view-tree commits during %d consecutive animated GPU frames = %d (before=%d, after=%d), want 0", gputest.Mesh3DFrameCount, commitsAfter-commitsBefore, commitsBefore, commitsAfter)
	}

	mu.Lock()
	errsCopy := append([]gpu.Error(nil), gpuErrs...)
	r0, ok0 := reads[0]
	rLast, okLast := reads[lastFrame]
	cw, ch := surfW, surfH
	mu.Unlock()

	if len(errsCopy) != 0 {
		t.Fatalf("OnError: %v", errsCopy)
	}
	if !ok0 || !okLast {
		t.Fatalf("missing ReadSurface results: frame0=%t frame%d=%t", ok0, lastFrame, okLast)
	}
	if r0.err != nil {
		t.Fatalf("ReadSurface frame 0: %v", r0.err)
	}
	if rLast.err != nil {
		t.Fatalf("ReadSurface frame %d: %v", lastFrame, rLast.err)
	}

	want0 := gputest.Mesh3DReference(t, r0.w, r0.h, 0)
	wantLast := gputest.Mesh3DReference(t, rLast.w, rLast.h, lastFrame)

	gputest.CompareMesh3D(t, fmt.Sprintf("%s ReadSurface frame 0", nsgotest.Target()), r0.rgba, want0, r0.w, r0.h, 4)
	gputest.CheckMesh3DSemantics(t, r0.rgba, r0.w, r0.h)
	gputest.CompareMesh3D(t, fmt.Sprintf("%s ReadSurface frame %d", nsgotest.Target(), lastFrame), rLast.rgba, wantLast, rLast.w, rLast.h, 4)
	if r0.w == rLast.w && r0.h == rLast.h {
		gputest.CheckMesh3DFramesDiffer(t, r0.rgba, rLast.rgba, r0.w, r0.h)
	}

	// On targets with native window capture (macOS, iOS, headless), also verify
	// that the composited window pixels match the final animated frame.
	if target := nsgotest.Target(); target == "" || target == "macos" || target == "ios_simulator" || target == "ios" {
		var captureErr string
		for deadline := time.Now().Add(5 * time.Second); ; {
			img, err := app.GPUReadPixels("id:viewport")
			if err != nil {
				t.Fatalf("GPUReadPixels: %v", err)
			}
			captureErr = gputest.DiffMesh3DCapture(fmt.Sprintf("%s GPUReadPixels", target), img, wantLast, cw, ch, 18)
			if captureErr == "" || time.Now().After(deadline) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if captureErr != "" {
			app.Screenshot("gpu-mesh3d-parity")
			t.Fatal(captureErr)
		}
	}

	// Mutating the HUD signal confirms CommitCount catches real UI commits.
	app.Post(func() { hudLabel.Set("3D-ok") })
	app.Settle()
	if got := app.CommitCount(); got <= commitsBefore {
		t.Fatalf("CommitCount() after HUD update = %d, want > %d", got, commitsBefore)
	}
	app.Find("text:3D-ok")
}
