package nfc

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

func TestSelectAIDAPDU(t *testing.T) {
	apdu, err := SelectAIDAPDU("F04352594348494301")
	if err != nil {
		t.Fatalf("SelectAIDAPDU: %v", err)
	}
	want, _ := hex.DecodeString("00A4040009F0435259434849430100")
	if !bytes.Equal(apdu, want) {
		t.Fatalf("SelectAIDAPDU = %X, want %X", apdu, want)
	}
	if _, err := SelectAIDAPDU("1234"); err == nil {
		t.Fatal("expected error for short AID")
	}
}

func TestAndroidWireCodecs(t *testing.T) {
	cmd := encodeAndroidStartHCECmd(42, []string{"F04352594348494301"})
	if cmd[0] != androidNFCCmdStartHCE {
		t.Fatalf("op = %d, want %d", cmd[0], androidNFCCmdStartHCE)
	}
	tr := encodeAndroidTransceiveCmd(7, 9, []byte{0x00, 0xA4})
	if tr[0] != androidNFCCmdTransceive || len(tr) != 15 {
		t.Fatalf("transceive len = %d, want 15", len(tr))
	}
}

func TestHostEmulationRefusesBadAIDs(t *testing.T) {
	for _, aid := range []string{"", "1234", "F00102030405060", "not hex at all", "F0010203040506070809101112131415FF"} {
		if s, err := StartHostEmulation(nil, HostOptions{AIDs: []string{aid}}); s != nil || err == nil || errors.Is(err, ErrUnsupported) {
			t.Errorf("StartHostEmulation(%q) = %v, %v", aid, s, err)
		}
	}
}

func TestReportLengthsAreBounded(t *testing.T) {
	r := androidNFCReader{b: []byte{0xFF, 0xFF, 0xFF, 0xFF, 1}}
	if b, ok := r.bytes(); ok {
		t.Errorf("read %d bytes of a report that holds one", len(b))
	}
}
