//go:build android || nsgoandroidhost

package android

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// TestCameraWithoutSupportDoesNotWriteExtCamera checks that older Android runtimes
// advertising capExtendedMessages without EXT_CAMERA (v0.6.0 pre-handshake and
// pre-camera v0.6.1 nightlies) never receive extCamera (26) on the pipe and instead
// receive synthetic ErrUnsupported camera reports (#8040).
func TestCameraWithoutSupportDoesNotWriteExtCamera(t *testing.T) {
	preCameraFeatures := featExtendedMessages |
		featBulkTransfer |
		featMultiSurface |
		featGenerationFencing |
		featProcessChannel |
		featNativeCheckpoint |
		featTextBatch |
		featClipboard |
		featAppShortcuts

	cases := []struct {
		name     string
		features uint64
	}{
		{"v0.6.0_pre_handshake", 0},
		{"v0.6.1_pre_camera_handshake", preCameraFeatures},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var reports [][]byte
			driver.HearCamera(func(report []byte) { reports = append(reports, report) })
			defer driver.HearCamera(nil)

			var written bytes.Buffer
			s := newSurface(nil, folderTestPipe{write: written.Write})
			s.extendedMessages.Store(true)
			s.protocolFeatures.Store(tc.features)

			listCmd := []byte{1, 0, 0, 0, 7}
			s.sendCamera(listCmd)
			startCmd := []byte{2, 0, 0, 0, 3, 0, 0, 0, 8}
			s.sendCamera(startCmd)

			if written.Len() != 0 {
				t.Fatalf("wrote %d bytes (%x) to pre-camera runtime; want 0", written.Len(), written.Bytes())
			}
			if len(reports) != 2 {
				t.Fatalf("reports = %d, want 2", len(reports))
			}
			if reports[0][0] != 1 || binary.BigEndian.Uint32(reports[0][1:5]) != 7 || reports[0][5] != 1 {
				t.Errorf("list report = %x, want repDevices req=7 errUnsupported", reports[0])
			}
			if reports[1][0] != 2 || binary.BigEndian.Uint32(reports[1][1:5]) != 3 || binary.BigEndian.Uint32(reports[1][5:9]) != 8 || reports[1][9] != 1 {
				t.Errorf("start report = %x, want repStarted stream=3 req=8 errUnsupported", reports[1])
			}
		})
	}
}

// TestCameraWithSupportWritesExtCameraAndHandlesWriteFailure checks that a runtime
// negotiating featVideoFrames receives extCamera (26) frames and that pipe write
// errors still synthesize an unsupported reply so callers do not hang.
func TestCameraWithSupportWritesExtCameraAndHandlesWriteFailure(t *testing.T) {
	var reports [][]byte
	driver.HearCamera(func(report []byte) { reports = append(reports, report) })
	defer driver.HearCamera(nil)

	var written bytes.Buffer
	s := newSurface(nil, folderTestPipe{write: written.Write})
	s.extendedMessages.Store(true)
	s.protocolFeatures.Store(featExtendedMessages | featVideoFrames)

	listCmd := []byte{1, 0, 0, 0, 42}
	s.sendCamera(listCmd)

	if len(reports) != 0 {
		t.Fatalf("unexpected synthetic reports on healthy pipe: %x", reports)
	}
	kind, payload, err := readMessage(bufio.NewReader(&written))
	if err != nil {
		t.Fatalf("readMessage: %v", err)
	}
	if kind != msgExtended || len(payload) != 1+len(listCmd) || payload[0] != extCamera || !bytes.Equal(payload[1:], listCmd) {
		t.Fatalf("wire frame = kind %d payload %x, want msgExtended + extCamera + %x", kind, payload, listCmd)
	}

	// Pipe write failure synthesizes an unsupported reply instead of hanging.
	failing := newSurface(nil, folderTestPipe{write: func([]byte) (int, error) { return 0, io.ErrClosedPipe }})
	failing.extendedMessages.Store(true)
	failing.protocolFeatures.Store(featExtendedMessages | featVideoFrames)
	failing.sendCamera(listCmd)
	if len(reports) != 1 || reports[0][0] != 1 || binary.BigEndian.Uint32(reports[0][1:5]) != 42 || reports[0][5] != 1 {
		t.Fatalf("failure reports = %x, want repDevices req=42 errUnsupported", reports)
	}
}

