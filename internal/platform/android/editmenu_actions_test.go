//go:build android || nsgoandroidhost

package android

import (
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// TestEditMenuCustomActionsNeedFeature sends custom actions only to a runtime that reads them, as one that does not would take them for the next item.
func TestEditMenuCustomActionsNeedFeature(t *testing.T) {
	batch := &driver.MountBatch{Root: 1, Items: []driver.MountItem{{
		Kind: driver.ItemEditMenu, ID: 7, Count: uint32(driver.EditCopy),
		Payload: []driver.SelectionAction{{Name: "quote", Label: "Quote"}},
	}}}
	for _, custom := range []bool{false, true} {
		w := writer{editMenuActions: custom}
		encode(&w, batch, false, nil, nil, nil, nil)
		r := reader{w.buf}
		r.u32()  // root
		r.byte() // layout animation
		r.byte() // first
		if n := r.u32(); n != 1 {
			t.Fatalf("custom=%v: %d items, want 1", custom, n)
		}
		if kind, id := driver.ItemKind(r.byte()), r.u32(); kind != driver.ItemEditMenu || id != 7 {
			t.Fatalf("custom=%v: item %v of %d", custom, kind, id)
		}
		for range 4 {
			r.points()
		}
		if got := r.u32(); got != uint32(driver.EditCopy) {
			t.Fatalf("custom=%v: actions %d", custom, got)
		}
		if custom {
			if n, name, label := r.u32(), r.str(), r.str(); n != 1 || name != "quote" || label != "Quote" {
				t.Fatalf("custom actions = %d, %q, %q", n, name, label)
			}
		}
		if len(r.buf) != 0 {
			t.Fatalf("custom=%v: %d trailing bytes", custom, len(r.buf))
		}
	}
}
