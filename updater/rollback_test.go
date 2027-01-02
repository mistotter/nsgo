//go:build !nsgo_steam

package updater_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/updater"
)

func TestFailedVersionSuppressedOnBackgroundChecks(t *testing.T) {
	in := fakeDownload(t)
	state := macManifest
	state.AutomaticDownloads = true
	state.FailedVersion = "1.1.0"
	state.FailedBuild = "2"

	var found updater.Update
	var status updater.State
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.Effect(func() { status = updater.Status(cx) })
		return core.View{Children: []core.Node{
			base.Button{OnPress: func(core.PressEvent) { updater.Find(cx, true, func(u updater.Update) { found = u }) }, Children: []core.Node{core.Text{Content: "FindBG"}}},
			base.Button{OnPress: func(core.PressEvent) { updater.Find(cx, false, func(u updater.Update) { found = u }) }, Children: []core.Node{core.Text{Content: "FindManual"}}},
			base.Button{OnPress: func(core.PressEvent) { updater.CheckInBackground(cx) }, Children: []core.Node{core.Text{Content: "CheckBG"}}},
			base.Button{OnPress: func(core.PressEvent) { updater.Check(cx) }, Children: []core.Node{core.Text{Content: "CheckManual"}}},
		}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(state))

	broken := core.UpdateCheck{
		App: "Hello", Current: "1.0.0", Version: "1.1.0", URL: "https://example.com/v1.1.0",
		Download: "https://example.com/hello-1.1.0.dmg", SHA256: "abc", Size: 128,
		Releases: []core.UpdateRelease{{Version: "1.1.0", Build: "2", Page: "https://example.com/v1.1.0"}},
	}
	app.Update = func(bool) core.UpdateCheck { return broken }

	// Background Find suppresses the failed build and clears Status.Available.
	app.Press("text:FindBG")
	if found.Found() || found.Version != "" || found.Size != 0 || len(found.Releases) != 0 {
		t.Fatalf("background Find offered failed build: %+v", found)
	}
	if status.Available.Version != "" {
		t.Fatalf("Status.Available = %+v, want empty for suppressed build", status.Available)
	}

	// Background CheckInBackground with AutomaticDownloads neither alerts nor downloads the failed build.
	app.Press("text:CheckBG")
	if len(app.Alerts()) != 0 || len(in.downloaded) != 0 {
		t.Fatalf("CheckInBackground offered or downloaded failed build: alerts=%d downloaded=%v", len(app.Alerts()), in.downloaded)
	}

	// Manual Find still offers the build when the user explicitly checks.
	app.Press("text:FindManual")
	if !found.Found() || found.Version != "1.1.0" || found.Size != 128 {
		t.Fatalf("manual Find = %+v, want 1.1.0", found)
	}

	// A newer build (even of the same version, or a newer version) IS offered automatically.
	rebuilt := core.UpdateCheck{
		App: "Hello", Current: "1.0.0", Version: "1.1.0", URL: "https://example.com/v1.1.0-b3",
		Download: "https://example.com/hello-1.1.0-b3.dmg", SHA256: "def", Size: 256,
		Releases: []core.UpdateRelease{{Version: "1.1.0", Build: "3", Page: "https://example.com/v1.1.0-b3"}},
	}
	app.Update = func(bool) core.UpdateCheck { return rebuilt }
	app.Press("text:FindBG")
	if !found.Found() || found.Version != "1.1.0" || found.Build != "3" || found.Size != 256 {
		t.Fatalf("background Find skipped newer build 3: %+v", found)
	}

	newer := core.UpdateCheck{
		App: "Hello", Current: "1.0.0", Version: "1.1.1", URL: "https://example.com/v1.1.1",
		Download: "https://example.com/hello-1.1.1.dmg", SHA256: "ghi", Size: 512,
		Releases: []core.UpdateRelease{{Version: "1.1.1", Build: "4", Page: "https://example.com/v1.1.1"}},
	}
	app.Update = func(bool) core.UpdateCheck { return newer }
	app.Press("text:CheckBG")
	app.WaitUntil(5*time.Second, func() bool { return len(in.downloaded) == 1 })
	if status.Available.Version != "1.1.1" {
		t.Fatalf("Status.Available = %+v, want 1.1.1", status.Available)
	}
}