// TestCameraHandshakeConnection verifies that serve connects driver.ConnectCamera
// only after negotiating a runtime that supports extCamera, routes msgCameraReport
// back to driver.HearCamera, and disconnects when the pipe closes.
func TestCameraHandshakeConnection(t *testing.T) {
	writeFrame := func(w io.Writer, kind byte, payload []byte) {
		t.Helper()
		hdr := [5]byte{kind}
		binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
		if _, err := w.Write(hdr[:]); err != nil {
			t.Fatal(err)
		}
		if len(payload) > 0 {
			if _, err := w.Write(payload); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("pre_camera_handshake_leaves_camera_disconnected", func(t *testing.T) {
		driver.ConnectCamera(nil)
		t.Cleanup(func() { driver.ConnectCamera(nil) })

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		s := newSurface(inR, outW)
		s.textRPC = newTextRPC(func([]byte, time.Time) error { return nil })
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.serve(nil, Options{}, nil)
		}()

		var req writer
		writeHandshakeRequest(&req, handshakeRequest{
			ProtocolVersion:     2,
			MinSupportedVersion: 1,
			EngineID:            "pre-camera",
			Features:            featExtendedMessages | featBulkTransfer | featAppShortcuts,
		})
		writeFrame(inW, msgEngineHandshake, req.buf)

		// Wait for Go's handshake reply to confirm msgEngineHandshake was processed.
		kind, payload, err := readMessage(bufio.NewReader(outR))
		if err != nil {
			t.Fatalf("read handshake reply: %v", err)
		}
		if kind != msgExtended || len(payload) == 0 || payload[0] != extEngineHandshake {
			t.Fatalf("reply = kind %d payload %x, want extEngineHandshake", kind, payload)
		}
		// Unbuffered io.Pipe write blocks until serve finishes msgEngineHandshake and reads the next message.
		writeFrame(inW, msgDNS, make([]byte, 4))
		if driver.CameraConnected() {
			t.Fatal("driver.CameraConnected() = true for pre-camera runtime; want false")
		}
		_ = inW.Close()
		<-done
	})

	t.Run("capable_handshake_connects_and_roundtrips_camera", func(t *testing.T) {
		driver.ConnectCamera(nil)
		t.Cleanup(func() { driver.ConnectCamera(nil) })
		reportCh := make(chan []byte, 1)
		driver.HearCamera(func(report []byte) { reportCh <- report })
		t.Cleanup(func() { driver.HearCamera(nil) })

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		outReader := bufio.NewReader(outR)
		s := newSurface(inR, outW)
		s.textRPC = newTextRPC(func([]byte, time.Time) error { return nil })
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.serve(nil, Options{}, nil)
		}()

		var req writer
		writeHandshakeRequest(&req, handshakeRequest{
			ProtocolVersion:     2,
			MinSupportedVersion: 1,
			EngineID:            "capable-camera",
			Features:            featExtendedMessages | featVideoFrames,
		})
		writeFrame(inW, msgEngineHandshake, req.buf)

		kind, payload, err := readMessage(outReader)
		if err != nil {
			t.Fatalf("read handshake reply: %v", err)
		}
		if kind != msgExtended || len(payload) == 0 || payload[0] != extEngineHandshake {
			t.Fatalf("reply = kind %d payload %x, want extEngineHandshake", kind, payload)
		}
		// Unbuffered io.Pipe write blocks until serve finishes msgEngineHandshake and reads the next message.
		writeFrame(inW, msgDNS, make([]byte, 4))
		if !driver.CameraConnected() {
			t.Fatal("driver.CameraConnected() = false after capable handshake; want true")
		}

		listCmd := []byte{1, 0, 0, 0, 99}
		go driver.SendCamera(listCmd)
		kind, payload, err = readMessage(outReader)
		if err != nil {
			t.Fatalf("read extCamera: %v", err)
		}
		if kind != msgExtended || len(payload) != 1+len(listCmd) || payload[0] != extCamera || !bytes.Equal(payload[1:], listCmd) {
			t.Fatalf("camera frame = kind %d payload %x, want extCamera + %x", kind, payload, listCmd)
		}

		rep := []byte{1, 0, 0, 0, 99, 0, 0, 0, 0, 0, 0, 0, 0, 0}
		writeFrame(inW, msgCameraReport, rep)
		if got := <-reportCh; !bytes.Equal(got, rep) {
			t.Fatalf("camera report = %x, want %x", got, rep)
		}

		_ = inW.Close()
		<-done
		if driver.CameraConnected() {
			t.Fatal("driver.CameraConnected() = true after serve exited; want false")
		}
	})
}
