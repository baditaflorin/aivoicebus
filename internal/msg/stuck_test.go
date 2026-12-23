package msg

import "testing"

func TestStuckThreadReadsWhatStuckWhereWrote(t *testing.T) {
	const id, thread = "0123456789", "abcdef0123"
	for _, kind := range []string{"task", "question", "plain message"} {
		got, ok := StuckThread(StuckPrefix + "blocked (on a yes)" + StuckWhere(kind, id, thread))
		if !ok || got != thread {
			t.Errorf("%s: %q %v", kind, got, ok)
		}
	}
	for _, body := range []string{
		StuckPrefix + "the build host is down",
		"note" + StuckWhere("task", id, thread),                          // no stuck notice
		StuckPrefix + "x" + StuckWhere("task", id, thread) + " and then", // names it, but not as its ending
		StuckPrefix + "x (on task 12, thread 34)",
	} {
		if got, ok := StuckThread(body); ok {
			t.Errorf("%q names no thread, got %q", body, got)
		}
	}
}
