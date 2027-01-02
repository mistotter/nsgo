//go:build darwin || linux

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	altoolStubBinEnv          = "NSGO_TEST_ALTOOL_STUB_BIN"
	altoolStubModeEnv         = "NSGO_TEST_ALTOOL_STUB_MODE"
	altoolParentActionEnv     = "NSGO_TEST_ALTOOL_PARENT_ACTION"
	altoolParentInfoEnv       = "NSGO_TEST_ALTOOL_PARENT_INFO"
	altoolChildInfoEnv        = "NSGO_TEST_ALTOOL_CHILD_INFO"
	altoolParentIgnoreTermEnv = "NSGO_TEST_ALTOOL_PARENT_IGNORE_TERM"
	altoolChildIgnoreTermEnv  = "NSGO_TEST_ALTOOL_CHILD_IGNORE_TERM"
	altoolChildInheritStdio   = "NSGO_TEST_ALTOOL_CHILD_INHERIT_STDIO"
	altoolInterruptOwnerEnv   = "NSGO_TEST_ALTOOL_INTERRUPT_OWNER"
)

type stubProcInfo struct {
	pid  int
	pgid int
	sid  int
}

func writeStubProcInfo(path string, info stubProcInfo) error {
	tmp := path + ".tmp"
	data := fmt.Sprintf("%d %d %d\n", info.pid, info.pgid, info.sid)
	if err := os.WriteFile(tmp, []byte(data), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readStubProcInfo(path string) (stubProcInfo, bool) {
	data, err := os.ReadFile(path)
	if err != nil || !strings.HasSuffix(string(data), "\n") {
		return stubProcInfo{}, false
	}
	var info stubProcInfo
	if _, err := fmt.Sscan(string(data), &info.pid, &info.pgid, &info.sid); err != nil || info.pid <= 0 {
		return stubProcInfo{}, false
	}
	return info, true
}

func currentStubProcInfo() stubProcInfo {
	sid, _ := unix.Getsid(0)
	return stubProcInfo{
		pid:  os.Getpid(),
		pgid: syscall.Getpgrp(),
		sid:  sid,
	}
}

func TestAltoolSessionStubHelper(t *testing.T) {
	mode := os.Getenv(altoolStubModeEnv)
	if mode == "" {
		return
	}
	switch mode {
	case "child":
		if os.Getenv(altoolChildIgnoreTermEnv) == "1" {
			signal.Ignore(syscall.SIGTERM)
		}
		if err := writeStubProcInfo(os.Getenv(altoolChildInfoEnv), currentStubProcInfo()); err != nil {
			os.Exit(2)
		}
		time.Sleep(10 * time.Minute)
		os.Exit(0)

	case "parent":
		if os.Getenv(altoolParentIgnoreTermEnv) == "1" {
			signal.Ignore(syscall.SIGTERM)
		}
		self, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := exec.Command(self, "-test.run=^TestAltoolSessionStubHelper$")
		// Put the child in a process group of its own while keeping the parent's
		// session, matching how Foundation's NSTask spawns /usr/bin/log stream.
		child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		child.Env = append(os.Environ(), altoolStubModeEnv+"=child")
		if os.Getenv(altoolChildInheritStdio) == "1" {
			child.Stdout = os.Stdout
			child.Stderr = os.Stderr
		}
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		// Wait until the child has recorded its own process group and session.
		childInfoPath := os.Getenv(altoolChildInfoEnv)
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, ok := readStubProcInfo(childInfoPath); ok {
				break
			}
			if time.Now().After(deadline) {
				_ = child.Process.Kill()
				os.Exit(3)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := writeStubProcInfo(os.Getenv(altoolParentInfoEnv), currentStubProcInfo()); err != nil {
			_ = child.Process.Kill()
			os.Exit(2)
		}
		switch os.Getenv(altoolParentActionEnv) {
		case "exit0":
			fmt.Println("No errors uploading.")
			os.Exit(0)
		case "exit1":
			fmt.Fprintln(os.Stderr, "Upload failed.")
			os.Exit(1)
		case "block":
			select {}
		default:
			os.Exit(4)
		}
	}
}

func installStubXcrun(t *testing.T, dir string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexec \"$NSGO_TEST_ALTOOL_STUB_BIN\" -test.run='^TestAltoolSessionStubHelper$'\n"
	xcrun := filepath.Join(dir, "xcrun")
	if err := os.WriteFile(xcrun, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(altoolStubBinEnv, self)
	t.Setenv(altoolStubModeEnv, "parent")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func newTestAppleUploaderForStub(t *testing.T, dir string) appleUploader {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "key.p8")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret}), 0o600); err != nil {
		t.Fatal(err)
	}
	return appleUploader{
		keyID:          "TESTKEY000",
		issuer:         "test-issuer",
		keyFile:        keyFile,
		removeKeyFiles: func() {},
	}
}

func waitForPIDGone(ctx context.Context, pid int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("process %d is still alive (kill(0) = %v)", pid, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestPublishAppleCleansUpOrphanInOtherProcessGroup(t *testing.T) {
	// Keep an unrelated process running in our own session so we verify cleanup
	// never touches processes outside altool's session.
	unrelated := exec.Command("sleep", "600")
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unrelated.Process.Kill()
		_ = unrelated.Wait()
	})

	cases := []struct {
		name            string
		action          string
		childIgnoreTerm bool
		inheritStdio    bool
		wantErr         bool
	}{
		{name: "upload succeeds", action: "exit0"},
		{name: "upload fails", action: "exit1", wantErr: true},
		{name: "orphan holds stdio open", action: "exit0", inheritStdio: true},
		{name: "orphan ignores SIGTERM", action: "exit0", childIgnoreTerm: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			installStubXcrun(t, dir)
			parentInfoPath := filepath.Join(dir, "parent-info")
			childInfoPath := filepath.Join(dir, "child-info")
			t.Setenv(altoolParentActionEnv, tc.action)
			t.Setenv(altoolParentInfoEnv, parentInfoPath)
			t.Setenv(altoolChildInfoEnv, childInfoPath)
			t.Setenv(altoolParentIgnoreTermEnv, "0")
			if tc.childIgnoreTerm {
				t.Setenv(altoolChildIgnoreTermEnv, "1")
			} else {
				t.Setenv(altoolChildIgnoreTermEnv, "0")
			}
			if tc.inheritStdio {
				t.Setenv(altoolChildInheritStdio, "1")
			} else {
				t.Setenv(altoolChildInheritStdio, "0")
			}

			u := newTestAppleUploaderForStub(t, dir)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			err := u.uploadPackage(ctx, "Example.ipa", appleUpload{
				bundle:   "dev.nsgo.example",
				version:  "1.0.0",
				build:    "1",
				platform: "IOS",
			})

			parentInfo, ok := readStubProcInfo(parentInfoPath)
			if !ok {
				t.Fatalf("missing parent info after uploadPackage (err=%v)", err)
			}
			childInfo, ok := readStubProcInfo(childInfoPath)
			if !ok {
				t.Fatalf("missing child info after uploadPackage (err=%v)", err)
			}
			t.Cleanup(func() {
				_ = syscall.Kill(childInfo.pid, syscall.SIGKILL)
				_ = syscall.Kill(parentInfo.pid, syscall.SIGKILL)
			})

			if tc.wantErr {
				if err == nil {
					t.Fatal("uploadPackage() = nil, want error")
				}
			} else if err != nil {
				t.Fatalf("uploadPackage() = %v, want nil", err)
			}

			if childInfo.pgid == parentInfo.pgid {
				t.Fatalf("stub child pgid %d equals parent pgid %d; test must isolate child pgid", childInfo.pgid, parentInfo.pgid)
			}
			if parentInfo.sid != parentInfo.pid {
				t.Errorf("altool sid = %d, want its own session %d", parentInfo.sid, parentInfo.pid)
			}
			if childInfo.sid != parentInfo.sid {
				t.Errorf("child sid = %d, want altool session %d", childInfo.sid, parentInfo.sid)
			}
			if err := waitForPIDGone(t.Context(), childInfo.pid, 500*time.Millisecond); err != nil {
				t.Fatalf("orphan child in another process group survived upload: %v", err)
			}
			if err := syscall.Kill(unrelated.Process.Pid, 0); err != nil {
				t.Fatalf("unrelated process %d was affected by cleanup: %v", unrelated.Process.Pid, err)
			}
		})
	}
}

