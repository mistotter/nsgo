//go:build darwin || linux

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	isolatedSessionStopGrace = 2 * time.Second
	isolatedSessionKillWait  = 2 * time.Second
	isolatedSessionPoll      = 20 * time.Millisecond
)

// runIsolatedSessionCommand runs name with args in a session of its own so any
// child started in another process group (such as /usr/bin/log stream spawned
// by Xcode's ContentDelivery.framework under altool) stays in that session.
// Whether the command passes, fails or is cancelled, every remaining process in
// that session is ended before the command is reaped.
func runIsolatedSessionCommand(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}

	pid := cmd.Process.Pid
	sid := pid
	exited := make(chan error, 1)
	go func() { exited <- waitBrowserExit(pid) }()

	var (
		cancelled bool
		watchErr  error
	)
	select {
	case watchErr = <-exited:
		if watchErr != nil {
			return waitIsolatedSessionFallback(ctx, cmd, sid, pid)
		}
		// pid has exited but is unreaped, so sid cannot be reused while we
		// stop any remaining members of the session.
		terminateSession(sid, pid, isolatedSessionStopGrace)
	case <-ctx.Done():
		cancelled = true
		deadline := time.Now().Add(isolatedSessionStopGrace)
		signalSession(sid, 0, syscall.SIGTERM)
		_ = syscall.Kill(pid, syscall.SIGTERM)

		timer := time.NewTimer(isolatedSessionStopGrace)
		select {
		case watchErr = <-exited:
			timer.Stop()
			if watchErr != nil {
				return finishCancelledIsolatedSession(ctx, cmd, sid, pid, deadline)
			}
			terminateSession(sid, pid, time.Until(deadline))
		case <-timer.C:
			signalSession(sid, 0, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
			if watchErr = <-exited; watchErr != nil {
				return finishCancelledIsolatedSession(ctx, cmd, sid, pid, time.Time{})
			}
			terminateSession(sid, pid, 0)
		}
	}

	waitErr := cmd.Wait()
	if cancelled {
		return ctx.Err()
	}
	return waitErr
}

func waitIsolatedSessionFallback(ctx context.Context, cmd *exec.Cmd, sid, pid int) error {
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	select {
	case waitErr := <-waitDone:
		terminateSession(sid, pid, isolatedSessionStopGrace)
		return waitErr
	case <-ctx.Done():
		deadline := time.Now().Add(isolatedSessionStopGrace)
		signalSession(sid, 0, syscall.SIGTERM)
		_ = syscall.Kill(pid, syscall.SIGTERM)
		return finishCancelledIsolatedSessionWait(ctx, waitDone, sid, pid, deadline)
	}
}

func finishCancelledIsolatedSession(ctx context.Context, cmd *exec.Cmd, sid, pid int, deadline time.Time) error {
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	return finishCancelledIsolatedSessionWait(ctx, waitDone, sid, pid, deadline)
}

func finishCancelledIsolatedSessionWait(ctx context.Context, waitDone <-chan error, sid, pid int, deadline time.Time) error {
	if remaining := time.Until(deadline); remaining > 0 {
		timer := time.NewTimer(remaining)
		select {
		case <-waitDone:
			timer.Stop()
			terminateSession(sid, pid, time.Until(deadline))
			return ctx.Err()
		case <-timer.C:
		}
	}
	signalSession(sid, 0, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	terminateSession(sid, pid, 0)
	<-waitDone
	return ctx.Err()
}

func terminateSession(sid, excludePID int, grace time.Duration) {
	pids := sessionProcesses(sid, excludePID)
	if len(pids) == 0 {
		return
	}
	if grace > 0 {
		signaled := make(map[int]struct{}, len(pids))
		deadline := time.Now().Add(grace)
		for {
			for _, pid := range pids {
				if _, already := signaled[pid]; !already {
					signaled[pid] = struct{}{}
					signalSessionPID(sid, pid, syscall.SIGTERM)
				}
			}
			if !time.Now().Before(deadline) {
				break
			}
			if sleep := min(isolatedSessionPoll, time.Until(deadline)); sleep > 0 {
				time.Sleep(sleep)
			}
			pids = sessionProcesses(sid, excludePID)
			if len(pids) == 0 {
				return
			}
		}
	}
	killDeadline := time.Now().Add(isolatedSessionKillWait)
	for {
		for _, pid := range pids {
			signalSessionPID(sid, pid, syscall.SIGKILL)
		}
		if !time.Now().Before(killDeadline) {
			return
		}
		time.Sleep(isolatedSessionPoll)
		pids = sessionProcesses(sid, excludePID)
		if len(pids) == 0 {
			return
		}
	}
}

func signalSessionPID(sid, pid int, sig syscall.Signal) {
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	if gotSID, err := unix.Getsid(pid); err != nil || gotSID != sid {
		return
	}
	_ = syscall.Kill(pid, sig)
}

func signalSession(sid, excludePID int, sig syscall.Signal) {
	for _, pid := range sessionProcesses(sid, excludePID) {
		signalSessionPID(sid, pid, sig)
	}
}
