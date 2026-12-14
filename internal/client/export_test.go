package client

import (
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/sound"
)

// ListenForSounds swaps the sound package for a recorder while a test runs: on says whether sounds
// are on, and every sound the client asks for is appended to the returned log: the event, "@machine" when it
// has a voice, and "!" when it is urgent ("received@imac!").
func ListenForSounds(on bool) (heard *[]string, restore func()) {
	oldOn, oldPlay := soundsOn, playSound
	heard = new([]string)
	soundsOn = func() bool { return on }
	playSound = func(e sound.Event, o sound.Options) {
		if !on {
			return
		}
		name := string(e)
		if o.Machine != "" {
			name += "@" + o.Machine
		}
		if o.Urgent {
			name += "!"
		}
		*heard = append(*heard, name)
	}
	return heard, func() { soundsOn, playSound = oldOn, oldPlay }
}

// Classify is the event the arrival of m taps, and SoundReceived the one tap a read of ms makes for session me.
func Classify(m msg.Message) string             { return string(classify(m)) }
func SoundReceived(me string, ms []msg.Message) { soundReceived(me, ms) }

// ToThisMachineOnly is whether sending m is sessions of one machine talking among themselves (the faint tap).
func ToThisMachineOnly(m msg.Message) bool { return toThisMachineOnly(m) }
