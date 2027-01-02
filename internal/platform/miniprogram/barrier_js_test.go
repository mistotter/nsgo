//go:build js && wasm && !nsgominigame

package miniprogram

import (
	"context"
	"errors"
	"syscall/js"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/engine"
)

var (
	_ engine.EngineBinder     = (*surface)(nil)
	_ engine.BarrierReporter  = (*surface)(nil)
	_ engine.SharedMounter    = (*surface)(nil)
	_ engine.SequencedMounter = (*surface)(nil)
)

// newBarrierBridge builds a stand-in JS bridge matching runtime.js's commit
// presentation queue: each submit(ops, seq) records the payload and sequence
// and lets the test explicitly settle setData callbacks (or trigger stop()).
func newBarrierBridge(t *testing.T) js.Value {
	t.Helper()
	return js.Global().Get("Function").New(`
		const b = {
			event: null,
			stop: null,
			submits: [],
			pending: [],
			measure(font, text) { return (text ? text.length : 0) * 8 },
			tick() {},
			submit(ops, seq) {
				b.submits.push({ ops, seq: Number(seq) || 0 })
				if (seq > 0) {
					b.pending.push(Number(seq))
				}
			},
			ackNext() {
				if (b.pending.length === 0) return 0
				const seq = b.pending.shift()
				if (b.event) b.event('presented', 0, seq)
				return seq
			},
			ackAll() {
				if (b.pending.length === 0) return 0
				const seq = b.pending[b.pending.length - 1]
				b.pending.length = 0
				if (b.event) b.event('presented', 0, seq)
				return seq
			},
			ackSeq(seq) {
				if (b.event) b.event('presented', 0, seq)
			},
		}
		return b
	`).Invoke()
}

func startBarrierSurface(t *testing.T, app engine.App) (*surface, js.Value) {
	t.Helper()
	bridge := newBarrierBridge(t)
	s := &surface{
		bridge:  bridge,
		api:     js.Global().Get("Object").New(),
		started: time.Now(),
	}
	s.ensureFiles()
	s.text = NewTextEngine(measurer{s.bridge})
	s.m = newMounter(s)
	s.m.clock = func() time.Duration { return time.Since(s.started) }
	s.bindStop()
	evFn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		s.event(args)
		return nil
	})
	bridge.Set("event", evFn)
	t.Cleanup(func() {
		s.stop()
		evFn.Release()
	})
	s.engine = engine.Start(s, app, engine.Options{
		Size: driver.Size{Width: 375, Height: 667},
	})
	t.Cleanup(s.engine.Close)
	return s, bridge
}

func TestMiniProgramWaitAppliedAndPresented(t *testing.T) {
	var scope *core.Scope
	var label *core.Signal[string]
	s, bridge := startBarrierSurface(t, func(cx *core.Scope) core.Node {
		scope = cx
		label = core.NewSignal(cx, "mp-initial")
		return core.Text{ContentFunc: label.Get}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. WaitApplied completes immediately (SharedMounter), while WaitPresented
	//    blocks until the JS render layer acknowledges the initial commit.
	if err := s.surfaceEngine().WaitApplied(ctx, 0); err != nil {
		t.Fatalf("initial WaitApplied = %v, want nil", err)
	}
	wait1 := make(chan error, 1)
	go func() { wait1 <- s.surfaceEngine().WaitPresented(ctx, 0) }()
	select {
	case err := <-wait1:
		t.Fatalf("initial WaitPresented returned before setData ack: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if seq := bridge.Call("ackNext").Int(); seq == 0 {
		t.Fatal("expected initial commit seq queued on bridge")
	}
	if err := <-wait1; err != nil {
		t.Fatalf("initial WaitPresented = %v, want nil", err)
	}

	// 2. Reactive state update queues a newer commit seq; stale acks do not
	//    unblock WaitPresented, and acknowledging the newer seq unblocks it.
	scope.Post(func() { label.Set("mp-updated") })
	if err := s.surfaceEngine().WaitApplied(ctx, 0); err != nil {
		t.Fatalf("post-update WaitApplied = %v, want nil", err)
	}
	seq2 := s.surfaceEngine().CommitSeq()
	if seq2 < 2 {
		t.Fatalf("CommitSeq = %d, want >= 2", seq2)
	}
	wait2 := make(chan error, 1)
	go func() { wait2 <- s.surfaceEngine().WaitPresented(ctx, 0) }()
	bridge.Call("ackSeq", seq2-1)
	select {
	case err := <-wait2:
		t.Fatalf("WaitPresented unblocked on stale seq %d (need %d): %v", seq2-1, seq2, err)
	case <-time.After(30 * time.Millisecond):
	}
	bridge.Call("ackAll")
	if err := <-wait2; err != nil {
		t.Fatalf("post-update WaitPresented = %v, want nil", err)
	}

	// 3. No-op commit (empty batch with no visual ops) still forwards its seq
	//    to bridge.submit("[]", seq) and resolves once acknowledged.
	beforeSubmits := bridge.Get("submits").Length()
	s.MountCommit(seq2+1, &driver.MountBatch{})
	afterSubmits := bridge.Get("submits").Length()
	if afterSubmits != beforeSubmits+1 {
		t.Fatalf("no-op MountCommit submits = %d, want %d", afterSubmits, beforeSubmits+1)
	}
	last := bridge.Get("submits").Index(afterSubmits - 1)
	if gotOps := last.Get("ops").String(); gotOps != "[]" {
		t.Fatalf("no-op submit ops = %q, want []", gotOps)
	}
	if gotSeq := uint64(last.Get("seq").Float()); gotSeq != seq2+1 {
		t.Fatalf("no-op submit seq = %d, want %d", gotSeq, seq2+1)
	}
}

func TestMiniProgramWaitPresentedCancelAndShutdown(t *testing.T) {
	var scope *core.Scope
	var label *core.Signal[string]
	s, bridge := startBarrierSurface(t, func(cx *core.Scope) core.Node {
		scope = cx
		label = core.NewSignal(cx, "start")
		return core.Text{ContentFunc: label.Get}
	})

	// 1. Context cancellation unblocks WaitPresented promptly.
	cancelCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if err := s.surfaceEngine().WaitPresented(cancelCtx, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled WaitPresented = %v, want DeadlineExceeded", err)
	}

	// Acknowledge initial commit, then queue an unacknowledged update.
	bridge.Call("ackAll")
	scope.Post(func() { label.Set("pending-shutdown") })
	if err := s.surfaceEngine().WaitApplied(context.Background(), 0); err != nil {
		t.Fatalf("WaitApplied = %v, want nil", err)
	}

	// 2. Runtime shutdown via bridge.stop() closes the engine and unblocks
	//    WaitPresented cleanly with ErrEngineStopped instead of hanging.
	waitDone := make(chan error, 1)
	go func() { waitDone <- s.surfaceEngine().WaitPresented(context.Background(), 0) }()
	select {
	case err := <-waitDone:
		t.Fatalf("WaitPresented returned before stop: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	bridge.Call("stop")
	select {
	case err := <-waitDone:
		if !errors.Is(err, engine.ErrEngineStopped) {
			t.Fatalf("WaitPresented after stop = %v, want ErrEngineStopped", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WaitPresented hung after runtime stop()")
	}
}
