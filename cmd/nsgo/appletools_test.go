package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/cmd/nsgo/apk"
)

// Signing off a Mac refuses what a keychain would not sign with, and takes the chain the .p12 holds.
func TestAppleKeyOffMac(t *testing.T) {
	file := filepath.Join("apk", "testdata", "chain.p12")
	t.Setenv(appleCertEnv, file)
	t.Setenv(appleCertPasswordEnv, "secret123")
	key, err := appleSigningKey("NSGo Test Signing")
	if err != nil {
		t.Fatal(err)
	}
	if len(key.Chain) != 2 || key.Chain[1].Subject.CommonName != "NSGo Test Root" {
		t.Errorf("the key has a chain of %d", len(key.Chain))
	}

	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	read, err := apk.ReadKeystore(data, "secret123", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checkAppleKey(read, read.Cert.NotAfter.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "expired on") {
		t.Errorf("an expired certificate: %v", err)
	}
	if _, err := checkAppleKey(read, read.Cert.NotBefore.Add(-time.Hour)); err == nil || !strings.Contains(err.Error(), "valid only from") {
		t.Errorf("a certificate not valid yet: %v", err)
	}
	read.Others = nil
	if _, err := checkAppleKey(read, time.Now()); err == nil || !strings.Contains(err.Error(), `from "NSGo Test CA"`) {
		t.Errorf("a certificate without its chain: %v", err)
	}
	private, cert := testSelfSignedCert(t, "Self Signed", 1)
	if _, err := checkAppleKey(&apk.Key{Private: private, Cert: cert}, time.Now()); err != nil {
		t.Errorf("a self-signed certificate, which has no chain: %v", err)
	}
}
