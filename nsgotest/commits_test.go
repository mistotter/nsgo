package nsgotest_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAppCommitCountTracksViewTreeCommits(t *testing.T) {
	var count *core.Signal[int]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		count = core.NewSignal(cx, 0)
		return core.Text{
			TestID:      "counter",
			ContentFunc: func() string { return fmt.Sprintf("count=%d", count.Get()) },
		}
	}, nsgotest.ManualFrames())

	initial := app.CommitCount()
	if initial < 1 {
		t.Fatalf("initial CommitCount() = %d, want >= 1", initial)
	}

	// Advancing display frames with no reactive state changes produces zero commits.
	for range 4 {
		app.Advance(16 * time.Millisecond)
	}
	if got := app.CommitCount(); got != initial {
		t.Fatalf("CommitCount() after idle frames = %d, want %d", got, initial)
	}

	// Updating a reactive signal produces a new view-tree commit.
	app.Post(func() { count.Set(1) })
	app.Settle()
	if got := app.CommitCount(); got <= initial {
		t.Fatalf("CommitCount() after signal update = %d, want > %d", got, initial)
	}
}
