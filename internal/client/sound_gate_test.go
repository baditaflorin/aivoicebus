package client

import "testing"

// A session's read is announced when any output is on: the trackpad's taps or the keyboard light. A machine that has
// only the light on must still have its arrivals looked at, or the light would never flash for a read.
func TestAReadIsAnnouncedWhenAnyOutputIsOn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIVOICEBUS_SOUND", "")
	t.Setenv("AIVOICEBUS_LIGHT", "")
	if soundsOn() {
		t.Fatal("nothing is on")
	}
	t.Setenv("AIVOICEBUS_LIGHT", "1")
	if !soundsOn() {
		t.Fatal("only the keyboard light is on: the read is still announced")
	}
	t.Setenv("AIVOICEBUS_LIGHT", "0")
	t.Setenv("AIVOICEBUS_SOUND", "1")
	if !soundsOn() {
		t.Fatal("only the taps are on")
	}
}
