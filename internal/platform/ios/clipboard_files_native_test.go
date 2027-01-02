//go:build ios && !tvos && nsgotest

package ios_test

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/internal/driver"
	platformios "github.com/nsgo-dev/nsgo/internal/platform/ios"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestNativeClipboardFilesScope verifies Scope.WriteClipboardFiles and
// Scope.ReadClipboardFiles end to end on the iOS Simulator, including single-
// and multi-file round-trips, directory URLs, invalid/empty input rejection,
// and keeping copied files distinct from plain text and images.
func TestNativeClipboardFilesScope(t *testing.T) {
	if platformios.OnTVForTest() {
		t.Skip("tvOS has no UIPasteboard")
	}
	dir := t.TempDir()
	first := filepath.Join(dir, "clip probe.txt")
	second := filepath.Join(dir, "ファイル#1.png")
	subDir := filepath.Join(dir, "folder")
	if err := os.WriteFile(first, []byte("hello ios clipboard"), 0o600); err != nil {
		t.Fatal(err)
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}

	var scope *core.Scope
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		scope = cx
		return core.View{}
	})
	const wait = 5 * time.Second

	writeFiles := func(paths []string) error {
		t.Helper()
		ch := make(chan error, 1)
		app.Post(func() {
			scope.WriteClipboardFiles(paths, func(err error) { ch <- err })
		})
		app.WaitUntil(wait, func() bool { return len(ch) > 0 })
		return <-ch
	}
	readFiles := func() []string {
		t.Helper()
		ch := make(chan []string, 1)
		app.Post(func() {
			scope.ReadClipboardFiles(func(uris []string) { ch <- uris })
		})
		app.WaitUntil(wait, func() bool { return len(ch) > 0 })
		return <-ch
	}

	// Single-file round-trip.
	if err := writeFiles([]string{first}); err != nil {
		t.Fatalf("WriteClipboardFiles(single) = %v", err)
	}
	gotSingle := readFiles()
	wantSingle := []string{driver.FilePathURL(first)}
	if !slices.Equal(gotSingle, wantSingle) {
		t.Fatalf("ReadClipboardFiles(single) = %v, want %v", gotSingle, wantSingle)
	}
	f, err := core.FileFromURL(gotSingle[0])
	if err != nil {
		t.Fatalf("FileFromURL(%q) = %v", gotSingle[0], err)
	}
	rc, err := f.Open()
	if err != nil {
		t.Fatalf("File.Open = %v", err)
	}
	data, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(data) != "hello ios clipboard" {
		t.Fatalf("read copied file = %q, %v", string(data), err)
	}

	// Invalid and empty inputs fail with an argument error (not CodeUnavailable)
	// and leave the existing clipboard files untouched.
	for _, bad := range [][]string{nil, {}, {"relative.txt"}, {first, "bad\x00path"}} {
		err := writeFiles(bad)
		if err == nil || core.ErrorCode(err) == core.CodeUnavailable {
			t.Errorf("WriteClipboardFiles(%q) = %v, want an argument error", bad, err)
		}
	}
	if got := readFiles(); !slices.Equal(got, wantSingle) {
		t.Errorf("invalid WriteClipboardFiles disturbed clipboard: got %v, want %v", got, wantSingle)
	}

	// Multi-file round-trip (files + directory).
	multi := []string{first, second, subDir}
	if err := writeFiles(multi); err != nil {
		t.Fatalf("WriteClipboardFiles(multi) = %v", err)
	}
	gotMulti := readFiles()
	wantMulti := []string{driver.FilePathURL(first), driver.FilePathURL(second), driver.FilePathURL(subDir)}
	if !slices.Equal(gotMulti, wantMulti) {
		t.Fatalf("ReadClipboardFiles(multi) = %v, want %v", gotMulti, wantMulti)
	}
	if _, err := core.DirectoryFromURL(gotMulti[2]); err != nil {
		t.Errorf("DirectoryFromURL(%q) = %v", gotMulti[2], err)
	}

	// Copied files are not reported as plain text or clipboard images.
	hasTextCh := make(chan bool, 1)
	textCh := make(chan string, 1)
	hasImgCh := make(chan bool, 1)
	imgCh := make(chan bool, 1)
	app.Post(func() {
		scope.HasClipboardText(func(ok bool) { hasTextCh <- ok })
		scope.ReadClipboard(func(text string) { textCh <- text })
		scope.HasClipboardImage(func(ok bool) { hasImgCh <- ok })
		scope.ReadClipboardImage(func(_ core.ClipboardImage, ok bool, err error) {
			if err != nil {
				t.Errorf("ReadClipboardImage err = %v", err)
			}
			imgCh <- ok
		})
	})
	app.WaitUntil(wait, func() bool {
		return len(hasTextCh) > 0 && len(textCh) > 0 && len(hasImgCh) > 0 && len(imgCh) > 0
	})
	if <-hasTextCh {
		t.Error("HasClipboardText = true for copied files")
	}
	if text := <-textCh; text != "" {
		t.Errorf("ReadClipboard = %q for copied files, want empty", text)
	}
	if <-hasImgCh {
		t.Error("HasClipboardImage = true for copied files")
	}
	if <-imgCh {
		t.Error("ReadClipboardImage ok = true for copied files")
	}
}
