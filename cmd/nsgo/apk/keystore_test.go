package apk

import (
	"os"
	"strings"
	"testing"
)

// The keystores in testdata were made by OpenSSL (legacy: RC2 and 3DES;
// modern: PBES2 with AES-256; chain: as modern, with the two certificates above its own) and keytool (PKCS#12, and JKS with a key
// password of its own), all with the store password secret123.
func TestKeystoresGiveTheirSigningKey(t *testing.T) {
	for _, c := range []struct {
		file, alias, keyPassword, subject string
	}{
		{"legacy.p12", "release", "", "NSGo Test"},
		{"modern.p12", "", "", "NSGo Test"},
		{"chain.p12", "", "", "NSGo Test Signing"},
		{"keytool.p12", "upload", "", "NSGo P12"},
		{"keytool.jks", "upload", "keypass9", "NSGo JKS"},
	} {
		data, err := os.ReadFile("testdata/" + c.file)
		if err != nil {
			t.Fatal(err)
		}
		key, err := ReadKeystore(data, "secret123", c.alias, c.keyPassword)
		if err != nil {
			t.Errorf("%s: %v", c.file, err)
			continue
		}
		if !key.Private.PublicKey.Equal(key.Cert.PublicKey) {
			t.Errorf("%s: the certificate is not the key's", c.file)
		}
		if key.Cert.Subject.CommonName != c.subject {
			t.Errorf("%s: certificate for %q", c.file, key.Cert.Subject.CommonName)
		}
	}
	data, _ := os.ReadFile("testdata/chain.p12")
	if key, err := ReadKeystore(data, "secret123", "", ""); err != nil || len(key.Others) != 2 ||
		key.Others[0].Subject.CommonName != "NSGo Test CA" || key.Others[1].Subject.CommonName != "NSGo Test Root" {
		t.Errorf("a keystore with a chain gives %+v, %v", key, err)
	}
	data, _ = os.ReadFile("testdata/modern.p12")
	if _, err := ReadKeystore(data, "wrong", "", ""); err == nil || !strings.Contains(err.Error(), "password") {
		t.Errorf("a wrong password gives %v", err)
	}
	data, _ = os.ReadFile("testdata/keytool.jks")
	if _, err := ReadKeystore(data, "secret123", "other", "keypass9"); err == nil || !strings.Contains(err.Error(), "upload") {
		t.Errorf("a missing alias gives %v", err)
	}
}
