package driver

import "testing"

func TestReachedSelfFindsTheNearestOwnPoint(t *testing.T) {
	size := Size{Width: 20, Height: 10}
	for _, tc := range []struct {
		name string
		p    Point
		want Point
	}{
		{"left", Point{X: -5, Y: 4}, Point{X: 0.5, Y: 4}},
		{"corner", Point{X: 26, Y: 13}, Point{X: 19.5, Y: 9.5}},
	} {
		r := ReachedSelf(size, false, true, tc.p)
		if !r.Slop || r.Idle || r.Near != tc.want {
			t.Errorf("%s: %+v, want the slop near %v", tc.name, r, tc.want)
		}
	}
	if r := ReachedSelf(Size{Width: 0.4}, false, true, Point{X: 9, Y: 9}); r.Near != (Point{X: 0.2}) {
		t.Errorf("a view thinner than the inset is near at %v, want its middle", r.Near)
	}
	if r := ReachedSelf(size, true, false, Point{X: 1, Y: 1}); r != (Reached{Idle: true}) {
		t.Errorf("a label in its bounds = %+v, want idle", r)
	}
}

func TestReachedWithinItsContainer(t *testing.T) {
	slop, button, label := Reached{Slop: true, Near: Point{X: 1}}, Reached{}, Reached{Idle: true}
	for _, tc := range []struct {
		name                string
		r                   Reached
		self, inside, holds bool
		want                Reached
	}{
		{"slop in a container that takes the point", slop, true, true, false, Reached{}},
		{"slop in one that lets it through", slop, false, true, false, slop},
		{"slop past the container's bounds", slop, true, false, true, slop},
		{"a label in a card that takes presses", label, true, true, true, button},
		{"a label in a plain container", label, true, true, false, label},
		{"a button in a plain container", button, true, true, false, button},
	} {
		if got := tc.r.Within(tc.self, tc.inside, tc.holds); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestHoldsPressLeavesLabelsOut(t *testing.T) {
	if HoldsPress(KindText, 0, nil) || HoldsPress(KindView, 0, &ViewProps{}) {
		t.Error("a label or a plain container keeps hit slop out")
	}
	if !HoldsPress(KindInput, 0, nil) || !HoldsPress(KindNative, 0, nil) || !HoldsPress(KindView, 1<<EventPress, nil) {
		t.Error("a field, a native component or a button lets hit slop in")
	}
}
