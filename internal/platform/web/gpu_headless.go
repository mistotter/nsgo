//go:build js && wasm

package web

import (
	"errors"
	"fmt"
	"sync"
	"syscall/js"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/webgl"
)

const (
	webHeadlessInitTimeout   = 10 * time.Second
	webHeadlessWaitTimeout   = 30 * time.Second
	webHeadlessTimingTimeout = 1 * time.Second
)

// init gives gpu.HardwareRenderer and gpu.NewComputeRenderer the browser's GPU device. Only a renderer calls headlessHost's methods, so a program without one links none of it.
func init() { driver.GPUHeadlessHost = headlessHost{} }

type headlessHost struct{}

var (
	_ driver.GPUHeadlessMaker        = headlessHost{}
	_ driver.GPUHeadlessComputeMaker = headlessHost{}
)

func (headlessHost) NewGPUHeadless(cfg driver.GPUViewConfig, width, height int, software bool, emit func(*driver.GPUEvent)) (driver.GPUHeadless, error) {
	return newGPUHeadless(cfg, width, height, software, false, emit)
}

func (headlessHost) NewGPUHeadlessCompute(cfg driver.GPUViewConfig, software bool, emit func(*driver.GPUEvent)) (driver.GPUHeadless, error) {
	return newGPUHeadless(cfg, 1, 1, software, true, emit)
}

// headlessGPU hosts an offscreen WebGPU device (with an internal RGBA8 texture surface and no canvas) or an offscreen WebGL 2 context (on an OffscreenCanvas or detached <canvas>) for gpu.HardwareRenderer and gpu.NewComputeRenderer.
type headlessGPU struct {
	g      *gpuView
	ready  *driver.GPUEvent
	emit   func(*driver.GPUEvent)
	webgpu *webgpuBackend
	webgl  *webgl2Backend
	gl     js.Value

	mu           sync.Mutex
	pendingReads int
	pendingSrcs  int
	lost         bool
	closed       bool
	notify       chan struct{}
}

var _ driver.GPUHeadless = (*headlessGPU)(nil)

func newGPUHeadless(cfg driver.GPUViewConfig, width, height int, software, computeOnly bool, emit func(*driver.GPUEvent)) (*headlessGPU, error) {
	width = max(width, 1)
	height = max(height, 1)

	if computeOnly {
		if forceWebGL2Enabled() {
			return nil, errors.New("WebGPU is disabled; WebGL 2 runs no compute passes")
		}
		return newWebGPUHeadless(cfg, width, height, software, emit)
	}

	var webgpuErr error
	if !forceWebGL2Enabled() && hasNavigatorGPU() {
		h, err := newWebGPUHeadless(cfg, width, height, software, emit)
		if err == nil {
			return h, nil
		}
		webgpuErr = err
	}

	h, err := newWebGL2Headless(cfg, width, height, software, emit)
	if err == nil {
		return h, nil
	}
	if webgpuErr != nil {
		return nil, fmt.Errorf("WebGPU: %v; WebGL 2: %w", webgpuErr, err)
	}
	return nil, err
}

func newWebGPUHeadless(cfg driver.GPUViewConfig, width, height int, software bool, emit func(*driver.GPUEvent)) (*headlessGPU, error) {
	nav := js.Global().Get("navigator")
	if !nav.Truthy() {
		return nil, errors.New("navigator is unavailable")
	}
	navGPU := nav.Get("gpu")
	if !navGPU.Truthy() {
		return nil, errors.New("navigator.gpu is unavailable")
	}

	adapter, adapterInfo, err := requestWebGPUAdapter(navGPU, software)
	if err != nil {
		return nil, err
	}
	device, err := requestWebGPUDevice(adapter)
	if err != nil {
		return nil, err
	}

	ctrl := webgl.NewController(0)
	ctrl.Configure(cfg)
	ctrl.Resize(driver.Points(width), driver.Points(height), 1)
	ctrl.BeginInit()

	g := &gpuView{
		headless:     true,
		ctrl:         ctrl,
		pendingFuncs: map[*js.Func]struct{}{},
	}
	h := &headlessGPU{
		g:      g,
		emit:   emit,
		notify: make(chan struct{}, 1),
	}
	g.onEvent = h.onEvent

	b := g.finishWebGPUInit(navGPU, adapter, device, js.Undefined(), adapterInfo)
	b.onAsyncDone = h.signal
	h.webgpu = b

	if h.ready == nil {
		h.Release()
		return nil, errors.New("WebGPU device did not become ready")
	}
	return h, nil
}

