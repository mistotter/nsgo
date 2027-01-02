//go:build darwin && !ios

package restart

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	rollbackSuffix     = ".nsgo-rollback"
	failedUpdateSuffix = ".nsgo-failed-update"
	pendingMarkerName  = "pending"
	defaultMaxAttempts = 1
)

var (
	// rollbackMaxAttempts is how many abnormal exits before startup confirmation trigger a rollback.
	rollbackMaxAttempts = defaultMaxAttempts
	// confirmWait bounds how long the update helper waits for startup confirmation before detaching from a still-running app.
	confirmWait = 30 * time.Second
	// supervisePoll is how often the helper checks the pending marker while supervising a relaunched update.
	supervisePoll = 25 * time.Millisecond
	// kqueueGrace gives an already-attached kqueue exit watcher a brief window to deliver the process's WaitStatus after open -W returns.
	kqueueGrace = 100 * time.Millisecond

	// launchForSupervision starts bundle with args for helper supervision; tests may replace it.
	launchForSupervision = defaultLaunchForSupervision
	// reopenBundle opens bundle with args without waiting; tests may replace it.
	reopenBundle = defaultReopenBundle
)

type pendingMarker struct {
	PreviousVersion string
	PreviousBuild   string
	NewVersion      string
	NewBuild        string
	Attempts        int
	MaxAttempts     int
	InProgress      bool
	CleanExit       bool
	PID             int
	HelperPID       int
}

type failedMarker struct {
	Version string
	Build   string
}

// rollbackDir is the hidden folder beside bundle holding the kept previous bundle and pending marker until the new version confirms startup.
func rollbackDir(bundle string) string {
	bundle = filepath.Clean(bundle)
	return filepath.Join(filepath.Dir(bundle), "."+filepath.Base(bundle)+rollbackSuffix)
}

func pendingMarkerPath(rbDir string) string {
	return filepath.Join(rbDir, pendingMarkerName)
}

// failedMarkerPath is the hidden file beside bundle recording the version and build that crashed on launch and was rolled back.
func failedMarkerPath(bundle string) string {
	bundle = filepath.Clean(bundle)
	return filepath.Join(filepath.Dir(bundle), "."+filepath.Base(bundle)+failedUpdateSuffix)
}

func runningBundle() string {
	if executableErr != nil || executable == "" {
		return ""
	}
	exe := executable
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return appBundle(exe)
}

// bundleVersionBuild reads CFBundleShortVersionString and CFBundleVersion from bundle's Info.plist.
func bundleVersionBuild(bundle string) (version, build string) {
	plist := filepath.Join(bundle, "Contents", "Info.plist")
	version = plistValue(plist, "CFBundleShortVersionString")
	build = plistValue(plist, "CFBundleVersion")
	if version == "" {
		version = build
	}
	return version, build
}

func plistValue(plist, key string) string {
	out, err := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-o", "-", plist).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func sanitizeMarkerValue(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(s))
}

func formatPendingMarker(m pendingMarker) []byte {
	maxAttempts := m.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = defaultMaxAttempts
	}
	boolInt := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	var b strings.Builder
	fmt.Fprintf(&b, "previous_version=%s\n", sanitizeMarkerValue(m.PreviousVersion))
	fmt.Fprintf(&b, "previous_build=%s\n", sanitizeMarkerValue(m.PreviousBuild))
	fmt.Fprintf(&b, "new_version=%s\n", sanitizeMarkerValue(m.NewVersion))
	fmt.Fprintf(&b, "new_build=%s\n", sanitizeMarkerValue(m.NewBuild))
	fmt.Fprintf(&b, "attempts=%d\n", max(0, m.Attempts))
	fmt.Fprintf(&b, "max_attempts=%d\n", maxAttempts)
	fmt.Fprintf(&b, "in_progress=%d\n", boolInt(m.InProgress))
	fmt.Fprintf(&b, "clean_exit=%d\n", boolInt(m.CleanExit))
	fmt.Fprintf(&b, "pid=%d\n", max(0, m.PID))
	fmt.Fprintf(&b, "helper_pid=%d\n", max(0, m.HelperPID))
	return []byte(b.String())
}

