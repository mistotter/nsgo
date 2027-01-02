package gpu_test

import (
	"errors"
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/gpu"
	"github.com/nsgo-dev/nsgo/internal/platform/gputest"
)

// TestMipmapsAndSamplerLOD holds the software device, the host's hardware device
// (such as macOS Metal), and the compute device (such as headless Vulkan) to
// device-side mipmap generation and sampler MinLOD/MaxLOD clamping (#5791).
func TestMipmapsAndSamplerLOD(t *testing.T) { onEveryDevice(t, gputest.CheckMipmapsAndLOD) }

func TestSamplerLODAndGenerateMipmapsValidation(t *testing.T) {
	sr := gpu.NewSoftwareRenderer(8, 8, gpu.FormatUndefined)
	defer sr.Close()
	dev := sr.Device()

	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	for _, tc := range []struct {
		name string
		desc gpu.SamplerDesc
	}{
		{"nan min", gpu.SamplerDesc{MinLOD: nan}},
		{"inf min", gpu.SamplerDesc{MinLOD: inf}},
		{"nan max", gpu.SamplerDesc{MaxLOD: nan}},
		{"inf max", gpu.SamplerDesc{MaxLOD: inf}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := dev.CreateSampler(nil, tc.desc); !errors.Is(err, gpu.ErrInvalidDescriptor) {
				t.Errorf("CreateSampler(%+v) = %v, want ErrInvalidDescriptor", tc.desc, err)
			}
		})
	}

	depth, err := dev.CreateTexture(nil, gpu.TextureDesc{
		Width:     4,
		Height:    4,
		MipLevels: 2,
		Format:    gpu.FormatDepth32Float,
		Usage:     gpu.TextureRenderAttachment | gpu.TextureSampled,
	})
	if err != nil {
		t.Fatalf("CreateTexture depth: %v", err)
	}
	defer depth.Close()
	if err := dev.GenerateMipmaps(depth); !errors.Is(err, gpu.ErrInvalidDescriptor) {
		t.Errorf("GenerateMipmaps on depth texture = %v, want ErrInvalidDescriptor", err)
	}
}
