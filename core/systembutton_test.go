package core

import (
	"testing"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// TestSystemButtonProps sends the system's button what its look needs on iOS and macOS: a symbol beside its icon, no room at its end, semibold text for the large prominent one alone, and its menu via ItemViewMenu.
func TestSystemButtonProps(t *testing.T) {
	for _, env := range []Environment{
		{OS: OSIOS, Idiom: IdiomPhone},
		{OS: OSMacOS, Idiom: IdiomDesktop},
	} {
		for name, c := range map[string]struct {
			button   SystemButton
			symbol   any
			flush    bool
			semibold bool
		}{
			"zero":            {SystemButton{Text: "Go"}, nil, false, false},
			"symbol":          {SystemButton{Text: "Share", Symbol: "square.and.arrow.up"}, "square.and.arrow.up", false, false},
			"flush":           {SystemButton{Text: "main", Variant: SystemButtonPlain, FlushEnd: true}, nil, true, false},
			"large":           {SystemButton{Text: "Later", Size: "large"}, nil, false, false},
			"prominent":       {SystemButton{Text: "Go", Variant: SystemButtonProminent}, nil, false, false},
			"large prominent": {SystemButton{Text: "Build", Variant: SystemButtonProminent, Size: "large"}, nil, false, true},
		} {
			c.button.TestID = "button"
			h := newHost(t, Size{Width: 300, Height: 300}, nil)
			h.tree.SetEnvironment(env)
			h.tree.Mount(func(*Scope) Node { return c.button })
			b := h.commit()
			id := h.find("button").id
			var props map[string]any
			for _, it := range b.Items {
				if it.Kind == driver.ItemNative && it.ID == id {
					props = it.Native().Props
				}
			}
			if props["symbol"] != c.symbol || props["flushEnd"] != c.flush || props["semibold"] != c.semibold {
				t.Errorf("%v %s: %v", env.OS, name, props)
			}
		}

		// A SystemButton with Menu sends ItemViewMenu on both iOS and macOS.
		h := newHost(t, Size{Width: 300, Height: 300}, nil)
		h.tree.SetEnvironment(env)
		h.tree.Mount(func(*Scope) Node {
			return SystemButton{TestID: "menu", Text: "Sort", PopUp: true, Menu: func() []MenuItem {
				return []MenuItem{{Label: "Name", OnSelect: func() {}}, {Label: "Date", OnSelect: func() {}}}
			}}
		})
		b := h.commit()
		id := h.find("menu").id
		var entries []driver.MenuEntry
		for _, it := range b.Items {
			if it.Kind == driver.ItemViewMenu && it.ID == id && !it.On {
				entries = it.Menu()
			}
		}
		if len(entries) != 2 || entries[0].Label != "Name" || entries[1].Label != "Date" {
			t.Errorf("%v menu entries = %+v, want [Name Date]", env.OS, entries)
		}
	}
}

// TestSystemControlsAvailability checks which targets expose SystemButton, SystemSegmented, SystemProgress, SystemSpinner and SystemList.
func TestSystemControlsAvailability(t *testing.T) {
	for _, tc := range []struct {
		name            string
		env             Environment
		shared, iosOnly bool
	}{
		{"macOS", Environment{OS: OSMacOS, Idiom: IdiomDesktop}, true, false},
		{"iOS phone", Environment{OS: OSIOS, Idiom: IdiomPhone}, true, true},
		{"watchOS", Environment{OS: OSIOS, Idiom: IdiomWatch}, false, false},
		{"tvOS", Environment{OS: OSIOS, Idiom: IdiomTV}, false, false},
		{"simulated macOS", Environment{OS: OSMacOS, Idiom: IdiomDesktop, Simulated: true}, false, false},
		{"Windows", Environment{OS: OSWindows, Idiom: IdiomDesktop}, false, false},
		{"Android", Environment{OS: OSAndroid, Idiom: IdiomPhone}, false, false},
	} {
		h := newHost(t, Size{Width: 300, Height: 300}, nil)
		h.tree.SetEnvironment(tc.env)
		var btn, seg, prg, spn, lst bool
		h.tree.Mount(func(cx *Scope) Node {
			btn = SystemButtonAvailable(cx)
			seg = SystemSegmentedAvailable(cx)
			prg = SystemProgressAvailable(cx)
			spn = SystemSpinnerAvailable(cx)
			lst = SystemListAvailable(cx)
			return View{}
		})
		if btn != tc.shared || seg != tc.shared || prg != tc.shared {
			t.Errorf("%s: button=%v segmented=%v progress=%v, want %v", tc.name, btn, seg, prg, tc.shared)
		}
		if spn != tc.iosOnly || lst != tc.iosOnly {
			t.Errorf("%s: spinner=%v list=%v, want %v", tc.name, spn, lst, tc.iosOnly)
		}
	}
}
