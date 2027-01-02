package driver

import "testing"

func TestGPUDepthStencilStateHelpers(t *testing.T) {
	var nilDS *GPUDepthStencilState
	if nilDS.UsesStencilTest() {
		t.Error("nil.UsesStencilTest() = true, want false")
	}
	if got := nilDS.EffectiveStencilReadMask(); got != 0xFF {
		t.Errorf("nil.EffectiveStencilReadMask() = %#x, want 0xff", got)
	}
	if got := nilDS.EffectiveStencilWriteMask(); got != 0xFF {
		t.Errorf("nil.EffectiveStencilWriteMask() = %#x, want 0xff", got)
	}

	def := &GPUDepthStencilState{Format: GPUFormatDepth24PlusStencil8, DepthWrite: true, DepthCompare: GPUCompareLess}
	if def.UsesStencilTest() {
		t.Error("default DepthStencilState.UsesStencilTest() = true, want false")
	}
	if got := def.EffectiveStencilReadMask(); got != 0xFF {
		t.Errorf("default read mask = %#x, want 0xff", got)
	}
	if got := def.EffectiveStencilWriteMask(); got != 0xFF {
		t.Errorf("default write mask = %#x, want 0xff", got)
	}

	cases := []struct {
		name string
		ds   GPUDepthStencilState
	}{
		{"front compare", GPUDepthStencilState{StencilFront: GPUStencilFaceState{Compare: GPUCompareEqual}}},
		{"back compare", GPUDepthStencilState{StencilBack: GPUStencilFaceState{Compare: GPUCompareNotEqual}}},
		{"front pass op", GPUDepthStencilState{StencilFront: GPUStencilFaceState{PassOp: GPUStencilReplace}}},
		{"front fail op", GPUDepthStencilState{StencilFront: GPUStencilFaceState{FailOp: GPUStencilZero}}},
		{"back depth fail op", GPUDepthStencilState{StencilBack: GPUStencilFaceState{DepthFailOp: GPUStencilInvert}}},
		{"read mask", GPUDepthStencilState{StencilReadMask: 0x0F}},
		{"write mask", GPUDepthStencilState{StencilWriteMask: 0x0F}},
	}
	for _, tc := range cases {
		if !tc.ds.UsesStencilTest() {
			t.Errorf("%s: UsesStencilTest() = false, want true", tc.name)
		}
	}

	masked := &GPUDepthStencilState{StencilReadMask: 0x105, StencilWriteMask: 0x1F0}
	if got := masked.EffectiveStencilReadMask(); got != 0x05 {
		t.Errorf("EffectiveStencilReadMask(0x105) = %#x, want 0x05", got)
	}
	if got := masked.EffectiveStencilWriteMask(); got != 0xF0 {
		t.Errorf("EffectiveStencilWriteMask(0x1F0) = %#x, want 0xf0", got)
	}

	sw := DefaultSoftwareGPUFeatures()
	if got, want := sw.ExtendedFormatUsage(GPUFormatStencil8), GPUFormatRenderable|GPUFormatMultisampled; got != want {
		t.Errorf("software ExtendedFormatUsage(Stencil8) = %b, want %b", got, want)
	}
}