func parsePendingMarker(data []byte) (pendingMarker, error) {
	m := pendingMarker{MaxAttempts: defaultMaxAttempts}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return pendingMarker{}, fmt.Errorf("malformed pending marker line %q", line)
		}
		switch key {
		case "previous_version":
			m.PreviousVersion = val
		case "previous_build":
			m.PreviousBuild = val
		case "new_version":
			m.NewVersion = val
		case "new_build":
			m.NewBuild = val
		case "attempts":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return pendingMarker{}, fmt.Errorf("malformed attempts %q", val)
			}
			m.Attempts = n
		case "max_attempts":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 {
				return pendingMarker{}, fmt.Errorf("malformed max_attempts %q", val)
			}
			m.MaxAttempts = n
		case "in_progress":
			m.InProgress = val == "1" || val == "true"
		case "clean_exit":
			m.CleanExit = val == "1" || val == "true"
		case "pid":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return pendingMarker{}, fmt.Errorf("malformed pid %q", val)
			}
			m.PID = n
		case "helper_pid":
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return pendingMarker{}, fmt.Errorf("malformed helper_pid %q", val)
			}
			m.HelperPID = n
		}
	}
	return m, nil
}

func readPendingMarker(rbDir string) (pendingMarker, error) {
	data, err := os.ReadFile(pendingMarkerPath(rbDir))
	if err != nil {
		return pendingMarker{}, err
	}
	return parsePendingMarker(data)
}

func writePendingMarker(rbDir string, m pendingMarker) error {
	return writeAtomic(pendingMarkerPath(rbDir), formatPendingMarker(m), 0o644)
}

func formatFailedMarker(m failedMarker) []byte {
	return fmt.Appendf(nil, "version=%s\nbuild=%s\n", sanitizeMarkerValue(m.Version), sanitizeMarkerValue(m.Build))
}

func parseFailedMarker(data []byte) failedMarker {
	var m failedMarker
	for line := range strings.SplitSeq(string(data), "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "version":
			m.Version = val
		case "build":
			m.Build = val
		}
	}
	return m
}

func writeFailedMarker(bundle string, m failedMarker) error {
	return writeAtomic(failedMarkerPath(bundle), formatFailedMarker(m), 0o644)
}

// FailedUpdate returns the version and build of an update that crashed on launch and was rolled back for bundle, if recorded beside it.
func FailedUpdate(bundle string) (version, build string, ok bool) {
	if bundle == "" {
		return "", "", false
	}
	data, err := os.ReadFile(failedMarkerPath(bundle))
	if err != nil {
		return "", "", false
	}
	m := parseFailedMarker(data)
	return m.Version, m.Build, m.Version != "" || m.Build != ""
}