func requestWebGPUAdapter(navGPU js.Value, software bool) (js.Value, driver.GPUAdapterInfo, error) {
	if software {
		if p, ok := tryCall(navGPU, "requestAdapter", map[string]any{"forceFallbackAdapter": true}); ok {
			if a, err := awaitPromise(p, webHeadlessInitTimeout); err == nil && a.Truthy() {
				info := readWebGPUAdapterInfo(a)
				info.Software = true
				return a, info, nil
			}
		}
		p, ok := tryCall(navGPU, "requestAdapter")
		if !ok {
			return js.Undefined(), driver.GPUAdapterInfo{}, errors.New("navigator.gpu.requestAdapter failed")
		}
		a, err := awaitPromise(p, webHeadlessInitTimeout)
		if err != nil {
			return js.Undefined(), driver.GPUAdapterInfo{}, err
		}
		if !a.Truthy() {
			return js.Undefined(), driver.GPUAdapterInfo{}, errors.New("navigator.gpu.requestAdapter returned null")
		}
		info := readWebGPUAdapterInfo(a)
		if !info.Software {
			return js.Undefined(), driver.GPUAdapterInfo{}, fmt.Errorf("WebGPU offers no software adapter beside %s", adapterLabel(info))
		}
		return a, info, nil
	}

	p, ok := tryCall(navGPU, "requestAdapter")
	if !ok {
		return js.Undefined(), driver.GPUAdapterInfo{}, errors.New("navigator.gpu.requestAdapter failed")
	}
	a, err := awaitPromise(p, webHeadlessInitTimeout)
	if err != nil {
		return js.Undefined(), driver.GPUAdapterInfo{}, err
	}
	if !a.Truthy() {
		return js.Undefined(), driver.GPUAdapterInfo{}, errors.New("navigator.gpu.requestAdapter returned null")
	}
	info := readWebGPUAdapterInfo(a)
	if info.Software {
		return js.Undefined(), driver.GPUAdapterInfo{}, fmt.Errorf("WebGPU adapter %s is a software fallback", adapterLabel(info))
	}
	return a, info, nil
}

func requestWebGPUDevice(adapter js.Value) (js.Value, error) {
	baseFeatures := webgpuOptionalFeatures(adapter)
	tryRequest := func(withTimestamps bool) (js.Value, error) {
		reqFeatures := append([]any(nil), baseFeatures...)
		if withTimestamps {
			reqFeatures = append(reqFeatures, "timestamp-query")
		}
		var (
			p  js.Value
			ok bool
		)
		if len(reqFeatures) > 0 {
			p, ok = tryCall(adapter, "requestDevice", map[string]any{"requiredFeatures": reqFeatures})
		} else {
			p, ok = tryCall(adapter, "requestDevice")
		}
		if !ok {
			return js.Undefined(), errors.New("GPUAdapter.requestDevice failed")
		}
		dev, err := awaitPromise(p, webHeadlessInitTimeout)
		if err != nil {
			return js.Undefined(), err
		}
		if !dev.Truthy() {
			return js.Undefined(), errors.New("GPUAdapter.requestDevice returned null")
		}
		return dev, nil
	}
	if webgpuHasFeature(adapter, "timestamp-query") {
		if dev, err := tryRequest(true); err == nil {
			return dev, nil
		}
	}
	return tryRequest(false)
}

func newWebGL2Headless(cfg driver.GPUViewConfig, width, height int, software bool, emit func(*driver.GPUEvent)) (*headlessGPU, error) {
	attrs := webgl.ContextAttributes(cfg)
	if !software {
		attrs["failIfMajorPerformanceCaveat"] = true
	}
	canvas, gl, err := createOffscreenWebGL2(width, height, attrs)
	if err != nil {
		return nil, err
	}

	ctrl := webgl.NewController(0)
	ctrl.Configure(cfg)
	ctrl.Resize(driver.Points(width), driver.Points(height), 1)
	ctrl.BeginInit()

	g := &gpuView{
		headless:     true,
		canvas:       canvas,
		ctrl:         ctrl,
		pendingFuncs: map[*js.Func]struct{}{},
	}
	b := &webgl2Backend{
		Backend: webgl.New(gl, ctrl, g.emitEvent, webgl.Options{ResolveAssetURL: resourceURL}),
		gl:      gl,
	}
	ready := b.MarkReady()
	if ready == nil {
		b.destroy()
		releaseOffscreenCanvas(canvas)
		return nil, errors.New("WebGL 2 context did not become ready")
	}
	if ready.Adapter.Software && !software {
		b.destroy()
		releaseOffscreenCanvas(canvas)
		return nil, fmt.Errorf("WebGL 2 renderer %s is a software rasterizer", adapterLabel(ready.Adapter))
	}
	if !ready.Adapter.Software && software {
		b.destroy()
		releaseOffscreenCanvas(canvas)
		return nil, fmt.Errorf("WebGL 2 offers no software rasterizer beside %s", adapterLabel(ready.Adapter))
	}

	h := &headlessGPU{
		g:      g,
		ready:  ready,
		emit:   emit,
		webgl:  b,
		gl:     gl,
		notify: make(chan struct{}, 1),
	}
	g.backend = b
	g.onEvent = h.onEvent

	b.canvasListeners.on(canvas, "webglcontextlost", func(js.Value) {
		if g.ctrl.State == webgl.StateDestroyed {
			return
		}
		b.pollFences()
		g.finishAllFrames()
		if ev := b.ContextLost(); ev != nil {
			g.emitEvent(ev)
		}
	})
	return h, nil
}

