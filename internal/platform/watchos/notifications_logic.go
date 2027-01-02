package watchos

import (
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/engine"
)

type watchNotificationBackend struct {
	permission func(ask bool, answer func(int))
	show       func(n driver.Notification, answer func(bool))
	close      func(id string)
}

// bindWatchNotificationPress registers a re-binder for subsequent engine
// restarts and binds the currently bound engine to setPress. Enabling the
// re-binder before loading bound guarantees that neither initial mount nor a
// concurrent restart can miss notification press registration.
func bindWatchNotificationPress(
	pressService *driver.Service[func(*engine.Engine)],
	bound *atomic.Pointer[engine.Engine],
	setPress func(func(driver.Event)),
) {
	pressService.Enable(func(e *engine.Engine) {
		if e != nil {
			setPress(e.Dispatch)
		}
	})
	if bound != nil {
		if e := bound.Load(); e != nil {
			setPress(e.Dispatch)
		}
	}
}

// rebindWatchNotificationPress re-binds e on restart when notifications were
// already enabled in pressService.
func rebindWatchNotificationPress(
	pressService *driver.Service[func(*engine.Engine)],
	e *engine.Engine,
) {
	if bind, ok := pressService.Get(); ok {
		bind(e)
	}
}

// dispatchWatchNotification routes notification commands on watchOS to Apple's UNUserNotificationCenter (which supports immediate and scheduled once, daily and weekly local notifications). Badge items remain no-ops because watchOS app icons have no badge.
func dispatchWatchNotification(it *driver.MountItem, b watchNotificationBackend, dispatch func(driver.Event)) {
	id := it.Count
	switch it.Kind {
	case driver.ItemNotificationPermission:
		if b.permission == nil {
			dispatch(driver.NoNotification(it))
			return
		}
		b.permission(it.On, func(p int) {
			dispatch(driver.Event{Kind: driver.EventNotification, Count: id, Index: p})
		})
	case driver.ItemShowNotification:
		if b.show == nil || it.Notification() == nil {
			dispatch(driver.NoNotification(it))
			return
		}
		b.show(*it.Notification(), func(shown bool) {
			dispatch(driver.Event{Kind: driver.EventNotification, Count: id, Finished: shown})
		})
	case driver.ItemCloseNotification:
		if b.close != nil {
			b.close(it.Value)
		}
	}
}