func TestPublishAppleInterruptEndsAltoolAndChildren(t *testing.T) {
	if os.Getenv(altoolInterruptOwnerEnv) == "1" {
		// Mirror main.go's signal-cancelled command context.
		ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
		defer stop()

		dir := t.TempDir()
		u := newTestAppleUploaderForStub(t, dir)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps":
				fmt.Fprint(w, `{"data":[{"id":"1234","attributes":{"bundleId":"dev.nsgo.example"}}]}`)
			case "/v1/builds":
				fmt.Fprint(w, `{"data":[]}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		u.store = &appStoreClient{
			baseURL:    srv.URL,
			httpClient: srv.Client(),
			tokenFunc:  func(context.Context) (string, error) { return "test.jwt.sig", nil },
		}

		err := u.publish(ctx, "Example.ipa", appleUpload{
			bundle:   "dev.nsgo.example",
			version:  "1.0.0",
			build:    "1",
			platform: "IOS",
		})
		if err != nil && ctx.Err() == nil {
			t.Fatalf("unexpected non-cancellation error: %v", err)
		}
		return
	}

	unrelated := exec.Command("sleep", "600")
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unrelated.Process.Kill()
		_ = unrelated.Wait()
	})

	for _, tc := range []struct {
		name       string
		ignoreTerm bool
	}{
		{name: "clean SIGTERM", ignoreTerm: false},
		{name: "ignores SIGTERM", ignoreTerm: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nexec \"$NSGO_TEST_ALTOOL_STUB_BIN\" -test.run='^TestAltoolSessionStubHelper$'\n"
			if err := os.WriteFile(filepath.Join(dir, "xcrun"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			parentInfoPath := filepath.Join(dir, "parent-info")
			childInfoPath := filepath.Join(dir, "child-info")
			ignore := "0"
			if tc.ignoreTerm {
				ignore = "1"
			}

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			owner := exec.CommandContext(ctx, self, "-test.run=^TestPublishAppleInterruptEndsAltoolAndChildren$")
			// Put the owner in its own process group so sending SIGINT to its
			// group mimics terminal Ctrl-C: altool in its own session does not
			// receive it directly, so the owner must end altool and its child.
			owner.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			owner.Env = append(os.Environ(),
				altoolInterruptOwnerEnv+"=1",
				altoolStubBinEnv+"="+self,
				altoolStubModeEnv+"=parent",
				altoolParentActionEnv+"=block",
				altoolParentInfoEnv+"="+parentInfoPath,
				altoolChildInfoEnv+"="+childInfoPath,
				altoolParentIgnoreTermEnv+"="+ignore,
				altoolChildIgnoreTermEnv+"="+ignore,
				altoolChildInheritStdio+"=0",
				"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
			)
			owner.Stdout, owner.Stderr = os.Stdout, os.Stderr
			if err := owner.Start(); err != nil {
				t.Fatal(err)
			}
			ownerDone := make(chan struct{})
			var ownerErr error
			go func() {
				ownerErr = owner.Wait()
				close(ownerDone)
			}()
			t.Cleanup(func() {
				_ = syscall.Kill(-owner.Process.Pid, syscall.SIGKILL)
				<-ownerDone
			})

			var parentInfo, childInfo stubProcInfo
			deadline := time.Now().Add(10 * time.Second)
			for {
				pInfo, pOK := readStubProcInfo(parentInfoPath)
				cInfo, cOK := readStubProcInfo(childInfoPath)
				if pOK && cOK {
					parentInfo, childInfo = pInfo, cInfo
					break
				}
				select {
				case <-ownerDone:
					t.Fatalf("owner exited before stub started: %v", ownerErr)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("timed out waiting for stub xcrun and child to start")
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Cleanup(func() {
				_ = syscall.Kill(childInfo.pid, syscall.SIGKILL)
				_ = syscall.Kill(parentInfo.pid, syscall.SIGKILL)
			})

			if childInfo.pgid == parentInfo.pgid {
				t.Fatalf("child pgid %d equals parent pgid %d", childInfo.pgid, parentInfo.pgid)
			}
			if parentInfo.sid != parentInfo.pid {
				t.Errorf("altool sid = %d, want its own session %d", parentInfo.sid, parentInfo.pid)
			}
			if childInfo.sid != parentInfo.sid {
				t.Errorf("child sid = %d, want altool session %d", childInfo.sid, parentInfo.sid)
			}

			// Simulate Ctrl-C to nsgo publish's process group.
			if err := syscall.Kill(-owner.Process.Pid, syscall.SIGINT); err != nil {
				t.Fatalf("sending SIGINT to owner process group %d: %v", owner.Process.Pid, err)
			}

			select {
			case <-ownerDone:
				if ownerErr != nil {
					t.Fatalf("owner exited with %v after SIGINT, want clean exit", ownerErr)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("owner did not exit after SIGINT")
			}

			if err := waitForPIDGone(t.Context(), parentInfo.pid, 500*time.Millisecond); err != nil {
				t.Fatalf("altool process %d survived interrupt: %v", parentInfo.pid, err)
			}
			if err := waitForPIDGone(t.Context(), childInfo.pid, 500*time.Millisecond); err != nil {
				t.Fatalf("child process %d survived interrupt: %v", childInfo.pid, err)
			}
			if err := syscall.Kill(unrelated.Process.Pid, 0); err != nil {
				t.Fatalf("unrelated process %d was affected: %v", unrelated.Process.Pid, err)
			}
		})
	}
}
