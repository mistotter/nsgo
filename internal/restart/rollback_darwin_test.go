//go:build darwin && !ios

package restart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// signedVersionedApp creates dir/Hello.app, an ad hoc signed app bundle with the given version, build, bundle ID, resource marker, and shell script body (or /usr/bin/true when script == "").
func signedVersionedApp(t *testing.T, dir, id, version, build, marker, script string) string {
	t.Helper()
	bundle := filepath.Join(dir, "Hello.app")
	exe := filepath.Join(bundle, "Contents", "MacOS", "Hello")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if script == "" {
		program, err := os.ReadFile("/usr/bin/true")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, program, 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key><string>Hello</string>
	<key>CFBundleIdentifier</key><string>%s</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>%s</string>
	<key>CFBundleVersion</key><string>%s</string>
	<key>LSBackgroundOnly</key><true/>
</dict>
</plist>
`, id, version, build)
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundle, "Contents", "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Resources", marker), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", bundle).CombinedOutput(); err != nil {
		t.Fatalf("codesign: %v\n%s", err, out)
	}
	return bundle
}

// withRollbackHooks overrides package hooks for deterministic supervision tests and restores them on cleanup.
func withRollbackHooks(t *testing.T) {
	t.Helper()
	oldMax := rollbackMaxAttempts
	oldWait := confirmWait
	oldPoll := supervisePoll
	oldGrace := kqueueGrace
	oldLaunch := launchForSupervision
	oldReopen := reopenBundle
	t.Cleanup(func() {
		rollbackMaxAttempts = oldMax
		confirmWait = oldWait
		supervisePoll = oldPoll
		kqueueGrace = oldGrace
		launchForSupervision = oldLaunch
		reopenBundle = oldReopen
	})
	supervisePoll = 10 * time.Millisecond
	kqueueGrace = 50 * time.Millisecond
}

func TestPendingAndFailedMarkerRoundTrip(t *testing.T) {
	want := pendingMarker{
		PreviousVersion: "1.0.0",
		PreviousBuild:   "1",
		NewVersion:      "1.1.0",
		NewBuild:        "2",
		Attempts:        1,
		MaxAttempts:     3,
		InProgress:      true,
		CleanExit:       false,
		PID:             4242,
		HelperPID:       1234,
	}
	got, err := parsePendingMarker(formatPendingMarker(want))
	if err != nil {
		t.Fatalf("parsePendingMarker: %v", err)
	}
	if got != want {
		t.Fatalf("pendingMarker = %+v, want %+v", got, want)
	}
	// Unknown keys are ignored for forward compatibility.
	if got, err := parsePendingMarker(append(formatPendingMarker(want), []byte("future_key=hello\n")...)); err != nil || got != want {
		t.Fatalf("pendingMarker with unknown key = %+v, %v", got, err)
	}
	for _, bad := range []string{"no_equals\n", "attempts=-1\n", "max_attempts=0\n", "pid=abc\n", "helper_pid=-5\n"} {
		if _, err := parsePendingMarker([]byte(bad)); err == nil {
			t.Errorf("parsePendingMarker(%q) succeeded", bad)
		}
	}

	dir := t.TempDir()
	bundle := filepath.Join(dir, "Hello.app")
	if v, b, ok := FailedUpdate(bundle); ok || v != "" || b != "" {
		t.Fatalf("FailedUpdate before write = (%q, %q, %v)", v, b, ok)
	}
	if err := writeFailedMarker(bundle, failedMarker{Version: "1.1.0\n", Build: " 2 "}); err != nil {
		t.Fatal(err)
	}
	if v, b, ok := FailedUpdate(bundle); !ok || v != "1.1.0" || b != "2" {
		t.Fatalf("FailedUpdate = (%q, %q, %v), want (1.1.0, 2, true)", v, b, ok)
	}
	ClearFailedUpdate(bundle)
	if _, _, ok := FailedUpdate(bundle); ok {
		t.Fatal("ClearFailedUpdate did not remove the failed marker")
	}
}

func TestUpdateHelperKeepsPreviousUntilConfirmed(t *testing.T) {
	withRollbackHooks(t)
	confirmWait = 5 * time.Second

	dir := t.TempDir()
	bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
	beforeIno := mustInodeOf(t, bundle)
	stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
	staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", "")

	var reopened []string
	reopenBundle = func(b string, _ []string) error {
		reopened = append(reopened, b)
		return nil
	}
	var sawPending atomic.Bool
	var confirmedDone = make(chan struct{})
	launchForSupervision = func(b string, _ []string) (supervisedProc, error) {
		rbDir := rollbackDir(b)
		if m, err := readPendingMarker(rbDir); err == nil &&
			m.PreviousVersion == "1.0.0" && m.PreviousBuild == "1" &&
			m.NewVersion == "1.1.0" && m.NewBuild == "2" &&
			marked(filepath.Join(rbDir, "Hello.app"), "old") {
			sawPending.Store(true)
		}
		stopCh := make(chan struct{})
		go func() {
			time.Sleep(40 * time.Millisecond)
			confirmUpdateFor(b)
			close(confirmedDone)
		}()
		return supervisedProc{
			wait: func() (syscall.WaitStatus, bool, error) {
				<-stopCh
				return 0, false, nil
			},
			stop: func() { close(stopCh) },
		}, nil
	}

	if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
		t.Fatalf("applyUpdate status = %d, want 0", status)
	}
	<-confirmedDone
	if !sawPending.Load() {
		t.Fatal("previous bundle and pending marker were not present before confirmation")
	}
	if mustInodeOf(t, bundle) != beforeIno {
		t.Fatal(".app directory inode changed")
	}
	if !marked(bundle, "new") || marked(bundle, "old") {
		t.Fatal("bundle does not hold the new version after confirmation")
	}
	if has(stage) || has(rollbackDir(bundle)) || has(failedMarkerPath(bundle)) {
		t.Fatalf("leftover files after normal confirmation: stage=%v rollback=%v failed=%v",
			has(stage), has(rollbackDir(bundle)), has(failedMarkerPath(bundle)))
	}
	if len(reopened) != 0 {
		t.Fatalf("reopenBundle called on normal confirmation: %v", reopened)
	}
}

func TestUpdateHelperRollsBackOnLaunchCrash(t *testing.T) {
	for _, tc := range []struct {
		name   string
		script string
	}{
		{
			name:   "exit_nonzero",
			script: "#!/bin/sh\nexit 1\n",
		},
		{
			name:   "sigabrt",
			script: "#!/bin/sh\nkill -ABRT $$\n",
		},
		{
			name:   "crash_after_recording_pid",
			script: "#!/bin/sh\nexit 2\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withRollbackHooks(t)
			confirmWait = 5 * time.Second

			dir := t.TempDir()
			bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
			beforeIno := mustInodeOf(t, bundle)
			stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
			staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", tc.script)

			var reopened []string
			reopenBundle = func(b string, _ []string) error {
				reopened = append(reopened, b)
				return nil
			}
			launchForSupervision = func(b string, _ []string) (supervisedProc, error) {
				cmd := exec.Command(filepath.Join(b, "Contents", "MacOS", "Hello"))
				if err := cmd.Start(); err != nil {
					return supervisedProc{}, err
				}
				if tc.name == "crash_after_recording_pid" {
					if m, err := readPendingMarker(rollbackDir(b)); err == nil {
						m.PID = cmd.Process.Pid
						m.InProgress = true
						_ = writePendingMarker(rollbackDir(b), m)
					}
				}
				return supervisedProc{
					wait: func() (syscall.WaitStatus, bool, error) {
						err := cmd.Wait()
						if cmd.ProcessState != nil {
							if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok {
								return ws, true, nil
							}
						}
						return 0, false, err
					},
					stop: func() {
						if cmd.Process != nil {
							_ = cmd.Process.Kill()
						}
					},
				}, nil
			}

			if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
				t.Fatalf("applyUpdate status = %d, want 0 after rollback", status)
			}
			if mustInodeOf(t, bundle) != beforeIno {
				t.Fatal(".app directory inode changed across rollback")
			}
			if !marked(bundle, "old") || marked(bundle, "new") {
				t.Fatal("bundle was not rolled back to the previous version")
			}
			if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", bundle).CombinedOutput(); err != nil {
				t.Fatalf("codesign verify after rollback: %v\n%s", err, out)
			}
			if has(rollbackDir(bundle)) {
				t.Fatal("rollback directory remained after rollback")
			}
			if v, b, ok := FailedUpdate(bundle); !ok || v != "1.1.0" || b != "2" {
				t.Fatalf("FailedUpdate = (%q, %q, %v), want (1.1.0, 2, true)", v, b, ok)
			}
			if !slices.Equal(reopened, []string{bundle}) {
				t.Fatalf("reopened = %v, want [%s]", reopened, bundle)
			}
		})
	}
}

func TestUpdateHelperBoundedCrashRetries(t *testing.T) {
	t.Run("exhausts_budget_and_rolls_back", func(t *testing.T) {
		withRollbackHooks(t)
		rollbackMaxAttempts = 2
		confirmWait = 5 * time.Second

		dir := t.TempDir()
		bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
		stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
		staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", "#!/bin/sh\nexit 1\n")

		var launches int
		var reopened []string
		reopenBundle = func(b string, _ []string) error {
			reopened = append(reopened, b)
			return nil
		}
		launchForSupervision = func(b string, _ []string) (supervisedProc, error) {
			launches++
			cmd := exec.Command(filepath.Join(b, "Contents", "MacOS", "Hello"))
			if err := cmd.Start(); err != nil {
				return supervisedProc{}, err
			}
			return supervisedProc{
				wait: func() (syscall.WaitStatus, bool, error) {
					_ = cmd.Wait()
					return cmd.ProcessState.Sys().(syscall.WaitStatus), true, nil
				},
				stop: func() { _ = cmd.Process.Kill() },
			}, nil
		}

		if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
			t.Fatalf("applyUpdate status = %d, want 0", status)
		}
		if launches != 2 {
			t.Fatalf("launches = %d, want 2 (bounded by max_attempts)", launches)
		}
		if !marked(bundle, "old") {
			t.Fatal("bundle was not rolled back after exhausting max_attempts")
		}
		if !slices.Equal(reopened, []string{bundle}) {
			t.Fatalf("reopened = %v, want [%s]", reopened, bundle)
		}
		if v, b, ok := FailedUpdate(bundle); !ok || v != "1.1.0" || b != "2" {
			t.Fatalf("FailedUpdate = (%q, %q, %v), want (1.1.0, 2, true)", v, b, ok)
		}
	})

	t.Run("recovers_on_second_attempt", func(t *testing.T) {
		withRollbackHooks(t)
		rollbackMaxAttempts = 2
		confirmWait = 5 * time.Second

		dir := t.TempDir()
		bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
		stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
		staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", "")

		var launches int
		var reopened []string
		reopenBundle = func(b string, _ []string) error {
			reopened = append(reopened, b)
			return nil
		}
		launchForSupervision = func(b string, _ []string) (supervisedProc, error) {
			launches++
			if launches == 1 {
				return supervisedProc{
					wait: func() (syscall.WaitStatus, bool, error) { return syscall.WaitStatus(1 << 8), true, nil },
					stop: func() {},
				}, nil
			}
			stopCh := make(chan struct{})
			go func() {
				time.Sleep(20 * time.Millisecond)
				confirmUpdateFor(b)
			}()
			return supervisedProc{
				wait: func() (syscall.WaitStatus, bool, error) { <-stopCh; return 0, false, nil },
				stop: func() { close(stopCh) },
			}, nil
		}

		if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
			t.Fatalf("applyUpdate status = %d, want 0", status)
		}
		if launches != 2 {
			t.Fatalf("launches = %d, want 2", launches)
		}
		if !marked(bundle, "new") || has(rollbackDir(bundle)) || has(failedMarkerPath(bundle)) || len(reopened) != 0 {
			t.Fatal("second attempt confirmation did not keep new version cleanly")
		}
	})
}

func TestUpdateHelperCleanEarlyQuitDoesNotRollBack(t *testing.T) {
	t.Run("mark_clean_exit", func(t *testing.T) {
		withRollbackHooks(t)
		confirmWait = 5 * time.Second

		dir := t.TempDir()
		bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
		stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
		staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", "")

		var reopened []string
		reopenBundle = func(b string, _ []string) error {
			reopened = append(reopened, b)
			return nil
		}
		// Simulate open -W (statusKnown=false) where the app marks clean exit before terminating.
		launchForSupervision = func(b string, _ []string) (supervisedProc, error) {
			done := make(chan struct{})
			go func() {
				time.Sleep(20 * time.Millisecond)
				markCleanExitFor(b)
				close(done)
			}()
			return supervisedProc{
				wait: func() (syscall.WaitStatus, bool, error) { <-done; return 0, false, nil },
				stop: func() {},
			}, nil
		}

		if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
			t.Fatalf("applyUpdate status = %d, want 0", status)
		}
		if !marked(bundle, "new") || marked(bundle, "old") {
			t.Fatal("clean early quit triggered rollback")
		}
		if len(reopened) != 0 || has(failedMarkerPath(bundle)) {
			t.Fatalf("clean early quit reopened=%v or wrote failed marker=%v", reopened, has(failedMarkerPath(bundle)))
		}
		m, err := readPendingMarker(rollbackDir(bundle))
		if err != nil {
			t.Fatalf("pending marker missing after clean early quit: %v", err)
		}
		if m.Attempts != 0 || m.InProgress || m.HelperPID != 0 {
			t.Fatalf("pending marker after clean early quit = %+v, want attempts=0 in_progress=false helper_pid=0", m)
		}
		// Next launch confirming removes the rollback dir cleanly.
		confirmUpdateFor(bundle)
		if has(rollbackDir(bundle)) {
			t.Fatal("confirmUpdateFor did not remove rollback directory")
		}
	})

	t.Run("exit_zero_via_kqueue", func(t *testing.T) {
		withRollbackHooks(t)
		confirmWait = 5 * time.Second

		dir := t.TempDir()
		bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
		stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
		// Real process that stays alive briefly so kqueue attaches EVFILT_PROC, then exits 0 without MarkCleanExit.
		staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", "#!/bin/sh\nsleep 0.12\nexit 0\n")

		var reopened []string
		reopenBundle = func(b string, _ []string) error {
			reopened = append(reopened, b)
			return nil
		}
		launchForSupervision = func(b string, _ []string) (supervisedProc, error) {
			cmd := exec.Command(filepath.Join(b, "Contents", "MacOS", "Hello"))
			if err := cmd.Start(); err != nil {
				return supervisedProc{}, err
			}
			// Record PID as Await() does, while wait() reports statusKnown=false like /usr/bin/open -W.
			if m, err := readPendingMarker(rollbackDir(b)); err == nil {
				m.PID = cmd.Process.Pid
				m.InProgress = true
				_ = writePendingMarker(rollbackDir(b), m)
			}
			return supervisedProc{
				wait: func() (syscall.WaitStatus, bool, error) {
					return 0, false, cmd.Wait()
				},
				stop: func() { _ = cmd.Process.Kill() },
			}, nil
		}

		if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
			t.Fatalf("applyUpdate status = %d, want 0", status)
		}
		if !marked(bundle, "new") || marked(bundle, "old") {
			t.Fatal("clean exit 0 detected via kqueue triggered rollback")
		}
		if len(reopened) != 0 || has(failedMarkerPath(bundle)) {
			t.Fatalf("clean exit 0 reopened=%v or wrote failed marker=%v", reopened, has(failedMarkerPath(bundle)))
		}
		m, err := readPendingMarker(rollbackDir(bundle))
		if err != nil {
			t.Fatalf("pending marker missing after clean exit 0: %v", err)
		}
		if m.Attempts != 0 {
			t.Fatalf("attempts = %d, want 0", m.Attempts)
		}
	})
}

func TestUpdateHelperDetachesWhenAppStillRunning(t *testing.T) {
	withRollbackHooks(t)
	confirmWait = 80 * time.Millisecond

	dir := t.TempDir()
	bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
	stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
	staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", "")

	var reopened []string
	reopenBundle = func(b string, _ []string) error {
		reopened = append(reopened, b)
		return nil
	}
	var stopped atomic.Bool
	launchForSupervision = func(string, []string) (supervisedProc, error) {
		stopCh := make(chan struct{})
		return supervisedProc{
			wait: func() (syscall.WaitStatus, bool, error) { <-stopCh; return 0, false, nil },
			stop: func() { stopped.Store(true); close(stopCh) },
		}, nil
	}

	if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
		t.Fatalf("applyUpdate status = %d, want 0", status)
	}
	if !stopped.Load() {
		t.Fatal("helper did not stop its waiter when detaching")
	}
	if !marked(bundle, "new") || len(reopened) != 0 || has(failedMarkerPath(bundle)) {
		t.Fatal("helper rolled back a running app after confirmWait")
	}
	m, err := readPendingMarker(rollbackDir(bundle))
	if err != nil || m.HelperPID != 0 {
		t.Fatalf("pending marker after detach = %+v, %v; want helper_pid=0", m, err)
	}
}

func TestInstallOnQuitRollbackAndCleanQuit(t *testing.T) {
	withRollbackHooks(t)

	dir := t.TempDir()
	bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
	beforeIno := mustInodeOf(t, bundle)
	stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
	staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", "")

	// InstallOnQuit (relaunch: false) swaps and keeps the previous bundle with a pending marker.
	if status := applyUpdate(request{relaunch: false, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
		t.Fatalf("applyUpdate(quit) status = %d, want 0", status)
	}
	if !marked(bundle, "new") || has(stage) || !has(rollbackDir(bundle)) {
		t.Fatal("InstallOnQuit did not swap and preserve the previous bundle")
	}

	var reopened []string
	reopenBundle = func(b string, _ []string) error {
		reopened = append(reopened, b)
		return nil
	}
	var exited []int
	exitFn := func(code int) { exited = append(exited, code) }

	// Launch 1: user quits cleanly early -> must NOT count as a crash.
	if rolledBack := awaitUpdateFor(bundle, nil, exitFn); rolledBack {
		t.Fatal("first launch after InstallOnQuit rolled back")
	}
	markCleanExitFor(bundle)

	// Launch 2: starts after clean quit -> still 0 attempts, marks in_progress, then simulates a crash (no confirm, no MarkCleanExit).
	if rolledBack := awaitUpdateFor(bundle, nil, exitFn); rolledBack {
		t.Fatal("launch after clean early quit rolled back")
	}
	if m, err := readPendingMarker(rollbackDir(bundle)); err != nil || m.Attempts != 0 || !m.InProgress {
		t.Fatalf("marker during launch 2 = %+v, %v; want attempts=0 in_progress=true", m, err)
	}

	// Launch 3: sees prior unconfirmed in_progress crash -> rolls back to previous version and reopens it.
	if rolledBack := awaitUpdateFor(bundle, []string{"--from-launch"}, exitFn); !rolledBack {
		t.Fatal("launch after crash did not roll back")
	}
	if mustInodeOf(t, bundle) != beforeIno {
		t.Fatal(".app directory inode changed across InstallOnQuit rollback")
	}
	if !marked(bundle, "old") || marked(bundle, "new") {
		t.Fatal("bundle was not restored to previous version")
	}
	if has(rollbackDir(bundle)) {
		t.Fatal("rollback dir remained after rollback")
	}
	if v, b, ok := FailedUpdate(bundle); !ok || v != "1.1.0" || b != "2" {
		t.Fatalf("FailedUpdate = (%q, %q, %v), want (1.1.0, 2, true)", v, b, ok)
	}
	if !slices.Equal(reopened, []string{bundle}) || !slices.Equal(exited, []int{0}) {
		t.Fatalf("reopened=%v exited=%v", reopened, exited)
	}
}

func TestInstallOnQuitNormalStartCleansUp(t *testing.T) {
	withRollbackHooks(t)

	dir := t.TempDir()
	bundle := signedVersionedApp(t, dir, "dev.nsgo.hello", "1.0.0", "1", "old", "")
	stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
	staged := signedVersionedApp(t, stage, "dev.nsgo.hello", "1.1.0", "2", "new", "")

	if status := applyUpdate(request{relaunch: false, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
		t.Fatalf("applyUpdate(quit) status = %d, want 0", status)
	}
	if rolledBack := awaitUpdateFor(bundle, nil, nil); rolledBack {
		t.Fatal("normal launch after InstallOnQuit rolled back")
	}
	confirmUpdateFor(bundle)
	if !marked(bundle, "new") || has(rollbackDir(bundle)) || has(failedMarkerPath(bundle)) {
		t.Fatal("normal launch after InstallOnQuit did not leave clean state")
	}
}

// TestRealLaunchServicesRollbackEndToEnd exercises the real macOS /usr/bin/open -W -n
// helper path end-to-end with ad hoc signed background app bundles: both a crash-on-launch
// rollback that reopens the previous bundle, and a normal startup that confirms and cleans up.
func TestRealLaunchServicesRollbackEndToEnd(t *testing.T) {
	// Probe whether Launch Services can open a temporary bundle in this session.
	probeDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	probeProof := filepath.Join(probeDir, "probe.txt")
	probe := signedVersionedApp(t, probeDir, fmt.Sprintf("dev.nsgo.test.probe.%d", time.Now().UnixNano()), "1.0.0", "1", "p",
		fmt.Sprintf("#!/bin/sh\necho ok > %q\n", probeProof))
	if out, err := exec.Command("/usr/bin/open", "-W", "-n", probe).CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "LSOpenURLsWithRole() failed") ||
			strings.Contains(msg, "Code=-10810") ||
			strings.Contains(msg, "Code=-600") ||
			strings.Contains(msg, "Unable to find") {
			t.Skipf("Launch Services cannot open a temporary bundle in this session: %v (%s)", err, msg)
		}
		t.Fatalf("Launch Services probe failed: %v (%s)", err, msg)
	}
	if !waitForFile(probeProof, 5*time.Second) {
		t.Skip("Launch Services did not execute the probe bundle in this session")
	}

	t.Run("crash_rolls_back_and_opens_previous", func(t *testing.T) {
		withRollbackHooks(t)
		confirmWait = 5 * time.Second

		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("dev.nsgo.test.rollback.%d", time.Now().UnixNano())
		restoredProof := filepath.Join(dir, "restored.txt")
		bundle := signedVersionedApp(t, dir, id, "1.0.0", "1", "old",
			fmt.Sprintf("#!/bin/sh\necho prev > %q\n", restoredProof))
		beforeIno := mustInodeOf(t, bundle)
		stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
		staged := signedVersionedApp(t, stage, id, "1.1.0", "2", "new",
			"#!/bin/sh\nexit 1\n")

		if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
			t.Fatalf("applyUpdate status = %d, want 0", status)
		}
		if !waitForFile(restoredProof, 10*time.Second) {
			t.Fatal("restored previous bundle did not launch via Launch Services")
		}
		if mustInodeOf(t, bundle) != beforeIno {
			t.Fatal(".app directory inode changed across real Launch Services rollback")
		}
		if !marked(bundle, "old") || marked(bundle, "new") {
			t.Fatal("bundle was not rolled back to previous version")
		}
		if has(rollbackDir(bundle)) {
			t.Fatal("rollback directory remained after real rollback")
		}
		if v, b, ok := FailedUpdate(bundle); !ok || v != "1.1.0" || b != "2" {
			t.Fatalf("FailedUpdate = (%q, %q, %v), want (1.1.0, 2, true)", v, b, ok)
		}
	})

	t.Run("normal_start_confirms_and_cleans_up", func(t *testing.T) {
		withRollbackHooks(t)
		confirmWait = 5 * time.Second

		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("dev.nsgo.test.confirm.%d", time.Now().UnixNano())
		startedProof := filepath.Join(dir, "started.txt")
		bundle := signedVersionedApp(t, dir, id, "1.0.0", "1", "old", "#!/bin/sh\nexit 0\n")
		rbDir := rollbackDir(bundle)
		stage := filepath.Join(dir, ".Hello.app.nsgo-update-1")
		// Simulate the new version confirming startup by removing the rollback dir as ConfirmUpdate does.
		staged := signedVersionedApp(t, stage, id, "1.1.0", "2", "new",
			fmt.Sprintf("#!/bin/sh\nrm -rf %q\necho new > %q\n", rbDir, startedProof))

		if status := applyUpdate(request{relaunch: true, pid: 999999, bundle: bundle, staged: staged}); status != 0 {
			t.Fatalf("applyUpdate status = %d, want 0", status)
		}
		if !waitForFile(startedProof, 10*time.Second) {
			t.Fatal("new version did not launch via Launch Services")
		}
		if !marked(bundle, "new") || has(rbDir) || has(failedMarkerPath(bundle)) {
			t.Fatal("normal launch left old bundle or markers behind")
		}
	})
}

func mustInodeOf(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Ino
}

func waitForFile(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}
