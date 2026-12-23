package msg

import "testing"

func TestStateOnlyIsAClaimOrAStartWithNothingElseInIt(t *testing.T) {
	for _, m := range []Message{
		{Kind: KindClaim, Re: "a", Body: ClaimBody},
		{Kind: KindClaim, Re: "a", Body: " taking this\n"},
		{Kind: KindClaim, Re: "a", Body: WorkerRunning("build-1")},
		{Kind: KindProgress, Re: "a", Body: WorkerApproved("build-1")},
	} {
		if !StateOnly(m) {
			t.Errorf("%q (%s) is put before a reader", m.Body, m.Kind)
		}
	}
	for _, m := range []Message{
		{Kind: KindClaim, Re: "a", Body: "taking this, but only the first half"},
		{Kind: KindClaim, Re: "a", Body: "awaiting-approval: the worker on build-1 took it, and runs it only after the person there approves it"},
		{Kind: KindProgress, Re: "a", Body: ClaimBody},
		{Kind: KindProgress, Re: "a", Body: DeclineBody("busy")},
		{Kind: KindAnswer, Re: "a", Body: WorkerRunning("build-1")},
		{Kind: KindClaim, Body: ClaimBody},
	} {
		if StateOnly(m) {
			t.Errorf("%q (%s) is kept from its reader", m.Body, m.Kind)
		}
	}
}

func TestTheStateSaysThatAWorkerRunsTheTask(t *testing.T) {
	v := ThreadState(stateThread(stateStep{taker, KindClaim, WorkerRunning("lap")}))
	if v.State != StateTaken || v.Taker != taker || v.Note != "a worker is running it" {
		t.Errorf("claimed by a worker: %+v", v)
	}
	v = ThreadState(stateThread(stateStep{taker, KindClaim, "awaiting-approval: x"}, stateStep{taker, KindProgress, WorkerApproved("lap")}))
	if v.State != StateTaken || v.Note != "a worker is running it" {
		t.Errorf("approved: %+v", v)
	}
}