// ClearFailedUpdate removes the failed-update marker beside bundle, if any.
func ClearFailedUpdate(bundle string) {
	if bundle == "" {
		return
	}
	_ = os.Remove(failedMarkerPath(bundle))
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".nsgo-marker-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// preservePreviousBundle moves the stage folder (now holding the previous bundle after swapBundles) to rollbackDir(bundle) and writes the pending marker alongside it.
func preservePreviousBundle(bundle, staged, prevVersion, prevBuild, newVersion, newBuild string, helperPID int) (string, pendingMarker, error) {
	rbDir := rollbackDir(bundle)
	if err := os.RemoveAll(rbDir); err != nil {
		return "", pendingMarker{}, err
	}
	if err := os.Rename(filepath.Dir(staged), rbDir); err != nil {
		return "", pendingMarker{}, err
	}
	maxAttempts := rollbackMaxAttempts
	if maxAttempts < 1 {
		maxAttempts = defaultMaxAttempts
	}
	m := pendingMarker{
		PreviousVersion: prevVersion,
		PreviousBuild:   prevBuild,
		NewVersion:      newVersion,
		NewBuild:        newBuild,
		MaxAttempts:     maxAttempts,
		HelperPID:       helperPID,
	}
	if err := writePendingMarker(rbDir, m); err != nil {
		return "", pendingMarker{}, err
	}
	return rbDir, m, nil
}

type launchOutcome int

const (
	launchConfirmed launchOutcome = iota
	launchCleanExit
	launchStillRunning
	launchCrashed
)

type supervisedProc struct {
	wait func() (syscall.WaitStatus, bool, error)
	stop func()
}

func openWaitBundle(bundle string, args []string) []string {
	program := []string{"/usr/bin/open", "-W", "-n", "--env", guardEnv + "=1", bundle}
	if len(args) > 0 {
		program = append(append(program, "--args"), args...)
	}
	return program
}

func defaultLaunchForSupervision(bundle string, args []string) (supervisedProc, error) {
	program := openWaitBundle(bundle, args)
	cmd := exec.Command(program[0], program[1:]...)
	if err := cmd.Start(); err != nil {
		return supervisedProc{}, err
	}
	return supervisedProc{
		wait: func() (syscall.WaitStatus, bool, error) {
			// open -W exits 0 regardless of the app's own exit status; kqueue on the app's PID supplies WaitStatus.
			return 0, false, cmd.Wait()
		},
		stop: func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		},
	}, nil
}

func defaultReopenBundle(bundle string, args []string) error {
	program := openBundle(bundle, args)
	return exec.Command(program[0], program[1:]...).Run()
}

type procExit struct {
	status syscall.WaitStatus
	known  bool
}

type procWatcher struct {
	done  chan procExit
	close func()
}

// watchProcessExit watches pid for termination via macOS kqueue EVFILT_PROC with NOTE_EXITSTATUS, which delivers the process's wait(2) status even for non-child processes launched through Launch Services.
func watchProcessExit(pid int) *procWatcher {
	done := make(chan procExit, 1)
	kq, err := unix.Kqueue()
	if err != nil {
		done <- procExit{}
		return &procWatcher{done: done, close: func() {}}
	}
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		_ = unix.Close(kq)
		done <- procExit{}
		return &procWatcher{done: done, close: func() {}}
	}
	var closeOnce sync.Once
	cancel := func() {
		closeOnce.Do(func() {
			_ = wPipe.Close()
		})
	}
	go func() {
		defer func() {
			_ = unix.Close(kq)
			_ = rPipe.Close()
			cancel()
		}()
		changes := []unix.Kevent_t{
			{
				Ident:  uint64(pid),
				Filter: unix.EVFILT_PROC,
				Flags:  unix.EV_ADD | unix.EV_ONESHOT,
				Fflags: unix.NOTE_EXIT | unix.NOTE_EXITSTATUS,
			},
			{
				Ident:  uint64(rPipe.Fd()),
				Filter: unix.EVFILT_READ,
				Flags:  unix.EV_ADD | unix.EV_ONESHOT,
			},
		}
		events := make([]unix.Kevent_t, 2)
		for {
			n, err := unix.Kevent(kq, changes, events, nil)
			changes = nil
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				done <- procExit{}
				return
			}
			for _, ev := range events[:n] {
				if ev.Filter == unix.EVFILT_PROC {
					if ev.Flags&unix.EV_ERROR != 0 {
						done <- procExit{}
						return
					}
					done <- procExit{status: syscall.WaitStatus(ev.Data), known: true}
					return
				}
				if ev.Filter == unix.EVFILT_READ {
					return
				}
			}
		}
	}()
	return &procWatcher{done: done, close: cancel}
}