func createOffscreenWebGL2(width, height int, attrs map[string]any) (canvas, gl js.Value, err error) {
	g := js.Global()
	if ctor := g.Get("OffscreenCanvas"); ctor.Type() == js.TypeFunction {
		if c, ok := tryNew(ctor, width, height); ok && c.Truthy() {
			if ctx, ok := tryCall(c, "getContext", "webgl2", attrs); ok && ctx.Truthy() {
				return c, ctx, nil
			}
			releaseOffscreenCanvas(c)
		}
	}
	doc := g.Get("document")
	if !doc.Truthy() {
		return js.Undefined(), js.Undefined(), errors.New("WebGL 2 is unavailable without OffscreenCanvas or document")
	}
	c, ok := tryCall(doc, "createElement", "canvas")
	if !ok || !c.Truthy() {
		return js.Undefined(), js.Undefined(), errors.New("document.createElement(\"canvas\") returned null")
	}
	c.Set("width", width)
	c.Set("height", height)
	ctx, ok := tryCall(c, "getContext", "webgl2", attrs)
	if !ok || !ctx.Truthy() {
		releaseOffscreenCanvas(c)
		return js.Undefined(), js.Undefined(), errors.New("WebGL 2 context creation returned null")
	}
	return c, ctx, nil
}

func releaseOffscreenCanvas(canvas js.Value) {
	if !canvas.Truthy() {
		return
	}
	defer func() { _ = recover() }()
	canvas.Set("width", 0)
	canvas.Set("height", 0)
}

func tryNew(ctor js.Value, args ...any) (v js.Value, ok bool) {
	defer func() {
		if recover() != nil {
			v = js.Undefined()
			ok = false
		}
	}()
	return ctor.New(args...), true
}

type promiseResult struct {
	val js.Value
	err error
}

// awaitPromise waits for a JS Promise to settle, releasing both js.Func handlers upon settlement even if timeout elapses first.
func awaitPromise(p js.Value, timeout time.Duration) (js.Value, error) {
	if !p.Truthy() || p.Get("then").Type() != js.TypeFunction {
		return js.Undefined(), errors.New("invalid promise")
	}
	done := make(chan promiseResult, 1)
	var (
		once         sync.Once
		resFn, rejFn js.Func
	)
	release := func() {
		once.Do(func() {
			resFn.Release()
			rejFn.Release()
		})
	}
	resFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		release()
		var v js.Value
		if len(args) > 0 {
			v = args[0]
		}
		select {
		case done <- promiseResult{val: v}:
		default:
		}
		return nil
	})
	rejFn = js.FuncOf(func(_ js.Value, args []js.Value) any {
		release()
		var v js.Value
		if len(args) > 0 {
			v = args[0]
		}
		select {
		case done <- promiseResult{err: errors.New(jsErrorMessage(v))}:
		default:
		}
		return nil
	})
	if err := attachThen(p, resFn, rejFn); err != nil {
		release()
		return js.Undefined(), err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.val, r.err
	case <-timer.C:
		return js.Undefined(), errors.New("timed out waiting for GPU promise")
	}
}

func attachThen(p js.Value, resFn, rejFn js.Func) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("promise.then failed: %v", r)
		}
	}()
	p.Call("then", resFn, rejFn)
	return nil
}

func adapterLabel(info driver.GPUAdapterInfo) string {
	if info.Description != "" {
		return info.Description
	}
	if info.Architecture != "" {
		return info.Architecture
	}
	if info.Vendor != "" {
		return info.Vendor
	}
	return "unknown adapter"
}

func (h *headlessGPU) signal() {
	select {
	case h.notify <- struct{}{}:
	default:
	}
}

func (h *headlessGPU) onEvent(ev *driver.GPUEvent) {
	if ev == nil {
		return
	}
	h.mu.Lock()
	if h.ready == nil && ev.Kind == driver.GPUEventDeviceReady {
		h.ready = ev
		h.mu.Unlock()
		return
	}
	switch ev.Kind {
	case driver.GPUEventReadback:
		if h.pendingReads > 0 {
			h.pendingReads--
		}
	case driver.GPUEventTextureSource:
		if h.pendingSrcs > 0 {
			h.pendingSrcs--
		}
	case driver.GPUEventDeviceLost:
		h.lost = true
		h.pendingReads = 0
		h.pendingSrcs = 0
	}
	emit := h.emit
	h.mu.Unlock()
	if emit != nil {
		emit(ev)
	}
	h.signal()
}

