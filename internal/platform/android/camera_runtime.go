//go:build android || nsgoandroidhost

package android

import "github.com/nsgo-dev/nsgo/internal/driver"

// supportsCamera reports whether the connected Android runtime reads extCamera (26).
// extCamera predates its own handshake feature bit: every prebuilt runtime that
// includes CameraStream and Protocol.EXT_CAMERA (starting with v0.7.0) negotiates
// featVideoFrames in ENGINE_HANDSHAKE, whereas older runtimes (v0.6.0 and
// pre-camera v0.6.1 nightlies) advertise capExtendedMessages without EXT_CAMERA
// and terminate the pipe with "unexpected extended message kind 26".
func (s *surface) supportsCamera() bool {
	return s.protocolFeatures.Load()&featVideoFrames != 0
}

// sendCamera hands package camera's command to the runtime, and answers it as
// unsupported where the runtime lacks extCamera or writing fails, so older
// runtimes never abort the pipe on an unknown extended kind and callers never
// hang waiting for a reply.
func (s *surface) sendCamera(msg []byte) {
	if s.supportsCamera() &&
		s.sendExtended(extCamera, func(w *writer) { w.buf = append(w.buf, msg...) }) == nil {
		return
	}
	if reply := cameraUnavailableReply(msg); len(reply) > 0 {
		driver.ReportCamera(reply)
	}
}
