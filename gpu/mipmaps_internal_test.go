package gpu

import (
	"errors"
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestGenerateMipmapsFormatUsageAndImportedChecks(t *testing.T) {
	sr := NewSoftwareRendererFromConfig(8, 8, SoftwareRendererConfig{
		Features: &Features{MipmapGeneration: true},
	})
	defer sr.Close()
	dev := sr.Device()
	dev.formatUsages = map[driver.GPUTextureFormat]driver.GPUFormatUsage{
		driver.GPUFormatR32Float: driver.GPUFormatSampled,
	}

	r32, err := dev.CreateTexture(nil, TextureDesc{
		Width:     4,
		Height:    4,
		MipLevels: 3,
		Format:    FormatR32Float,
		Usage:     TextureSampled | TextureCopyDst,
	})
	if err != nil {
		t.Fatalf("CreateTexture R32Float: %v", err)
	}
	defer r32.Close()
	if err := dev.GenerateMipmaps(r32); !errors.Is(err, ErrUnsupported) {
		t.Errorf("GenerateMipmaps on non-filterable R32Float = %v, want ErrUnsupported", err)
	}

	ext, err := dev.CreateTexture(nil, TextureDesc{
		Width:     4,
		Height:    4,
		MipLevels: 3,
		Format:    FormatRGBA8Unorm,
		Usage:     TextureSampled | TextureCopyDst,
	})
	if err != nil {
		t.Fatalf("CreateTexture RGBA8: %v", err)
	}
	defer ext.Close()
	ext.external = true
	if err := dev.GenerateMipmaps(ext); !errors.Is(err, ErrInvalidDescriptor) {
		t.Errorf("GenerateMipmaps on imported texture = %v, want ErrInvalidDescriptor", err)
	}
}
