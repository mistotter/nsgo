//go:build js && wasm

package web

import (
	"encoding/binary"
	"syscall/js"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/webgl"
)

// TestWebGPUUntimedFrameClearsPassTimingsMock verifies that webgpuBackend emits
// an empty GPUEventPassTimings after an untimed frame, suppresses redundant
// clears on consecutive untimed frames and ops-only flushes, and preserves FIFO
// ordering when an untimed frame is submitted while an earlier timed frame's
// mapAsync promise is still in flight.
func TestWebGPUUntimedFrameClearsPassTimingsMock(t *testing.T) {
	var funcs []js.Func
	t.Cleanup(func() {
		for _, fn := range funcs {
			fn.Release()
		}
	})
	makeFn := func(fn func(args []js.Value) any) js.Func {
		jf := js.FuncOf(func(_ js.Value, args []js.Value) any { return fn(args) })
		funcs = append(funcs, jf)
		return jf
	}

	type pendingMap struct {
		resolve js.Value
		raw     []byte
	}
	var pendingMaps []*pendingMap

	newObj := func() js.Value { return js.Global().Get("Object").New() }

	mockPassEnc := newObj()
	mockPassEnc.Set("end", makeFn(func([]js.Value) any { return nil }))

	mockCmdBuf := newObj()
	mockEnc := newObj()
	mockEnc.Set("beginRenderPass", makeFn(func([]js.Value) any { return mockPassEnc }))
	mockEnc.Set("beginComputePass", makeFn(func([]js.Value) any { return mockPassEnc }))
	mockEnc.Set("resolveQuerySet", makeFn(func([]js.Value) any { return nil }))
	mockEnc.Set("copyBufferToBuffer", makeFn(func([]js.Value) any { return nil }))
	mockEnc.Set("copyTextureToTexture", makeFn(func([]js.Value) any { return nil }))
	mockEnc.Set("finish", makeFn(func([]js.Value) any { return mockCmdBuf }))

	mockQueue := newObj()
	mockQueue.Set("submit", makeFn(func([]js.Value) any { return nil }))
	mockQueue.Set("writeBuffer", makeFn(func([]js.Value) any { return nil }))

	mockTexView := newObj()
	mockSwapTex := newObj()
	mockSwapTex.Set("createView", makeFn(func([]js.Value) any { return mockTexView }))
	mockCtx := newObj()
	mockCtx.Set("getCurrentTexture", makeFn(func([]js.Value) any { return mockSwapTex }))
	mockCtx.Set("unconfigure", makeFn(func([]js.Value) any { return nil }))

	mockDevice := newObj()
	mockDevice.Set("createCommandEncoder", makeFn(func([]js.Value) any { return mockEnc }))
	mockDevice.Set("createQuerySet", makeFn(func([]js.Value) any {
		qs := newObj()
		qs.Set("destroy", makeFn(func([]js.Value) any { return nil }))
		return qs
	}))
	mockDevice.Set("createBuffer", makeFn(func(args []js.Value) any {
		size := args[0].Get("size").Int()
		buf := newObj()
		buf.Set("destroy", makeFn(func([]js.Value) any { return nil }))
		buf.Set("unmap", makeFn(func([]js.Value) any { return nil }))
		raw := make([]byte, max(size, 16))
		if len(raw) >= 16 {
			binary.LittleEndian.PutUint64(raw[0:8], 1000)
			binary.LittleEndian.PutUint64(raw[8:16], 501_000) // 500us
		}
		buf.Set("getMappedRange", makeFn(func([]js.Value) any {
			ab := js.Global().Get("ArrayBuffer").New(len(raw))
			u8 := js.Global().Get("Uint8Array").New(ab)
			js.CopyBytesToJS(u8, raw)
			return ab
		}))
		buf.Set("mapAsync", makeFn(func([]js.Value) any {
			pm := &pendingMap{raw: raw}
			pendingMaps = append(pendingMaps, pm)
			p := newObj()
			p.Set("then", makeFn(func(targs []js.Value) any {
				pm.resolve = targs[0]
				return p
			}))
			return p
		}))
		return buf
	}))
	mockDevice.Set("destroy", makeFn(func([]js.Value) any { return nil }))

	var timingEvents [][]driver.GPUPassTiming
	ctrl := webgl.NewController(1)
	ctrl.Width, ctrl.Height = 8, 8
	ctrl.MarkReady(webgl.BackendWebGPU, driver.GPUFormatRGBA8Unorm, driver.DefaultGPULimits(), driver.GPUFeatures{TimestampQueries: true}, driver.GPUAdapterInfo{API: driver.GPUAPIWebGPU})

	g := &gpuView{
		ctrl:         ctrl,
		pendingFuncs: map[*js.Func]struct{}{},
		onEvent: func(ev *driver.GPUEvent) {
			if ev.Kind == driver.GPUEventPassTimings {
				timingEvents = append(timingEvents, ev.PassTimings)
			}
		},
	}
	b := &webgpuBackend{
		g:                g,
		device:           mockDevice,
		queue:            mockQueue,
		ctx:              mockCtx,
		surfaceFormat:    driver.GPUFormatRGBA8Unorm,
		surfaceFormatStr: "rgba8unorm",
		width:            8,
		height:           8,
		sampleCount:      1,
		buffers:          map[driver.GPUID]*webgpuBuffer{},
		textures:         map[driver.GPUID]*webgpuTexture{},
		samplers:         map[driver.GPUID]*webgpuSampler{},
		layouts:          map[driver.GPUID]*webgpuBindGroupLayout{},
		bindGroups:       map[driver.GPUID]*webgpuBindGroup{},
		pipelines:        map[driver.GPUID]*webgpuPipeline{},
		computePipelines: map[driver.GPUID]*webgpuComputePipeline{},
		mipmapPipes:      map[driver.GPUTextureFormat]js.Value{},
		timestampQueries: true,
	}
	defer b.destroy()

	untimedPass := driver.GPUPass{ColorAttachments: []driver.GPUColorAttachment{{LoadOp: driver.GPULoadClear, StoreOp: driver.GPUStoreStore}}}
	timedPass := func(label string) driver.GPUPass {
		p := untimedPass
		p.TimingLabel = label
		return p
	}

	// Initial untimed frame emits no timing events.
	b.submit(driver.GPUFrame{Passes: []driver.GPUPass{untimedPass}})
	if len(timingEvents) != 0 {
		t.Fatalf("initial untimed frame emitted %+v, want none", timingEvents)
	}

	// Timed frame resolves via mapAsync and emits its timing.
	b.submit(driver.GPUFrame{Passes: []driver.GPUPass{timedPass("first")}})
	if len(pendingMaps) != 1 || len(timingEvents) != 0 {
		t.Fatalf("before mapAsync: pending=%d events=%+v", len(pendingMaps), timingEvents)
	}
	pendingMaps[0].resolve.Invoke(js.Undefined())
	pendingMaps = nil
	if len(timingEvents) != 1 || len(timingEvents[0]) != 1 || timingEvents[0][0].Label != "first" {
		t.Fatalf("after mapAsync: timingEvents = %+v, want [[first]]", timingEvents)
	}
	timingEvents = nil

	// Ops-only flush preserves timings and emits no event.
	b.submit(driver.GPUFrame{Ops: []driver.GPUResourceOp{{Kind: driver.GPUOpCreateBuffer, ID: 1, Buffer: &driver.GPUBufferDesc{Size: 16, Usage: driver.GPUBufferUniform}}}})
	if len(timingEvents) != 0 {
		t.Fatalf("ops-only flush emitted %+v, want none", timingEvents)
	}

	// Untimed frame when no prior timed frame is in flight clears immediately.
	b.submit(driver.GPUFrame{Passes: []driver.GPUPass{untimedPass}})
	if len(timingEvents) != 1 || len(timingEvents[0]) != 0 {
		t.Fatalf("after untimed frame: timingEvents = %+v, want [empty]", timingEvents)
	}
	timingEvents = nil

	// Consecutive untimed frame emits no redundant empty event.
	b.submit(driver.GPUFrame{Passes: []driver.GPUPass{untimedPass}})
	if len(timingEvents) != 0 {
		t.Fatalf("second untimed frame emitted %+v, want none", timingEvents)
	}

	// Pipelined timed -> untimed -> timed where the second timed mapAsync resolves
	// out-of-order before the first must still emit [p1, empty, p3] in strict FIFO order.
	b.submit(driver.GPUFrame{Passes: []driver.GPUPass{timedPass("p1")}})
	b.submit(driver.GPUFrame{Passes: []driver.GPUPass{untimedPass}})
	b.submit(driver.GPUFrame{Passes: []driver.GPUPass{timedPass("p3")}})
	if len(pendingMaps) != 2 {
		t.Fatalf("pendingMaps = %d, want 2", len(pendingMaps))
	}
	if len(timingEvents) != 0 {
		t.Fatalf("untimed clear fired before in-flight p1 resolved: %+v", timingEvents)
	}
	// Resolve p3 first (out of order); nothing must emit until p1 resolves.
	pendingMaps[1].resolve.Invoke(js.Undefined())
	if len(timingEvents) != 0 {
		t.Fatalf("p3 emitted before p1 resolved: %+v", timingEvents)
	}
	// Resolve p1; all three must now flush in exact submission order.
	pendingMaps[0].resolve.Invoke(js.Undefined())
	if len(timingEvents) != 3 {
		t.Fatalf("pipelined timingEvents len = %d (%+v), want 3", len(timingEvents), timingEvents)
	}
	if len(timingEvents[0]) != 1 || timingEvents[0][0].Label != "p1" {
		t.Errorf("timingEvents[0] = %+v, want [p1]", timingEvents[0])
	}
	if len(timingEvents[1]) != 0 {
		t.Errorf("timingEvents[1] = %+v, want empty clear", timingEvents[1])
	}
	if len(timingEvents[2]) != 1 || timingEvents[2][0].Label != "p3" {
		t.Errorf("timingEvents[2] = %+v, want [p3]", timingEvents[2])
	}
}

