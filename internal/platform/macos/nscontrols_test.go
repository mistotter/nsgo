//go:build darwin && !ios

package macos

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/engine"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

func makeControlSurface(t *testing.T) (*surface, chan driver.Event, func()) {
	t.Helper()
	// An earlier test may have ended the app, or have left that queued for the main thread, and no menu opens once it ended.
	drained := false
	apple.OnMain(func() { drained = true })
	if !panelTestPump(func() bool { return drained }, 5*time.Second) {
		t.Fatal("the main thread's queue did not drain")
	}
	wasFinished := finished
	finished = false
	events := make(chan driver.Event, 32)
	s := &surface{
		native: objc.ID(classView).Send(selNew),
		views:  make([]*view, 16),
	}
	s.EnableNative()
	s.engine = engine.Start(actionEngine{}, func(*core.Scope) core.Node { return core.View{} }, engine.Options{
		Event: func(_ uint32, e driver.Event) { events <- e },
	})
	cleanup := func() {
		s.closePopup()
		for _, v := range s.views {
			if v == nil {
				continue
			}
			if v.component != nil {
				v.component.Close()
				v.component = nil
			}
			if v.native != 0 {
				v.native.Send(sel("removeFromSuperview"))
				delete(views, v.native)
				v.native.Send(selRelease)
			}
		}
		s.engine.Close()
		if s.menuTarget != 0 {
			delete(menuTargets, s.menuTarget)
			s.menuTarget.Send(selRelease)
		}
		s.native.Send(selRelease)
		finished = wasFinished
	}
	return s, events, cleanup
}

func addNativeView(s *surface, id driver.NodeID, frame apple.CGRect) *view {
	v := &view{id: id, kind: driver.KindNative, surface: s, native: objc.ID(classView).Send(selNew)}
	v.native.Send(selSetFrame, frame)
	s.native.Send(selAddSubview, v.native)
	s.views[id] = v
	views[v.native] = v
	return v
}

func drainEvents(ch chan driver.Event) []driver.Event {
	var out []driver.Event
	for {
		select {
		case e := <-ch:
			out = append(out, e)
		default:
			return out
		}
	}
}

