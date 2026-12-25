package mywork

import (
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestWhatIsSentSaysWhichTasksASessionHolds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	me := "air/claude.a1"
	repo := func() msg.Labels { return msg.Labels{"repo": "alpha"} }
	held := func() (ids []string) {
		for _, x := range Tasks() {
			ids = append(ids, x.ID+" "+x.Repo)
		}
		return ids
	}
	claim := func(id string) msg.Message { return msg.Message{From: me, Re: id, Kind: msg.KindClaim} }
	state := func(id, s string) msg.Message {
		return msg.Message{From: me, Re: id, Kind: msg.KindProgress, Body: msg.StateBody(s, "")}
	}
	Sent(claim("t1"), func() msg.Labels { return nil }) // outside a repository there is no successor to tell
	Sent(msg.Message{From: me, Re: "t1", Kind: msg.KindProgress, Body: "step 1"}, repo)
	if got := held(); len(got) != 0 {
		t.Fatalf("noted: %v", got)
	}
	Sent(claim("t1"), repo)
	Sent(claim("t1"), repo)
	Sent(state("t2", msg.StateDoing), repo)
	Sent(claim("t3"), repo)
	if got := held(); len(got) != 3 {
		t.Fatalf("noted: %v", got)
	}
	Sent(msg.Message{From: me, Re: "t1", Kind: msg.KindAnswer}, repo)
	Sent(msg.Message{From: me, Re: "t3", Kind: msg.KindEnd}, repo)
	Sent(state("t2", msg.StateDone), repo)
	if got := held(); len(got) != 0 {
		t.Errorf("finished tasks are still noted: %v", got)
	}
}
