package config

import (
	"fmt"
	"testing"
)

func TestTheDeliverySettingIsOffUnlessSetAndComesBackAsSaved(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if d := LoadDeliver(); d.Mode != DeliverOff {
		t.Fatalf("it ships as off, got %v", d)
	}
	for _, want := range []Deliver{{DeliverShadow, 0}, {DeliverOn, 25}, {DeliverOn, 100}, {DeliverOff, 0}} {
		if err := SaveDeliver(want); err != nil {
			t.Fatal(err)
		}
		if got := LoadDeliver(); got != want {
			t.Errorf("saved %v, read %v", want, got)
		}
	}
	for _, bad := range []string{"", "yes", "on 0", "on 101", "on x", "shadow 3"} {
		if d, err := ParseDeliver(bad); err == nil {
			t.Errorf("%q was read as %v", bad, d)
		}
	}
}

func TestTheShareOfSessionsIsSteadyAndAboutRight(t *testing.T) {
	d, on := Deliver{DeliverOn, 25}, 0
	for i := range 4000 {
		id := fmt.Sprintf("session-%d", i)
		if m := d.For(id); m == DeliverOn {
			on++
		} else if m != DeliverShadow {
			t.Fatalf("outside the share a session is in shadow, got %s", m)
		}
		if d.For(id) != d.For(id) || (Deliver{DeliverOn, 100}).For(id) != DeliverOn || (Deliver{Mode: DeliverShadow}).For(id) != DeliverShadow {
			t.Fatal("the mode of a session must not change by itself")
		}
	}
	if on < 900 || on > 1100 {
		t.Errorf("%d of 4000 sessions for a share of 25", on)
	}
}