// TestSystemButtonNative verifies NSButton and NSPopUpButton creation, glass bezel on macOS 26+,
// variants, SF Symbol / SVG icon fallback, sizing, busy/disabled states, menus, and accessibility.
func TestSystemButtonNative(t *testing.T) {
	onMain(func() {
		loadAppKit()
		pool := objc.ID(apple.Class("NSAutoreleasePool")).Send(selNew)
		defer pool.Send(sel("drain"))

		s, events, cleanup := makeControlSurface(t)
		defer cleanup()

		// 1. Standard NSButton (prominent -> glass -> plain).
		v := addNativeView(s, 1, apple.Rect(0, 0, 120, 32))
		v.setProps(&driver.ViewProps{Label: "Build", TestID: "btn-build"})
		accent := driver.RGB(0xd946ef)
		onAccent := driver.RGB(0xffffff)
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props: map[string]any{
				"title":     "Go",
				"variant":   "prominent",
				"tint":      accent,
				"onTint":    onAccent,
				"size":      "large",
				"semibold":  true,
				"disabled":  false,
				"busy":      false,
				"popUp":     false,
				"fontScale": 1.0,
			},
		})
		b, ok := v.component.(*nsButton)
		if !ok || b.isPopUp {
			t.Fatalf("expected non-popup nsButton, got %T (isPopUp=%v)", v.component, b != nil && b.isPopUp)
		}
		if got := apple.GoString(b.view.Send(sel("className"))); got != "NsgoSystemButton" {
			t.Fatalf("className = %q, want NsgoSystemButton", got)
		}
		wantBezel := nsBezelStylePush
		if hasGlassBezel() {
			wantBezel = nsBezelStyleGlass
		}
		if got := objc.Send[uint](b.view, sel("bezelStyle")); got != wantBezel {
			t.Errorf("bezelStyle = %d, want %d", got, wantBezel)
		}
		if !objc.Send[bool](b.view, sel("isBordered")) {
			t.Error("prominent button should be bordered")
		}
		if b.view.Send(sel("bezelColor")) == 0 {
			t.Error("prominent button missing bezelColor for theme accent")
		}
		if got := apple.GoString(b.view.Send(sel("title"))); got != "Go" {
			t.Errorf("title = %q, want Go", got)
		}
		if got := apple.GoString(b.view.Send(sel("accessibilityLabel"))); got != "Build" {
			t.Errorf("accessibilityLabel = %q, want Build", got)
		}
		if got := apple.GoString(b.view.Send(sel("accessibilityIdentifier"))); got != "btn-build" {
			t.Errorf("accessibilityIdentifier = %q, want btn-build", got)
		}
		shortWidth := b.asked.Width
		if shortWidth <= 0 || b.asked.Height <= 0 {
			t.Fatalf("asked size = %+v, want positive", b.asked)
		}

		// Longer title grows measured width.
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props:     map[string]any{"title": "Start another build"},
		})
		if b.asked.Width <= shortWidth {
			t.Errorf("longer title width = %v, want > %v", b.asked.Width, shortWidth)
		}

		// Clicking emits "press".
		drainEvents(events)
		b.view.Send(sel("performClick:"), objc.ID(0))
		evs := drainEvents(events)
		if !slices.ContainsFunc(evs, func(e driver.Event) bool {
			return e.Kind == driver.EventNative && e.ID == 1 && e.Text == "press"
		}) {
			t.Fatalf("performClick did not emit press: %+v", evs)
		}

		// Busy shows spinning NSProgressIndicator and suppresses press.
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props:     map[string]any{"busy": true},
		})
		if b.spinner == 0 || objc.Send[bool](b.spinner, sel("isHidden")) {
			t.Fatal("busy button did not show spinner")
		}
		drainEvents(events)
		b.view.Send(sel("performClick:"), objc.ID(0))
		if evs := drainEvents(events); len(evs) != 0 {
			t.Fatalf("busy button emitted events: %+v", evs)
		}
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props:     map[string]any{"busy": false},
		})
		if !objc.Send[bool](b.spinner, sel("isHidden")) {
			t.Error("clearing busy did not hide spinner")
		}

		// SF Symbol and SVG fallback.
		shareSVG := lucide.Share()
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props: map[string]any{
				"symbol": "square.and.arrow.up",
				"icon":   driver.MenuIcon{SVG: shareSVG},
			},
		})
		if b.view.Send(sel("image")) == 0 {
			t.Error("known SF Symbol produced no button image")
		}
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props: map[string]any{
				"symbol": "nsgo.no.such.symbol",
				"icon":   driver.MenuIcon{SVG: shareSVG},
			},
		})
		if b.view.Send(sel("image")) == 0 {
			t.Error("unknown SF Symbol did not fall back to SVG icon")
		}

		// Plain variant removes border and keeps tint; disabled updates isEnabled.
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props:     map[string]any{"variant": "plain", "tint": driver.RGB(0xef4444), "disabled": true},
		})
		if objc.Send[bool](b.view, sel("isBordered")) {
			t.Error("plain button should be borderless")
		}
		if objc.Send[bool](b.view, sel("isEnabled")) {
			t.Error("disabled button should not be enabled")
		}

		// AXInvalid attribute on button.
		v.setProps(&driver.ViewProps{Label: "Build", TestID: "btn-build", Invalid: true})
		if got := apple.GoString(b.view.Send(sel("accessibilityAttributeValue:"), apple.NSString(axAttrInvalid))); got != "true" {
			t.Errorf("AXInvalid = %q, want true", got)
		}

		// 2. NSPopUpButton (Select) with ItemViewMenu and mocked popup tracking.
		pv := addNativeView(s, 2, apple.Rect(0, 40, 140, 28))
		pv.setProps(&driver.ViewProps{Label: "Sort, Name", TestID: "select-sort"})
		pv.menuEntries = []driver.MenuEntry{
			{ID: 101, Label: "Name", Checkable: true, Checked: true},
			{ID: 102, Label: "Date", Checkable: true},
			{ID: 103, Label: "Size", Disabled: true},
		}
		s.configureNative(pv, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props: map[string]any{
				"title":     "Name",
				"variant":   "glass",
				"tint":      driver.RGB(0x111111),
				"popUp":     true,
				"disabled":  false,
				"busy":      false,
				"fontScale": 1.0,
			},
		})
		pb, ok := pv.component.(*nsButton)
		if !ok || !pb.isPopUp {
			t.Fatalf("expected popup nsButton, got %T (isPopUp=%v)", pv.component, pb != nil && pb.isPopUp)
		}
		if got := apple.GoString(pb.view.Send(sel("className"))); got != "NsgoPopUpButton" {
			t.Fatalf("className = %q, want NsgoPopUpButton", got)
		}
		if got := apple.GoString(pb.view.Send(sel("title"))); got != "Name" {
			t.Errorf("pop-up title = %q, want Name", got)
		}
		if got := apple.GoString(pb.view.Send(sel("accessibilityLabel"))); got != "Sort, Name" {
			t.Errorf("pop-up accessibilityLabel = %q, want Sort, Name", got)
		}
		if got := apple.GoString(pb.view.Send(sel("accessibilityIdentifier"))); got != "select-sort" {
			t.Errorf("pop-up accessibilityIdentifier = %q, want select-sort", got)
		}
		popMenu := pb.view.Send(sel("menu"))
		if popMenu == 0 || objc.Send[int](popMenu, sel("numberOfItems")) != 3 {
			t.Fatalf("pop-up menu items = %d, want 3", objc.Send[int](popMenu, sel("numberOfItems")))
		}

		// Opening pop-up menu calls trackPopUpMenu positioned on checked item "Name",
		// and choosing "Date" dispatches EventMenu + EventMenuClosed.
		origTrackPopUp := trackPopUpMenu
		defer func() { trackPopUpMenu = origTrackPopUp }()
		var openedPosTitle string
		opened := false
		trackPopUpMenu = func(menu, item objc.ID, _ apple.CGPoint, _ objc.ID) {
			opened = true
			if item != 0 {
				openedPosTitle = apple.GoString(item.Send(sel("title")))
			}
			// Simulate choosing item 1 ("Date", ID 102).
			menu.Send(sel("performActionForItemAtIndex:"), 1)
		}
		drainEvents(events)
		pb.Command("activate", nil)
		if !panelTestPump(func() bool { return opened }, 2*time.Second) {
			t.Fatal("pop-up menu did not open")
		}
		if openedPosTitle != "Name" {
			t.Errorf("positioning item = %q, want Name", openedPosTitle)
		}
		evs = drainEvents(events)
		if !slices.ContainsFunc(evs, func(e driver.Event) bool { return e.Kind == driver.EventMenu && e.Count == 102 }) {
			t.Errorf("expected EventMenu for ID 102, got %+v", evs)
		}
		if !slices.ContainsFunc(evs, func(e driver.Event) bool { return e.Kind == driver.EventMenuClosed && e.ID == 2 }) {
			t.Errorf("expected EventMenuClosed for view 2, got %+v", evs)
		}

		// 3. Non-popup NSButton with ItemViewMenu (ui.Menu) opens via trackMenu.
		mv := addNativeView(s, 5, apple.Rect(0, 80, 100, 28))
		mv.setProps(&driver.ViewProps{Label: "More", TestID: "btn-more"})
		mv.menuEntries = []driver.MenuEntry{
			{ID: 201, Label: "Wrap", Checkable: true},
			{Separator: true},
			{ID: 202, Label: "Delete"},
		}
		s.configureNative(mv, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props: map[string]any{
				"title":     "More",
				"variant":   "plain",
				"tint":      driver.RGB(0x111111),
				"popUp":     false,
				"fontScale": 1.0,
			},
		})
		mb := mv.component.(*nsButton)
		if mb.isPopUp {
			t.Fatal("menu button should use NSButton, not NSPopUpButton")
		}
		origTrack := trackMenu
		defer func() { trackMenu = origTrack }()
		menuOpened := false
		trackMenu = func(menu objc.ID, _ apple.CGPoint, _ objc.ID) {
			menuOpened = true
			menu.Send(sel("performActionForItemAtIndex:"), 0)
		}
		drainEvents(events)
		mb.view.Send(sel("performClick:"), objc.ID(0))
		if !panelTestPump(func() bool { return menuOpened }, 2*time.Second) {
			t.Fatal("button menu did not open")
		}
		evs = drainEvents(events)
		if !slices.ContainsFunc(evs, func(e driver.Event) bool { return e.Kind == driver.EventMenu && e.Count == 201 }) {
			t.Errorf("expected EventMenu for ID 201, got %+v", evs)
		}

		// Swapping popUp from false to true replaces NSButton with NSPopUpButton cleanly.
		s.configureNative(mv, &driver.NativeConfig{
			Component: driver.ButtonComponent,
			Props:     map[string]any{"popUp": true},
		})
		if !mb.isPopUp || apple.GoString(mb.view.Send(sel("className"))) != "NsgoPopUpButton" {
			t.Errorf("after popUp swap: isPopUp=%v class=%q", mb.isPopUp, apple.GoString(mb.view.Send(sel("className"))))
		}
		if mv.componentView != mb.view {
			t.Error("view.componentView was not updated after popUp swap")
		}
	})
}

