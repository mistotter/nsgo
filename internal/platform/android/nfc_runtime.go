//go:build android || nsgoandroidhost

package android

import "github.com/nsgo-dev/nsgo/internal/driver"

// sendNFC hands package nfc's command to the runtime, and answers it as unsupported where the runtime does not read it, as one built before NFC drops it without an answer.
func (s *surface) sendNFC(msg []byte) {
	if s.protocolFeatures.Load()&featNFC != 0 &&
		s.sendExtended(extNFC, func(w *writer) { w.buf = append(w.buf, msg...) }) == nil {
		return
	}
	if reply := nfcUnavailableReply(msg); len(reply) > 0 {
		driver.ReportNFC(reply)
	}
}
