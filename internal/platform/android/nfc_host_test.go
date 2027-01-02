//go:build android || nsgoandroidhost

package android

import (
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// TestNFCWithoutTheFeature checks that a runtime built before NFC, which drops the command without an answer, has the app told.
func TestNFCWithoutTheFeature(t *testing.T) {
	var reports [][]byte
	driver.HearNFC(func(report []byte) { reports = append(reports, report) })
	defer driver.HearNFC(nil)
	s := &surface{}
	s.extendedMessages.Store(true)
	s.protocolFeatures.Store(featExtendedMessages)
	s.sendNFC([]byte{1, 0, 0, 0, 9})
	if len(reports) != 1 || string(reports[0]) != "\x01\x00\x00\x00\x09\x00\x00" {
		t.Fatalf("reports = %x, want adapter state unsupported for request 9", reports)
	}
}
