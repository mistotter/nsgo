//go:build (android || nsgoandroidhost) && !nsgotui

package nfc

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// connectRuntime stands in for the Android runtime: it hands each command to answer and reports what that returns.
func connectRuntime(t *testing.T, answer func(cmd []byte) []byte) {
	t.Helper()
	driver.ConnectNFC(func(cmd []byte) {
		if reply := answer(cmd); reply != nil {
			driver.ReportNFC(reply)
		}
	})
	t.Cleanup(func() { driver.ConnectNFC(nil) })
}

func TestReaderTransceives(t *testing.T) {
	var closedTag uint32
	connectRuntime(t, func(cmd []byte) []byte {
		switch cmd[0] {
		case androidNFCCmdStartReader:
			out := append([]byte{androidNFCRepTagDiscovered}, cmd[1:5]...)
			out = binary.BigEndian.AppendUint32(out, 7)
			return binary.BigEndian.AppendUint32(out, 4)
		case androidNFCCmdTransceive:
			out := append([]byte{androidNFCRepTransceive}, cmd[1:9]...)
			out = append(out, androidNFCErrOK, 0, 0, 0, 0, 0, 0, 0, 2)
			return append(out, 0x90, 0x00)
		case androidNFCCmdCloseTag:
			closedTag = binary.BigEndian.Uint32(cmd[1:5])
		}
		return nil
	})
	var tag *IsoDepTag
	s, err := StartReader(nil, ReaderOptions{OnTag: func(found *IsoDepTag) { tag = found }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if tag == nil {
		t.Fatal("no tag")
	}
	if resp, err := tag.Transceive(t.Context(), []byte{0, 0xA4}); err != nil || string(resp) != "\x90\x00" {
		t.Errorf("Transceive = %x, %v", resp, err)
	}
	if _, err := tag.Transceive(t.Context(), make([]byte, 5)); err == nil {
		t.Error("an APDU over the tag's limit was sent")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := tag.Transceive(canceled, []byte{0}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled Transceive = %v", err)
	}
	tag.Close()
	if closedTag != 7 {
		t.Errorf("closed tag %d, want 7", closedTag)
	}
	if _, err := tag.Transceive(t.Context(), []byte{0}); !errors.Is(err, ErrClosed) {
		t.Errorf("Transceive after Close = %v, want ErrClosed", err)
	}
}

func TestHostEmulationAnswersOnce(t *testing.T) {
	var session uint32
	var aids string
	var replies [][]byte
	connectRuntime(t, func(cmd []byte) []byte {
		switch cmd[0] {
		case androidNFCCmdStartHCE:
			session, aids = binary.BigEndian.Uint32(cmd[1:5]), string(cmd[9:])
		case androidNFCCmdHCEReply:
			replies = append(replies, cmd)
		}
		return nil
	})
	s, err := StartHostEmulation(nil, HostOptions{AIDs: []string{"f0010203040506"}, OnAPDU: func(_ []byte, reply func([]byte)) {
		reply([]byte{0x90, 0})
		reply([]byte{0x6F, 0})
	}})
	if err != nil {
		t.Fatal(err)
	}
	if aids != "F0010203040506" {
		t.Errorf("AID sent = %q", aids)
	}
	command := binary.BigEndian.AppendUint32([]byte{androidNFCRepHCECommand}, session)
	command = append(command, 0, 0, 0, 3, 0, 0, 0, 1, 0xB0)
	driver.ReportNFC(command)
	s.Close()
	driver.ReportNFC(command)
	want := []string{"\x09\x00\x00\x00\x03\x00\x00\x00\x02\x90\x00", "\x09\x00\x00\x00\x03\x00\x00\x00\x02\x69\x85"}
	if len(replies) != 2 || string(replies[0]) != want[0] || string(replies[1]) != want[1] {
		t.Errorf("replies = %x, want %x", replies, want)
	}
}
