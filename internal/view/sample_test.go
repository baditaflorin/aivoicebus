package view

import (
	"fmt"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// sampleNow is the clock of the 35-broadcast sample.
var sampleNow = time.Date(2026, 12, 14, 20, 20, 0, 0, time.UTC)

// sampleLens are the body sizes (characters) of the sample: 35 broadcasts, 13,825 characters in all
// (average 395), the longest 753. That is the shape of the unread inbox of one Mac on 2026-12-14
// (33 announcements from one session, 2 from another, all to `all`), with made-up text.
var sampleLens = [35]int{753, 354, 582, 291, 520, 229, 458, 167, 396, 625, 334, 563, 272, 501, 210, 439, 148, 377, 606, 315, 544, 253, 482, 191, 420, 129, 358, 587, 296, 525, 234, 463, 172, 401, 630}

var samplePhrases = []string{
	"Migration update: service alpha now runs on host two, with its saved state and encrypted credentials copied.",
	"The old node is stopped; nothing else on it changed.",
	"Two attempts on the second container were stopped because the disk guard tripped on the shared volume.",
	"The reporting job was stopped and restored; name resolution and the relay are moving next.",
	"No action needed from you unless you use the build queue: it is paused for ten minutes.",
	"Details follow: the copy took four passes, each checked against a hash before the switch.",
}

// sampleBroadcasts is 35 unread broadcasts shaped like that inbox: bodies of sampleLens characters
// (ASCII, so bytes are characters), some of three lines, from two senders, to `all`, minutes to hours old.
func sampleBroadcasts() []msg.Message {
	ms := make([]msg.Message, len(sampleLens))
	for i, n := range sampleLens {
		var b strings.Builder
		for k := 0; b.Len() < n; k++ {
			b.WriteString(samplePhrases[(i+k)%len(samplePhrases)])
			if i%4 == 0 && k%2 == 1 {
				b.WriteByte('\n')
			} else {
				b.WriteByte(' ')
			}
		}
		from := "host-a/codex.0001"
		if i == 5 || i == 22 {
			from = "host-a/codex.0002"
		}
		id := fmt.Sprintf("%010x", 0xa1b2c3d4e5+i*0x10203)
		ms[i] = msg.Message{ID: id, Thread: id, From: from, To: "all", Body: b.String()[:n], At: sampleNow.Add(-time.Duration(5+i*17) * time.Minute)}
	}
	return ms
}
