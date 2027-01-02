//go:build ios

package watchos

import (
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/engine"
)

// Compile-time checks live in tests rather than package code so production
// builds do not keep enabler itabs and methods reachable when unused.
var (
	_ engine.EngineBinder          = (*surface)(nil)
	_ driver.CanvasEnabler         = (*surface)(nil)
	_ driver.ImageEnabler          = (*surface)(nil)
	_ driver.ImageSizeEnabler      = (*surface)(nil)
	_ driver.CanvasImageEnabler    = (*surface)(nil)
	_ driver.CanvasVerticesEnabler = (*surface)(nil)
	_ driver.RenderDrawingEnabler  = (*surface)(nil)
	_ driver.OffscreenEnabler      = (*surface)(nil)
	_ driver.AlertEnabler          = (*surface)(nil)
	_ driver.DiskSpaceEnabler      = (*surface)(nil)
	_ driver.SensorEnabler         = (*surface)(nil)
	_ driver.SpeakEnabler          = (*surface)(nil)
	_ driver.AuthSessionEnabler    = (*surface)(nil)
	_ driver.PermissionEnabler     = (*surface)(nil)
	_ driver.NotificationEnabler   = (*surface)(nil)
	_ driver.BackgroundTimeEnabler = (*surface)(nil)
)

func TestSurfaceBindEngine(t *testing.T) {
	var sf surface
	e1 := new(engine.Engine)
	e2 := new(engine.Engine)
	sf.BindEngine(e1)
	if got := sf.boundEngine.Load(); got != e1 {
		t.Fatalf("boundEngine = %p, want %p", got, e1)
	}
	sf.BindEngine(e2)
	if got := sf.boundEngine.Load(); got != e2 {
		t.Fatalf("boundEngine after rebind = %p, want %p", got, e2)
	}
}