func TestFailedVersionPersistsAcrossRestarts(t *testing.T) {
	firstState := macManifest
	firstState.FailedVersion = "1.1.0"
	firstState.FailedBuild = "2"

	var part core.Storage
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_ = updater.Status(cx)
		cx.ProvideStorage("nsgo.updater", 0)
		part = cx.Storage()
		return core.Text{Content: "one"}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(firstState))

	fv, okV := part.GetItem("failed-version")
	fb, okB := part.GetItem("failed-build")
	if !okV || !okB || fv != "1.1.0" || fb != "2" {
		t.Fatalf("persisted failed keys = (%q, %v) / (%q, %v), want (1.1.0, true) / (2, true)", fv, okV, fb, okB)
	}

	// Second launch starts with the persisted storage and no backend sidecar state.
	var found updater.Update
	app2 := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return base.Button{OnPress: func(core.PressEvent) { updater.Find(cx, true, func(u updater.Update) { found = u }) }, Children: []core.Node{core.Text{Content: "FindBG"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(macManifest), nsgotest.Storage(map[string]string{
		"\x00nsgo.updater\x00failed-version": fv,
		"\x00nsgo.updater\x00failed-build":   fb,
	}))

	app2.Update = func(bool) core.UpdateCheck {
		return core.UpdateCheck{
			App: "Hello", Current: "1.0.0", Version: "1.1.0",
			Releases: []core.UpdateRelease{{Version: "1.1.0", Build: "2"}},
		}
	}
	app2.Press("text:FindBG")
	if found.Found() {
		t.Fatalf("persisted failed build was offered on restart: %+v", found)
	}

	// Newer version is offered normally.
	app2.Update = func(bool) core.UpdateCheck {
		return core.UpdateCheck{
			App: "Hello", Current: "1.0.0", Version: "1.2.0",
			Releases: []core.UpdateRelease{{Version: "1.2.0", Build: "3"}},
		}
	}
	app2.Press("text:FindBG")
	if !found.Found() || found.Version != "1.2.0" {
		t.Fatalf("newer release after restart was not offered: %+v", found)
	}
}

func TestFailedVersionMatchesByVersionWithoutBuild(t *testing.T) {
	state := macManifest
	state.FailedVersion = "1.1.0"

	var found updater.Update
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return base.Button{OnPress: func(core.PressEvent) { updater.Find(cx, true, func(u updater.Update) { found = u }) }, Children: []core.Node{core.Text{Content: "FindBG"}}}
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS}), nsgotest.UpdaterState(state))

	app.Update = func(bool) core.UpdateCheck {
		return core.UpdateCheck{App: "Hello", Current: "1.0.0", Version: "1.1.0"}
	}
	app.Press("text:FindBG")
	if found.Found() {
		t.Fatalf("failed version without build was offered: %+v", found)
	}

	app.Update = func(bool) core.UpdateCheck {
		return core.UpdateCheck{App: "Hello", Current: "1.0.0", Version: "1.1.1"}
	}
	app.Press("text:FindBG")
	if !found.Found() || found.Version != "1.1.1" {
		t.Fatalf("newer version was not offered: %+v", found)
	}
}

func TestConfirmStartupAndDeferConfirmation(t *testing.T) {
	t.Cleanup(func() {
		_ = updater.Configure(updater.Config{})
		core.SetUpdateStartupConfirmer(nil)
	})
	if err := updater.Configure(updater.Config{DeferConfirmation: true}); err != nil {
		t.Fatal(err)
	}
	cfg, ok := core.UpdaterConfigured()
	if !ok || !cfg.DeferConfirmation {
		t.Fatalf("UpdaterConfigured = (%+v, %v), want DeferConfirmation=true", cfg, ok)
	}
	// Safe when no hook is registered.
	updater.ConfirmStartup()

	calls := 0
	core.SetUpdateStartupConfirmer(func() { calls++ })
	updater.ConfirmStartup()
	if calls != 1 {
		t.Fatalf("ConfirmStartup called hook %d times, want 1", calls)
	}
}