// Ready returns the device's GPUEventDeviceReady.
func (h *headlessGPU) Ready() *driver.GPUEvent { return h.ready }

// Submit executes frame on the offscreen WebGPU or WebGL 2 backend.
func (h *headlessGPU) Submit(frame driver.GPUFrame) {
	h.mu.Lock()
	if h.closed || h.lost || h.g == nil || h.g.backend == nil || h.g.ctrl.State != webgl.StateReady ||
		(frame.Generation != 0 && frame.Generation != h.g.ctrl.Generation) {
		h.mu.Unlock()
		if frame.OnComplete != nil {
			frame.OnComplete()
		}
		return
	}
	isWebGPU := h.webgpu != nil
	for _, op := range frame.Ops {
		switch op.Kind {
		case driver.GPUOpReadTexture:
			h.pendingReads++
		case driver.GPUOpReadBuffer:
			if isWebGPU {
				h.pendingReads++
			}
		case driver.GPUOpCreateTextureFromSource:
			if op.TextureSource != nil && op.TextureSource.RequestID != 0 {
				h.pendingSrcs++
			}
		}
	}
	h.mu.Unlock()
	h.g.submit(frame)
}

func (h *headlessGPU) hasPendingAsync() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.lost {
		return false
	}
	if h.pendingReads > 0 || h.pendingSrcs > 0 {
		return true
	}
	return h.webgpu != nil && h.webgpu.pendingTimestamps > 0
}

// Wait blocks until the GPU has finished every frame submitted before it and all readbacks, texture-source decodes, and timestamp queries have settled.
func (h *headlessGPU) Wait() {
	h.mu.Lock()
	if h.closed || h.lost || h.g == nil || h.g.backend == nil {
		h.mu.Unlock()
		return
	}
	wb := h.webgpu
	gl2 := h.webgl
	gl := h.gl
	h.mu.Unlock()

	if wb != nil {
		gpuDone := make(chan struct{})
		var once sync.Once
		wb.whenDone(func() { once.Do(func() { close(gpuDone) }) })
		deadline := time.NewTimer(webHeadlessWaitTimeout)
		defer deadline.Stop()
	waitGPU:
		for {
			select {
			case <-gpuDone:
				break waitGPU
			case <-h.notify:
				h.mu.Lock()
				done := h.closed || h.lost
				h.mu.Unlock()
				if done {
					return
				}
			case <-deadline.C:
				return
			}
		}
		for h.hasPendingAsync() {
			select {
			case <-h.notify:
			case <-deadline.C:
				return
			}
		}
		return
	}

	if gl2 != nil {
		if gl.Truthy() && !gl.Call("isContextLost").Bool() {
			gl.Call("finish")
		}
		gl2.flushFences()
		h.g.finishAllFrames()

		// Wait for any in-flight async texture-source decodes.
		if h.hasPendingAsync() {
			deadline := time.NewTimer(webHeadlessWaitTimeout)
			defer deadline.Stop()
			for h.hasPendingAsync() {
				select {
				case <-h.notify:
				case <-deadline.C:
					return
				}
			}
		}

		// WebGL 2 timer queries only become available on a subsequent event-loop turn.
		if gl2.PollTimings() {
			deadline := time.NewTimer(webHeadlessTimingTimeout)
			defer deadline.Stop()
			ticker := time.NewTicker(16 * time.Millisecond)
			defer ticker.Stop()
			for gl2.PollTimings() {
				h.mu.Lock()
				done := h.closed || h.lost
				h.mu.Unlock()
				if done {
					return
				}
				select {
				case <-h.notify:
				case <-ticker.C:
				case <-deadline.C:
					return
				}
			}
		}
	}
}

// Release destroys the offscreen WebGPU device or WebGL 2 context, releases its canvas and all js.Func handlers.
func (h *headlessGPU) Release() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.pendingReads = 0
	h.pendingSrcs = 0
	g := h.g
	var lostSettled <-chan struct{}
	if h.webgpu != nil {
		lostSettled = h.webgpu.lostSettled
	}
	h.webgpu = nil
	h.webgl = nil
	h.gl = js.Undefined()
	h.mu.Unlock()

	h.signal()
	if g != nil {
		canvas := g.canvas
		g.release()
		g.canvas = js.Undefined()
		releaseOffscreenCanvas(canvas)
	}
	if lostSettled != nil {
		// device.destroy() resolves device.lost on the next microtask; waiting lets its promiseThen js.Funcs settle and release cleanly before the caller or Wasm runtime exits.
		timer := time.NewTimer(time.Second)
		select {
		case <-lostSettled:
		case <-timer.C:
		}
		timer.Stop()
	}
}
