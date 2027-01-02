package watchos

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/engine"
)

type watchNotifyBindPlatform struct {
	core.ApproxTextEngine
	bound        atomic.Pointer[engine.Engine]
	pressService driver.Service[func(*engine.Engine)]

	mu      sync.Mutex
	pressFn func(driver.Event)
	binds   int
}

func (*watchNotifyBindPlatform) Mount(*driver.MountBatch)  {}
func (*watchNotifyBindPlatform) RequestFrame()             {}
func (*watchNotifyBindPlatform) SubmitGPU(driver.GPUFrame) {}

func (p *watchNotifyBindPlatform) BindEngine(e *engine.Engine) {
	p.bound.Store(e)
}

func (p *watchNotifyBindPlatform) EnableNotifications() {
	bindWatchNotificationPress(&p.pressService, &p.bound, p.setPress)
}

func (p *watchNotifyBindPlatform) setPress(fn func(driver.Event)) {
	p.mu.Lock()
	p.pressFn = fn
	p.binds++
	p.mu.Unlock()
}

func (p *watchNotifyBindPlatform) dispatchPress(id string) bool {
	p.mu.Lock()
	fn := p.pressFn
	p.mu.Unlock()
	if fn == nil {
		return false
	}
	fn(driver.Event{Kind: driver.EventNotificationPress, Text: id})
	return true
}

func TestWatchNotificationPressBindAndRestartRebind(t *testing.T) {
	var p watchNotifyBindPlatform

	// Initial start: core enables notifications during initial mount on the
	// engine goroutine while engine.Start returns on the caller goroutine.
	pressed1 := make(chan string, 1)
	e1 := engine.Start(&p, func(cx *core.Scope) core.Node {
		cx.OnNotificationPress(func(id string) {
			pressed1 <- id
		})
		return core.Text{Content: "first"}
	}, engine.Options{Size: driver.Size{Width: 184, Height: 224}})
	rebindWatchNotificationPress(&p.pressService, e1)
	e1.Sync()

	if !p.dispatchPress("launch-1") {
		e1.Close()
		t.Fatal("notification press handler was not registered on initial mount")
	}
	select {
	case got := <-pressed1:
		if got != "launch-1" {
			e1.Close()
			t.Fatalf("first engine press = %q, want launch-1", got)
		}
	case <-time.After(2 * time.Second):
		e1.Close()
		t.Fatal("timed out waiting for first engine notification press")
	}
	e1.Close()

	// Restart (as a test host does): notifications were already enabled in the
	// first run, so rebindWatchNotificationPress must bind the new engine even
	// before any notification call in the new app, and deliver presses to e2.
	pressed2 := make(chan string, 1)
	e2 := engine.Start(&p, func(cx *core.Scope) core.Node {
		cx.OnNotificationPress(func(id string) {
			pressed2 <- id
		})
		return core.Text{Content: "second"}
	}, engine.Options{Size: driver.Size{Width: 184, Height: 224}})
	rebindWatchNotificationPress(&p.pressService, e2)
	e2.Sync()

	if !p.dispatchPress("launch-2") {
		e2.Close()
		t.Fatal("notification press handler was not re-bound after restart")
	}
	select {
	case got := <-pressed2:
		if got != "launch-2" {
			e2.Close()
			t.Fatalf("restarted engine press = %q, want launch-2", got)
		}
	case <-time.After(2 * time.Second):
		e2.Close()
		t.Fatal("timed out waiting for restarted engine notification press")
	}
	e2.Close()

	// Restart into an app that never calls EnableNotifications still re-binds
	// to the new engine so presses do not target the closed engine.
	p.mu.Lock()
	bindsBefore := p.binds
	p.mu.Unlock()
	e3 := engine.Start(&p, func(*core.Scope) core.Node {
		return core.Text{Content: "third"}
	}, engine.Options{Size: driver.Size{Width: 184, Height: 224}})
	rebindWatchNotificationPress(&p.pressService, e3)
	e3.Sync()
	e3.Close()

	p.mu.Lock()
	bindsAfter := p.binds
	p.mu.Unlock()
	if bindsAfter <= bindsBefore {
		t.Fatalf("binds after restart = %d, want > %d", bindsAfter, bindsBefore)
	}
}

func TestWatchNotificationPressConcurrentEnableAndStartNeverMisses(t *testing.T) {
	for range 200 {
		var (
			pressService driver.Service[func(*engine.Engine)]
			bound        atomic.Pointer[engine.Engine]
			boundCount   atomic.Int32
			wg           sync.WaitGroup
		)
		e := new(engine.Engine)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			bound.Store(e)
			rebindWatchNotificationPress(&pressService, e)
		}()
		go func() {
			defer wg.Done()
			<-start
			bindWatchNotificationPress(&pressService, &bound, func(func(driver.Event)) {
				boundCount.Add(1)
			})
		}()
		close(start)
		wg.Wait()
		if boundCount.Load() == 0 {
			t.Fatal("concurrent BindEngine/start and EnableNotifications missed SetNotificationPress registration")
		}
	}
}

func TestWatchNotificationDispatch(t *testing.T) {
	var events []driver.Event
	var asked []bool
	var shown []driver.Notification
	var closed []string

	backend := watchNotificationBackend{
		permission: func(ask bool, answer func(int)) {
			asked = append(asked, ask)
			answer(driver.NotificationsGranted)
		},
		show: func(n driver.Notification, answer func(bool)) {
			shown = append(shown, n)
			answer(true)
		},
		close: func(id string) {
			closed = append(closed, id)
		},
	}
	dispatch := func(ev driver.Event) { events = append(events, ev) }

	dispatchWatchNotification(&driver.MountItem{Kind: driver.ItemNotificationPermission, Count: 1, On: true}, backend, dispatch)
	at := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	n := driver.Notification{ID: "stand", Title: "Stand up", At: at, Repeat: driver.NotificationDaily}
	dispatchWatchNotification(&driver.MountItem{Kind: driver.ItemShowNotification, Count: 2, Payload: &n}, backend, dispatch)
	dispatchWatchNotification(&driver.MountItem{Kind: driver.ItemCloseNotification, Value: "stand"}, backend, dispatch)
	dispatchWatchNotification(&driver.MountItem{Kind: driver.ItemCloseNotification}, backend, dispatch)

	if len(asked) != 1 || !asked[0] {
		t.Fatalf("asked = %+v", asked)
	}
	if len(shown) != 1 || shown[0].ID != "stand" || !shown[0].At.Equal(at) || shown[0].Repeat != driver.NotificationDaily {
		t.Fatalf("shown = %+v", shown)
	}
	if len(closed) != 2 || closed[0] != "stand" || closed[1] != "" {
		t.Fatalf("closed = %+v", closed)
	}
	if len(events) != 2 || events[0].Index != driver.NotificationsGranted || !events[1].Finished {
		t.Fatalf("events = %+v", events)
	}

	// Nil backend falls back to driver.NoNotification.
	events = nil
	dispatchWatchNotification(&driver.MountItem{Kind: driver.ItemNotificationPermission, Count: 3}, watchNotificationBackend{}, dispatch)
	dispatchWatchNotification(&driver.MountItem{Kind: driver.ItemShowNotification, Count: 4, Payload: &n}, watchNotificationBackend{}, dispatch)
	if len(events) != 2 || events[0].Index != driver.NotificationsUnavailable || events[1].Finished {
		t.Fatalf("nil backend events = %+v", events)
	}
}