// TestSystemSegmentedNative verifies NSSegmentedControl items, icons, disabled state,
// selection changes, SelectTab semantics, and accessibility.
func TestSystemSegmentedNative(t *testing.T) {
	onMain(func() {
		loadAppKit()
		pool := objc.ID(apple.Class("NSAutoreleasePool")).Send(selNew)
		defer pool.Send(sel("drain"))

		s, events, cleanup := makeControlSurface(t)
		defer cleanup()

		v := addNativeView(s, 3, apple.Rect(0, 0, 220, 28))
		v.setProps(&driver.ViewProps{Label: "Filter", TestID: "seg-filter"})
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.SegmentedComponent,
			Props: map[string]any{
				"items": []driver.SegmentItem{
					{Title: "All"},
					{Title: "Mine"},
					{Title: "Failed", Disabled: true},
					{Icon: driver.MenuIcon{SVG: lucide.Share()}},
				},
				"selectedIndex": 1,
				"disabled":      false,
				"fontScale":     1.0,
			},
		})
		seg, ok := v.component.(*nsSegmented)
		if !ok {
			t.Fatalf("expected *nsSegmented, got %T", v.component)
		}
		if got := objc.Send[int](seg.view, sel("segmentCount")); got != 4 {
			t.Fatalf("segmentCount = %d, want 4", got)
		}
		if got := objc.Send[int](seg.view, sel("selectedSegment")); got != 1 {
			t.Fatalf("selectedSegment = %d, want 1", got)
		}
		if objc.Send[bool](seg.view, sel("isEnabledForSegment:"), 2) {
			t.Error("segment 2 should be disabled")
		}
		if seg.view.Send(sel("imageForSegment:"), 3) == 0 {
			t.Error("icon segment has no image")
		}
		if got := apple.GoString(seg.view.Send(sel("accessibilityLabel"))); got != "Filter" {
			t.Errorf("accessibilityLabel = %q, want Filter", got)
		}
		if got := apple.GoString(seg.view.Send(sel("accessibilityIdentifier"))); got != "seg-filter" {
			t.Errorf("accessibilityIdentifier = %q, want seg-filter", got)
		}
		if seg.asked.Width <= 0 || seg.asked.Height <= 0 {
			t.Errorf("asked size = %+v, want positive", seg.asked)
		}

		// Selecting a disabled segment is rejected; selecting an enabled segment emits "change".
		if seg.selectIndex(2) {
			t.Error("selectIndex allowed selecting disabled segment 2")
		}
		drainEvents(events)
		if !seg.selectIndex(0) {
			t.Fatal("selectIndex(0) returned false")
		}
		evs := drainEvents(events)
		if !slices.ContainsFunc(evs, func(e driver.Event) bool {
			return e.Kind == driver.EventNative && e.ID == 3 && e.Text == "change" && e.Data == 0
		}) {
			t.Fatalf("selectIndex(0) did not emit change(0): %+v", evs)
		}

		// App refusing or updating selection resets NSSegmentedControl.
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.SegmentedComponent,
			Props:     map[string]any{"selectedIndex": 1, "disabled": true},
		})
		if got := objc.Send[int](seg.view, sel("selectedSegment")); got != 1 {
			t.Errorf("selectedSegment after app update = %d, want 1", got)
		}
		if objc.Send[bool](seg.view, sel("isEnabled")) {
			t.Error("disabled segmented control should not be enabled")
		}
		if seg.selectIndex(0) {
			t.Error("disabled segmented control allowed selectIndex")
		}

		// A font scale that returns to 1 takes the scaled font away again.
		pointSize := func(scale float64) float64 {
			s.configureNative(v, &driver.NativeConfig{Component: driver.SegmentedComponent, Props: map[string]any{"fontScale": scale}})
			return objc.Send[float64](seg.view.Send(sel("font")), sel("pointSize"))
		}
		if big, back := pointSize(2), pointSize(1); back >= big {
			t.Errorf("font size at scale 1 = %v after %v at scale 2, want it smaller", back, big)
		}
	})
}

