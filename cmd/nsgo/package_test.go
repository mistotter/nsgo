package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A package holds its programs executable, on Windows too, which keeps no such permission.
func TestWriteIPAKeepsProgramsExecutable(t *testing.T) {
	app := filepath.Join(t.TempDir(), "Example.app")
	for name, file := range map[string]struct {
		data []byte
		mode os.FileMode
	}{
		"Example":                       {nativeMachO(true), 0o755},
		"PlugIns/Share.appex/Share":     {nativeMachO(true), 0o755},
		"PlugIns/Share.appex/note.json": {[]byte("{}"), 0o644},
	} {
		path := filepath.Join(app, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, file.data, file.mode); err != nil {
			t.Fatal(err)
		}
	}
	want := 3
	if err := os.Symlink("Example", filepath.Join(app, "Link")); err == nil { // which Windows may refuse
		want++
	}
	ipa := filepath.Join(t.TempDir(), "Example.ipa")
	if err := writeIPA(app, ipa); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(ipa)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	files := 0
	for _, f := range z.File {
		if f.Mode().IsDir() {
			continue
		}
		files++
		if link := strings.HasSuffix(f.Name, "/Link"); link != (f.Mode()&os.ModeSymlink != 0) {
			t.Errorf("%s has the mode %v", f.Name, f.Mode())
		} else if link {
			continue
		}
		if program := !strings.HasSuffix(f.Name, ".json"); (f.Mode()&0o111 != 0) != program {
			t.Errorf("%s has the mode %v", f.Name, f.Mode())
		}
	}
	if files != want {
		t.Errorf("the package holds %d files, want %d", files, want)
	}
}

func TestProfilesSignTheirBundleIDs(t *testing.T) {
	for _, c := range []struct {
		appID, id string
		allows    bool
		signed    string
	}{
		{"ABCDE12345.com.example.app", "com.example.app", true, "ABCDE12345.com.example.app"},
		{"ABCDE12345.com.example.app", "com.example.other", false, ""},
		{"ABCDE12345.*", "com.example.app", true, "ABCDE12345.com.example.app"},
		{"ABCDE12345.com.example.*", "com.example.app", true, "ABCDE12345.com.example.app"},
		{"ABCDE12345.com.other.*", "com.example.app", false, ""},
		{"", "com.example.app", false, ""},
	} {
		if got := profileAllows(c.appID, c.id); got != c.allows {
			t.Errorf("profileAllows(%q, %q) = %v", c.appID, c.id, got)
		}
		if c.allows {
			if got := signedAppID(c.appID, c.id); got != c.signed {
				t.Errorf("signedAppID(%q, %q) = %q, want %q", c.appID, c.id, got, c.signed)
			}
		}
	}
}

func TestPropertyListsRoundTrip(t *testing.T) {
	v := map[string]any{"application-identifier": "T.a.b", "get-task-allow": true,
		"keychain-access-groups": []any{"T.*"}, "n": int64(3), "d": []byte{1, 2, 3}}
	got, err := decodePlist(encodePlist(v))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, v) {
		t.Fatalf("round trip gave %#v", got)
	}
}

// A published site names its files by their content, keeps its page and
// manifest, and its page names them.
func TestWebReleasesNameFilesByContent(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644)
	}
	write("resources/fonts/a.ttf", "font")
	p := &project{Dir: dir, Name: "Site", ID: "dev.example.site"}
	got, err := copyHashedResources(p, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	name, ok := got["fonts/a.ttf"]
	if !ok || !hashed.MatchString("/"+name) {
		t.Fatalf("resources went to %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "out", filepath.FromSlash(name))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "out", resourcesDir)); !os.IsNotExist(err) {
		t.Fatal("the site still has a resources directory")
	}
	wasm := hashedName("app.wasm", []byte("wasm"))
	if !hashed.MatchString("/"+wasm) || hashedName("app.wasm", []byte("wasm2")) == wasm {
		t.Fatalf("hashed name %q", wasm)
	}
	if hashed.MatchString("/index.html") || hashed.MatchString("/manifest.webmanifest") {
		t.Fatal("the page or manifest would be cached for good")
	}
}

func TestSimulatorsArePickedByName(t *testing.T) {
	sims, err := parseSimulators(iOS, []byte(`{"devices": {
		"com.apple.CoreSimulator.SimRuntime.tvOS-27-0": [{"udid": "T", "name": "Apple TV 4K (3rd generation)", "state": "Booted"}],
		"com.apple.CoreSimulator.SimRuntime.iOS-17-5": [{"udid": "A", "name": "iPhone 15", "state": "Shutdown"}],
		"com.apple.CoreSimulator.SimRuntime.iOS-18-2": [{"udid": "B", "name": "iPhone 16", "state": "Shutdown"},
			{"udid": "C", "name": "iPad Air", "state": "Booted"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	for wanted, udid := range map[string]string{"": "C", "iphone 15": "A", "B": "B", "iPad Air": "C"} {
		s, err := pickSimulator(iOS, iOS.device, sims, wanted)
		if err != nil || s.UDID != udid {
			t.Errorf("pick %q = %v, %v; want %s", wanted, s, err, udid)
		}
	}
	if _, err := pickSimulator(iOS, iOS.device, sims, "Vision"); err == nil {
		t.Error("an unknown name picked a simulator")
	}
}

func TestTVSimulatorsArePickedApart(t *testing.T) {
	data := []byte(`{"devices": {
		"com.apple.CoreSimulator.SimRuntime.iOS-27-0": [{"udid": "P", "name": "iPhone 18 Pro", "state": "Booted"}],
		"com.apple.CoreSimulator.SimRuntime.tvOS-26-0": [{"udid": "A", "name": "Apple TV", "state": "Shutdown"}],
		"com.apple.CoreSimulator.SimRuntime.tvOS-27-0": [{"udid": "B", "name": "Apple TV 4K (3rd generation)", "state": "Shutdown"}]}}`)
	sims, err := parseSimulators(tvOS, data)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := pickSimulator(tvOS, tvOS.device, sims, ""); err != nil || s.UDID != "B" {
		t.Errorf("pick an Apple TV = %v, %v; want the newest, B", s, err)
	}
	if _, err := pickSimulator(tvOS, tvOS.device, sims, "iPhone 18 Pro"); err == nil {
		t.Error("an iPhone was picked as an Apple TV")
	}
}

func TestIdentityAloneLeavesIOSUnsigned(t *testing.T) {
	p := &project{Sign: signing{Identity: "Apple Development: someone"}}
	if err := signForStore(t.Context(), p, iOS, t.TempDir()); err != nil {
		t.Fatal(err)
	}
}
