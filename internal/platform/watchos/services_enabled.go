//go:build ios

package watchos

import (
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/engine"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

// imageView is what a view showing an image holds, an *apple.ImageView, which
// only EnableImages makes: a view's image is an interface, so an app that shows
// no Image links none of its loading and decoding.
type imageView interface {
	Configure(*driver.ImageConfig)
	Layout(apple.CGSize)
	Start(ratio float64)
	Draw(ctx uintptr)
	Close()
}

// The services an app asks for, which their enablers store as core first sends
// their items (driver.Service).
var (
	watchCacheDir string

	images              driver.Service[func(*surface, *view) imageView]
	imageSizes          driver.Service[func(*surface, *driver.MountItem)]
	canvasImageKeeps    driver.Service[func(*surface, string)]
	canvasImageReleases driver.Service[func(*surface, string)]
	canvasImageClear    driver.Service[func(*surface)]
	canvasImageLimit    driver.Service[func(int64)]
	renderDrawings      driver.Service[func(*surface, uint32, *driver.RenderDrawingRequest)]
	releaseOffscreens   driver.Service[func(uint64)]
	alerts              driver.Service[func(*surface, *driver.AlertConfig)]
	alertAnswers        driver.Service[func(*surface, uint32, int32, string, bool)]
	diskSpaces          driver.Service[func(*surface, *driver.MountItem)]
	sensorRuns          driver.Service[func(*surface, *driver.MountItem)]
	speaks              driver.Service[func(*surface, *driver.MountItem)]
	authSessionRuns     driver.Service[func(*surface, *driver.MountItem)]
	authSessionFinish   driver.Service[func(*surface, uint32, uint8, string)]
	permissions         driver.Service[func(*surface, *driver.MountItem)]
	permissionFinish    driver.Service[func(*surface, uint32, uint8)]
	notifications       driver.Service[func(*surface, *driver.MountItem)]
	notificationPresses driver.Service[func(*engine.Engine)]
	bgTimeHold          driver.Service[func(*surface, uint32, string)]
	bgTimeRelease       driver.Service[func(*surface, uint32)]
	bgTimeReleaseAll    driver.Service[func(*surface)]
	bgTimeClose         driver.Service[func(*surface)]
)

// EnableImages implements driver.ImageEnabler.
func (*surface) EnableImages() {
	apple.EnableHTTP(watchCacheDir)
	images.Enable(func(s *surface, v *view) imageView {
		n := v.watchNode
		iv := apple.NewDrawnImage(func() {
			if !n.deleted || n.retired {
				s.touchedNode(n)
				s.redraw[n] = true
				s.flushSoon()
			}
		})
		iv.Dispatch = func(e driver.Event) { v.report(e) }
		return iv
	})
}

// EnableImageSizes implements driver.ImageSizeEnabler.
func (*surface) EnableImageSizes() {
	apple.EnableHTTP(watchCacheDir)
	imageSizes.Enable(func(s *surface, it *driver.MountItem) { apple.ImageInfo(it, s.engine.Dispatch) })
}

// EnableCanvasImages implements driver.CanvasImageEnabler.
func (*surface) EnableCanvasImages() {
	apple.EnableHTTP(watchCacheDir)
	apple.EnableCanvasImages()
	canvasImageKeeps.Enable(func(s *surface, key string) { apple.KeepCanvasImage(s, key) })
	canvasImageReleases.Enable(func(s *surface, key string) { apple.ReleaseCanvasImage(s, key) })
	canvasImageClear.Enable(func(s *surface) { apple.ReleaseCanvasImages(s) })
	canvasImageLimit.Enable(apple.SetImageCacheLimit)
}

// EnableCanvasVertices implements driver.CanvasVerticesEnabler.
func (*surface) EnableCanvasVertices() { apple.EnableCanvasVertices() }

// EnableRenderDrawing implements driver.RenderDrawingEnabler.
func (*surface) EnableRenderDrawing() {
	apple.EnableHTTP(watchCacheDir)
	renderDrawings.Enable(func(s *surface, count uint32, req *driver.RenderDrawingRequest) {
		apple.RenderDrawingAsync(req, count, s.engine.Dispatch)
	})
}

// EnableOffscreen implements driver.OffscreenEnabler.
func (*surface) EnableOffscreen() { releaseOffscreens.Enable(apple.ReleaseOffscreen) }

// EnableAlerts implements driver.AlertEnabler.
func (*surface) EnableAlerts() {
	alerts.Enable((*surface).alert)
	alertAnswers.Enable(func(s *surface, id uint32, index int32, text string, finished bool) {
		s.alerts.answer(id, index, text, finished, s.engine.Dispatch)
	})
}

// EnableDiskSpace implements driver.DiskSpaceEnabler.
func (*surface) EnableDiskSpace() {
	diskSpaces.Enable(func(s *surface, it *driver.MountItem) {
		go apple.DiskSpace(it.Value, it.Count, false, s.engine.Dispatch)
	})
}

// EnableSensors implements driver.SensorEnabler.
func (*surface) EnableSensors() {
	sensorRuns.Enable(func(s *surface, it *driver.MountItem) {
		s.sensors.Handle(it, s.engine.Dispatch, true, true)
	})
}

// EnableSpeak implements driver.SpeakEnabler.
func (*surface) EnableSpeak() {
	speaks.Enable(func(s *surface, it *driver.MountItem) {
		dispatchWatchSpeak(it, apple.HandleSpeak, s.engine.Dispatch)
	})
}

// EnableAuthSessions implements driver.AuthSessionEnabler.
func (*surface) EnableAuthSessions() {
	authSessionRuns.Enable(func(s *surface, it *driver.MountItem) {
		if it.Auth() != nil {
			s.auths.handle(it.Count, *it.Auth(), &s.w, s.engine.Dispatch)
		}
	})
	authSessionFinish.Enable(func(s *surface, id uint32, outcome uint8, value string) {
		s.auths.finished(id, outcome, value, s.engine.Dispatch)
	})
}

// EnablePermissions implements driver.PermissionEnabler.
func (*surface) EnablePermissions() {
	permissions.Enable(func(s *surface, it *driver.MountItem) {
		if it.Permission() != nil {
			s.perms.handle(it.Count, *it.Permission(), &s.w, apple.NotificationPermission, s.engine.Dispatch)
		}
	})
	permissionFinish.Enable(func(s *surface, id uint32, status uint8) {
		s.perms.finished(id, status, s.engine.Dispatch)
	})
}

// EnableNotifications implements driver.NotificationEnabler.
func (s *surface) EnableNotifications() {
	apple.EnableHTTP(watchCacheDir)
	var bound *atomic.Pointer[engine.Engine]
	if s != nil {
		bound = &s.boundEngine
	}
	bindWatchNotificationPress(&notificationPresses, bound, apple.SetNotificationPress)
	notifications.Enable((*surface).notify)
}

// EnableBackgroundTime implements driver.BackgroundTimeEnabler.
func (*surface) EnableBackgroundTime() {
	bgTimeHold.Enable((*surface).holdBackgroundTime)
	bgTimeRelease.Enable((*surface).releaseBackgroundTime)
	bgTimeReleaseAll.Enable(func(s *surface) { s.backgroundTime.releaseAll() })
	bgTimeClose.Enable(func(s *surface) { s.backgroundTime.close() })
}