// TestSystemProgressNative verifies NSProgressIndicator bar value, height-only sizing,
// custom tint filtering, and accessibility.
func TestSystemProgressNative(t *testing.T) {
	onMain(func() {
		loadAppKit()
		pool := objc.ID(apple.Class("NSAutoreleasePool")).Send(selNew)
		defer pool.Send(sel("drain"))

		s, _, cleanup := makeControlSurface(t)
		defer cleanup()

		v := addNativeView(s, 4, apple.Rect(0, 0, 200, 20))
		v.setProps(&driver.ViewProps{Label: "Upload", TestID: "prog-upload"})
		accent := systemAccentColor(s.native.Send(sel("effectiveAppearance")))
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ProgressComponent,
			Props:     map[string]any{"value": 0.25, "tint": accent},
		})
		prog, ok := v.component.(*nsProgress)
		if !ok {
			t.Fatalf("expected *nsProgress, got %T", v.component)
		}
		if got := objc.Send[uint](prog.view, sel("style")); got != nsProgressStyleBar {
			t.Errorf("style = %d, want bar (%d)", got, nsProgressStyleBar)
		}
		if objc.Send[bool](prog.view, sel("isIndeterminate")) {
			t.Error("progress bar should be determinate")
		}
		if got := objc.Send[float64](prog.view, sel("doubleValue")); got != 0.25 {
			t.Errorf("doubleValue = %v, want 0.25", got)
		}
		if prog.asked.Width != 0 || prog.asked.Height <= 0 {
			t.Errorf("asked size = %+v, want Width=0 and Height>0", prog.asked)
		}
		if got := apple.GoString(prog.view.Send(sel("accessibilityLabel"))); got != "Upload" {
			t.Errorf("accessibilityLabel = %q, want Upload", got)
		}
		if got := apple.GoString(prog.view.Send(sel("accessibilityIdentifier"))); got != "prog-upload" {
			t.Errorf("accessibilityIdentifier = %q, want prog-upload", got)
		}
		if filters := prog.view.Send(sel("contentFilters")); filters != 0 && objc.Send[uint](filters, sel("count")) != 0 {
			t.Errorf("default accent tint should not attach contentFilters")
		}

		// Custom tint (e.g. danger red or custom theme accent) applies Core Image filters.
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ProgressComponent,
			Props:     map[string]any{"value": 0.75, "tint": driver.RGB(0xef4444)},
		})
		if got := objc.Send[float64](prog.view, sel("doubleValue")); got != 0.75 {
			t.Errorf("doubleValue = %v, want 0.75", got)
		}
		if _, as, _ := colorHSB(accent); as > 0.05 {
			filters := prog.view.Send(sel("contentFilters"))
			if filters == 0 || objc.Send[uint](filters, sel("count")) == 0 {
				t.Error("custom tint did not apply contentFilters to NSProgressIndicator")
			}
		}

		// Returning to system accent clears contentFilters.
		s.configureNative(v, &driver.NativeConfig{
			Component: driver.ProgressComponent,
			Props:     map[string]any{"tint": accent},
		})
		if filters := prog.view.Send(sel("contentFilters")); filters != 0 && objc.Send[uint](filters, sel("count")) != 0 {
			t.Error("restoring system accent did not clear contentFilters")
		}
	})
}