func superviseUpdatedApp(bundle, rbDir string, m pendingMarker, args []string) int {
	for {
		m.InProgress = false
		m.CleanExit = false
		m.PID = 0
		m.HelperPID = os.Getpid()
		_ = writePendingMarker(rbDir, m)

		switch superviseLaunch(bundle, rbDir, args, confirmWait) {
		case launchConfirmed:
			_ = os.RemoveAll(rbDir)
			return 0
		case launchCleanExit:
			if cur, err := readPendingMarker(rbDir); err == nil {
				cur.InProgress = false
				cur.CleanExit = false
				cur.PID = 0
				cur.HelperPID = 0
				_ = writePendingMarker(rbDir, cur)
			}
			return 0
		case launchStillRunning:
			if cur, err := readPendingMarker(rbDir); err == nil {
				cur.HelperPID = 0
				_ = writePendingMarker(rbDir, cur)
			}
			return 0
		case launchCrashed:
			m.Attempts++
			if m.Attempts < m.MaxAttempts {
				continue
			}
			if err := rollbackToPrevious(bundle, rbDir, m, args); err != nil {
				fmt.Fprintf(os.Stderr, "nsgo: update helper: rollback %s: %v\n", bundle, err)
				return 1
			}
			return 0
		}
	}
}

func superviseLaunch(bundle, rbDir string, args []string, wait time.Duration) launchOutcome {
	proc, err := launchForSupervision(bundle, args)
	if err != nil {
		return launchCrashed
	}
	type waitResult struct {
		status      syscall.WaitStatus
		statusKnown bool
		err         error
	}
	waitDone := make(chan waitResult, 1)
	go func() {
		st, known, err := proc.wait()
		waitDone <- waitResult{status: st, statusKnown: known, err: err}
	}()
	stopWaiter := func() {
		if waitDone != nil {
			proc.stop()
			<-waitDone
			waitDone = nil
		}
	}

	var (
		watchedPID int
		watcher    *procWatcher
		procDone   chan procExit
	)
	stopWatcher := func() {
		if watcher != nil {
			watcher.close()
			watcher = nil
			procDone = nil
		}
	}
	defer stopWatcher()

	checkDisk := func() (pendingMarker, bool, bool) {
		cur, err := readPendingMarker(rbDir)
		if errors.Is(err, os.ErrNotExist) {
			return pendingMarker{}, false, true
		}
		if err != nil {
			return pendingMarker{}, false, false
		}
		if cur.PID > 0 && cur.PID != watchedPID {
			stopWatcher()
			watchedPID = cur.PID
			watcher = watchProcessExit(watchedPID)
			procDone = watcher.done
		}
		return cur, true, false
	}

	ticker := time.NewTicker(supervisePoll)
	defer ticker.Stop()
	timer := time.NewTimer(wait)
	defer timer.Stop()

	for {
		_, _, confirmed := checkDisk()
		if confirmed {
			stopWaiter()
			return launchConfirmed
		}
		select {
		case pe := <-procDone:
			procDone = nil
			cur, ok, confirmed := checkDisk()
			if confirmed {
				stopWaiter()
				return launchConfirmed
			}
			stopWaiter()
			if ok && cur.CleanExit {
				return launchCleanExit
			}
			if pe.known && pe.status.Exited() && pe.status.ExitStatus() == 0 {
				return launchCleanExit
			}
			return launchCrashed
		case wr := <-waitDone:
			waitDone = nil
			cur, ok, confirmed := checkDisk()
			if confirmed {
				return launchConfirmed
			}
			if ok && cur.CleanExit {
				return launchCleanExit
			}
			if wr.err == nil && wr.statusKnown && wr.status.Exited() && wr.status.ExitStatus() == 0 {
				return launchCleanExit
			}
			if wr.err == nil && procDone != nil {
				select {
				case pe := <-procDone:
					if pe.known && pe.status.Exited() && pe.status.ExitStatus() == 0 {
						return launchCleanExit
					}
				case <-time.After(kqueueGrace):
				}
			}
			return launchCrashed
		case <-timer.C:
			cur, ok, confirmed := checkDisk()
			if confirmed {
				stopWaiter()
				return launchConfirmed
			}
			stopWaiter()
			if ok && cur.CleanExit {
				return launchCleanExit
			}
			return launchStillRunning
		case <-ticker.C:
		}
	}
}

