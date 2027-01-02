package macpkg

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/cmd/nsgo/authenticode"
	"github.com/nsgo-dev/nsgo/cmd/nsgo/plist"
)

// writeApp makes an app bundle with what a package records of each kind of file.
func writeApp(t *testing.T) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), "Example.app")
	info := plist.Encode(map[string]any{
		"CFBundleIdentifier": "dev.nsgo.example", "CFBundleShortVersionString": "1.2.3", "CFBundleVersion": "42",
		"CFBundleName": "A & B", "CFBundleExecutable": "Example", "CFBundlePackageType": "APPL", "LSMinimumSystemVersion": "13.0",
	})
	program := make([]byte, 64)
	binary.LittleEndian.PutUint32(program, magic64)
	binary.LittleEndian.PutUint32(program[4:], cpuARM)
	nested := "Contents/PlugIns/W.appex/Contents/"
	files := map[string][]byte{
		"Contents/Info.plist": info, "Contents/MacOS/Example": program,
		"Contents/Frameworks/F.framework/Versions/A/F": []byte("hi\n"), nested + "Info.plist": []byte("nested"),
	}
	for i := range 600 { // more than a leaf of the bill's tree holds
		files[fmt.Sprintf("Contents/Resources/many/%d", i)] = fmt.Append(nil, i)
	}
	for name, data := range files {
		file := filepath.Join(app, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if strings.Contains(name, "/MacOS/") {
			mode = 0o755
		}
		if err := os.WriteFile(file, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS != "windows" { // where links need a right of their own
		if err := os.Symlink("A", filepath.Join(app, "Contents/Frameworks/F.framework/Versions/Current")); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func testIdentity(t *testing.T) *authenticode.Key {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Installer (TEAM)"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	raw, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if cert, err = x509.ParseCertificate(raw); err != nil {
		t.Fatal(err)
	}
	return &authenticode.Key{Private: key, Cert: cert}
}

func TestWriteAndRead(t *testing.T) {
	app := writeApp(t)
	for _, o := range []Options{{}, {Identity: testIdentity(t)}} {
		out := filepath.Join(t.TempDir(), "Example.pkg")
		if err := Write(out, app, o); err != nil {
			t.Fatal(err)
		}
		got, err := AppInfo(out)
		if err != nil {
			t.Fatal(err)
		}
		if want, _ := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); !bytes.Equal(got, want) {
			t.Errorf("AppInfo = %q", got)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(out), ".*")); len(left) > 0 {
			t.Errorf("left %v behind", left)
		}
		if runtime.GOOS != "darwin" {
			continue
		}
		// Apple's own tools read all of it.
		dir := filepath.Join(t.TempDir(), "x")
		if text, err := exec.Command("pkgutil", "--expand-full", out, dir).CombinedOutput(); err != nil {
			t.Fatalf("pkgutil: %v\n%s", err, text)
		}
		if text, err := exec.Command("diff", "-r", app, filepath.Join(dir, "dev.nsgo.example.pkg", "Payload", "Example.app")).CombinedOutput(); err != nil {
			t.Errorf("the payload differs: %v\n%s", err, text)
		}
		text, err := exec.Command("lsbom", "-s", filepath.Join(dir, "dev.nsgo.example.pkg", "Bom")).CombinedOutput()
		if entries, _ := readEntries(app); err != nil || bytes.Count(text, []byte("\n")) != len(entries) {
			t.Errorf("lsbom lists %d of %d paths: %v", bytes.Count(text, []byte("\n")), len(entries), err)
		}
		text, _ = exec.Command("pkgutil", "--check-signature", out).CombinedOutput()
		if want := map[bool]string{false: "no signature", true: "untrusted"}[o.Identity != nil]; !strings.Contains(string(text), want) {
			t.Errorf("pkgutil --check-signature: %s", text)
		}
	}
}

// packed makes a package of one component that holds the app and, as productbuild adds them for an app with extended attributes, a file of those beside it.
func packed(t *testing.T, payloadName string) string {
	t.Helper()
	entries, err := readEntries(writeApp(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	attributes := filepath.Join(dir, "attributes")
	if err := os.WriteFile(attributes, []byte("note"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries = append(entries, &entry{id: len(entries) + 1, path: "./._Example.app", source: attributes, mode: typeFile | 0o644, size: 4})
	payload, err := os.Create(filepath.Join(dir, "payload"))
	if err != nil {
		t.Fatal(err)
	}
	defer payload.Close()
	if err := writePayload(payload, entries); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "Example.pkg")
	if err := writeArchive(out, []file{{path: "dev.nsgo.example.pkg/" + payloadName, from: payload}}, Options{}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAppInfoSkipsAttributes(t *testing.T) {
	info, err := AppInfo(packed(t, "Payload"))
	if err != nil || !bytes.Contains(info, []byte("dev.nsgo.example")) {
		t.Errorf("AppInfo = %q, %v", info, err)
	}
}

func TestAppInfoLeavesLargePayloads(t *testing.T) {
	if _, err := AppInfo(packed(t, "LargeSegmentedPayload")); !errors.Is(err, ErrCompression) {
		t.Errorf("error = %v", err)
	}
}

func TestPosixSum(t *testing.T) {
	// What cksum prints for it.
	var s posixSum
	io.WriteString(&s, "123456789")
	if s.sum() != 930766865 {
		t.Errorf("cksum = %d", s.sum())
	}
}

func TestAppInfoRejectsOtherFiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.pkg")
	for _, data := range []string{"", "xar!", "PK\x03\x04 something that is no package"} {
		if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := AppInfo(file); err == nil {
			t.Errorf("read %q", data)
		}
	}
}
