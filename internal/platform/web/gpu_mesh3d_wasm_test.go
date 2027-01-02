//go:build js && wasm

package web

import (
	"testing"

	"github.com/nsgo-dev/nsgo/internal/platform/gputest"
	"github.com/nsgo-dev/nsgo/internal/platform/webgl"
)

// TestGPULitTextured3DMesh holds both WebGPU and the WebGL 2 fallback to the
// software device on a depth-tested, textured, Lambertian-lit 3D mesh across
// uniform-animated frames (#5791).
func TestGPULitTextured3DMesh(t *testing.T) {
	onEachGPUBackend(t, func(t *testing.T, backend webgl.BackendKind) {
		gputest.CheckLitTextured3DMesh(t, newTestRenderer(t, backend))
	})
}