// TestWebUntimedFrameClearsPassTimings runs on both WebGPU and WebGL 2 in the
// browser and verifies that an untimed frame clears PassTimings when the active
// browser adapter exposes timestamp queries.
func TestWebUntimedFrameClearsPassTimings(t *testing.T) {
	onEachGPUBackend(t, func(t *testing.T, backend webgl.BackendKind) {
		g := newTestGPU(t, backend)
		if !g.ready.Features.TimestampQueries {
			t.Skipf("%s adapter does not expose TimestampQueries", backend)
		}

		untimedPass := driver.GPUPass{ColorAttachments: []driver.GPUColorAttachment{{LoadOp: driver.GPULoadClear, StoreOp: driver.GPUStoreStore, ClearColor: driver.RGBA(0x112233, 1)}}}
		timedPass := untimedPass
		timedPass.TimingLabel = "web-timed"

		// Submit a timed frame and wait for its PassTimings event.
		g.submit(driver.GPUFrame{Passes: []driver.GPUPass{timedPass}, Present: true})
		ev1 := g.next(t, driver.GPUEventPassTimings)
		if len(ev1.PassTimings) != 1 || ev1.PassTimings[0].Label != "web-timed" {
			t.Fatalf("timed frame PassTimings = %+v, want [web-timed]", ev1.PassTimings)
		}

		// Submit an untimed frame and verify an empty PassTimings clear arrives.
		g.submit(driver.GPUFrame{Passes: []driver.GPUPass{untimedPass}, Present: true})
		ev2 := g.next(t, driver.GPUEventPassTimings)
		if len(ev2.PassTimings) != 0 {
			t.Fatalf("untimed frame PassTimings = %+v, want empty", ev2.PassTimings)
		}

		// Submit a second untimed frame with a readback sentinel and confirm no redundant empty timing event arrives before the readback completes.
		g.submit(driver.GPUFrame{
			Ops:     []driver.GPUResourceOp{{Kind: driver.GPUOpReadTexture, ReadbackID: 901, ReadbackSurface: true}},
			Passes:  []driver.GPUPass{untimedPass},
			Present: true,
		})
		for timeout := time.After(10 * time.Second); ; {
			select {
			case ev := <-g.events:
				if gpuFailed(ev) {
					t.Fatalf("GPU failed: %s", ev.Message)
				}
				if ev.Kind == driver.GPUEventPassTimings {
					t.Fatalf("unexpected redundant PassTimings on second untimed frame: %+v", ev.PassTimings)
				}
				if ev.Kind == driver.GPUEventReadback && ev.ReadbackID == 901 {
					return
				}
			case <-timeout:
				t.Fatal("timed out waiting for readback sentinel")
			}
		}
	})
}
