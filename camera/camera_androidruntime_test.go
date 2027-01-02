//go:build (android || nsgoandroidhost) && !nsgotui

package camera

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestAndroidCameraUnsupportedWhenDisconnected(t *testing.T) {
	driver.ConnectCamera(nil)
	t.Cleanup(func() { driver.ConnectCamera(nil) })

	if Supported(nil) {
		t.Fatal("Supported(nil) = true while disconnected; want false")
	}

	var listErr error
	var listCalled bool
	Devices(nil, func(devs []Device, err error) {
		listCalled = true
		listErr = err
		if len(devs) != 0 {
			t.Errorf("devices = %v, want empty", devs)
		}
	})
	if !listCalled || !errors.Is(listErr, ErrUnsupported) {
		t.Fatalf("Devices: called=%v err=%v, want ErrUnsupported", listCalled, listErr)
	}

	var frameErr error
	var frameCalled bool
	stop := Frames(nil, Options{}, func(Frame) {}, func(err error) {
		frameCalled = true
		frameErr = err
	})
	defer stop()
	if !frameCalled || !errors.Is(frameErr, ErrUnsupported) {
		t.Fatalf("Frames: called=%v err=%v, want ErrUnsupported", frameCalled, frameErr)
	}
}

func TestAndroidCameraDevicesRoundTrip(t *testing.T) {
	driver.ConnectCamera(func(cmd []byte) {
		if len(cmd) < 5 || cmd[0] != androidCamCmdList {
			return
		}
		reqID := binary.BigEndian.Uint32(cmd[1:5])
		var rep []byte
		rep = append(rep, androidCamRepDevices)
		rep = binary.BigEndian.AppendUint32(rep, reqID)
		rep = append(rep, androidCamErrOK)
		rep = binary.BigEndian.AppendUint32(rep, 0) // errMsg len
		rep = binary.BigEndian.AppendUint32(rep, 1) // 1 device
		id, name := "0", "Back Camera (0)"
		rep = binary.BigEndian.AppendUint32(rep, uint32(len(id)))
		rep = append(rep, id...)
		rep = binary.BigEndian.AppendUint32(rep, uint32(len(name)))
		rep = append(rep, name...)
		rep = append(rep, byte(FacingBack), 1)
		driver.ReportCamera(rep)
	})
	t.Cleanup(func() { driver.ConnectCamera(nil) })

	if !Supported(nil) {
		t.Fatal("Supported(nil) = false while connected; want true")
	}

	var got []Device
	var gotErr error
	Devices(nil, func(devs []Device, err error) {
		got = devs
		gotErr = err
	})
	if gotErr != nil {
		t.Fatalf("Devices err = %v", gotErr)
	}
	if len(got) != 1 || got[0].ID != "0" || got[0].Facing != FacingBack || !got[0].Default {
		t.Fatalf("Devices = %+v, want single default Back Camera (0)", got)
	}
}