// TestSystemControlsFollowAppearance verifies light and dark NSAppearance propagates
// to NSButton, NSPopUpButton, NSSegmentedControl, and NSProgressIndicator.
func TestSystemControlsFollowAppearance(t *testing.T) {
	onMain(func() {
		loadAppKit()
		pool := objc.ID(apple.Class("NSAutoreleasePool")).Send(selNew)
		defer pool.Send(sel("drain"))

		s, _, cleanup := makeControlSurface(t)
		defer cleanup()

		btnV := addNativeView(s, 1, apple.Rect(0, 0, 100, 28))
		popV := addNativeView(s, 2, apple.Rect(0, 32, 120, 28))
		segV := addNativeView(s, 3, apple.Rect(0, 64, 160, 28))
		prgV := addNativeView(s, 4, apple.Rect(0, 96, 160, 20))

		s.configureNative(btnV, &driver.NativeConfig{Component: driver.ButtonComponent, Props: map[string]any{"title": "OK", "variant": "prominent", "tint": driver.RGB(0x2563eb), "onTint": driver.RGB(0xffffff)}})
		s.configureNative(popV, &driver.NativeConfig{Component: driver.ButtonComponent, Props: map[string]any{"title": "One", "variant": "glass", "popUp": true, "tint": driver.RGB(0x111111)}})
		s.configureNative(segV, &driver.NativeConfig{Component: driver.SegmentedComponent, Props: map[string]any{"items": []driver.SegmentItem{{Title: "A"}, {Title: "B"}}, "selectedIndex": 0}})
		s.configureNative(prgV, &driver.NativeConfig{Component: driver.ProgressComponent, Props: map[string]any{"value": 0.5, "tint": driver.RGB(0x2563eb)}})

		controls := []objc.ID{btnV.componentView, popV.componentView, segV.componentView, prgV.componentView}
		for _, tc := range []struct {
			name string
			dark bool
		}{
			{"NSAppearanceNameAqua", false},
			{"NSAppearanceNameDarkAqua", true},
		} {
			app := objc.ID(apple.Class("NSAppearance")).Send(sel("appearanceNamed:"), apple.NSString(tc.name))
			s.native.Send(sel("setAppearance:"), app)
			for i, ctl := range controls {
				eff := apple.GoString(ctl.Send(sel("effectiveAppearance")).Send(sel("name")))
				if strings.Contains(eff, "Dark") != tc.dark {
					t.Errorf("control %d under %s: effectiveAppearance = %q", i, tc.name, eff)
				}
			}
		}
	})
}