// rollbackToPrevious swaps the kept previous bundle in rbDir back into bundle, records the failed version beside bundle, removes rbDir and reopens bundle.
func rollbackToPrevious(bundle, rbDir string, m pendingMarker, args []string) error {
	prevBundle := filepath.Join(rbDir, filepath.Base(bundle))
	if err := swapBundles(prevBundle, bundle); err != nil {
		return err
	}
	if m.NewVersion != "" || m.NewBuild != "" {
		if err := writeFailedMarker(bundle, failedMarker{Version: m.NewVersion, Build: m.NewBuild}); err != nil {
			fmt.Fprintf(os.Stderr, "nsgo: update helper: recording failed version: %v\n", err)
		}
	}
	_ = os.RemoveAll(rbDir)
	return reopenBundle(bundle, args)
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}

// confirmUpdateFor removes the kept previous bundle, pending marker and any earlier failed-update marker for bundle.
func confirmUpdateFor(bundle string) {
	if bundle == "" {
		return
	}
	_ = os.RemoveAll(rollbackDir(bundle))
	_ = os.Remove(failedMarkerPath(bundle))
}

func confirmRunningUpdate() {
	confirmUpdateFor(runningBundle())
}

// markCleanExitFor marks an unconfirmed pending update as having exited cleanly so early user quits do not count as crashes.
func markCleanExitFor(bundle string) {
	if bundle == "" {
		return
	}
	rbDir := rollbackDir(bundle)
	m, err := readPendingMarker(rbDir)
	if err != nil {
		return
	}
	m.CleanExit = true
	m.InProgress = false
	_ = writePendingMarker(rbDir, m)
}

func markRunningCleanExit() {
	markCleanExitFor(runningBundle())
}

// awaitUpdateFor coordinates launch-time rollback tracking for bundle: while an active helper supervises this launch it records our PID and in-progress state; otherwise (InstallOnQuit or after the helper detached) an unconfirmed prior in-progress launch counts as a crash and rolls back once max_attempts is reached.
func awaitUpdateFor(bundle string, args []string, exitFn func(int)) bool {
	if bundle == "" {
		return false
	}
	rbDir := rollbackDir(bundle)
	m, err := readPendingMarker(rbDir)
	if err != nil {
		return false
	}
	if m.HelperPID > 0 && processAlive(m.HelperPID) {
		m.PID = os.Getpid()
		m.InProgress = true
		m.CleanExit = false
		_ = writePendingMarker(rbDir, m)
		return false
	}
	if m.InProgress && !m.CleanExit {
		m.Attempts++
		if m.Attempts >= m.MaxAttempts {
			prevBundle := filepath.Join(rbDir, filepath.Base(bundle))
			if err := verifyStaged(bundle, prevBundle); err != nil {
				fmt.Fprintf(os.Stderr, "nsgo: rollback skipped: %v\n", err)
				_ = os.RemoveAll(rbDir)
				return false
			}
			if err := rollbackToPrevious(bundle, rbDir, m, args); err != nil {
				fmt.Fprintf(os.Stderr, "nsgo: rollback failed: %v\n", err)
				return false
			}
			if exitFn != nil {
				exitFn(0)
			}
			return true
		}
	}
	m.InProgress = true
	m.CleanExit = false
	m.PID = os.Getpid()
	m.HelperPID = 0
	_ = writePendingMarker(rbDir, m)
	return false
}

func awaitRunningUpdate() {
	awaitUpdateFor(runningBundle(), os.Args[1:], os.Exit)
}
