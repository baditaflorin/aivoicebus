package config

import (
	"slices"
	"testing"
	"time"
)

// A node is down only after an hour and three looks of silence while another node answered; it is
// forgotten the moment it answers, and nothing is learned when nobody does.
func TestNodeWatchNote(t *testing.T) {
	const a, b = "http://a.example:7777", "http://b.example:7777"
	urls := []string{a, b}
	t0 := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	var w NodeWatch
	bDown := map[string]bool{a: true, b: false}

	w.Note(t0, bDown)
	w.Note(t0.Add(30*time.Minute), bDown)
	if got := w.Untold(t0.Add(2*time.Hour), urls); len(got) != 0 {
		t.Errorf("two looks are not enough: %v", got)
	}
	w.Note(t0.Add(45*time.Minute), bDown)
	if got := w.Untold(t0.Add(59*time.Minute), urls); len(got) != 0 {
		t.Errorf("silent for less than an hour: %v", got)
	}
	if got := w.Untold(t0.Add(time.Hour), urls); !slices.Equal(got, []string{b}) {
		t.Errorf("down = %v, want b", got)
	}
	if got := w.Untold(t0.Add(time.Hour), []string{a}); len(got) != 0 {
		t.Errorf("a node no longer configured is not told about: %v", got)
	}

	before := w.Silent[b]
	w.Note(t0.Add(2*time.Hour), map[string]bool{a: false, b: false})
	if w.Silent[b] != before || len(w.Silent) != 1 {
		t.Errorf("nobody answered, so nothing is learned: %+v", w.Silent)
	}

	w.Note(t0.Add(3*time.Hour), map[string]bool{a: true, b: true})
	if len(w.Silent) != 0 {
		t.Errorf("an answer ends the silence: %+v", w.Silent)
	}
}

func TestNodeWatchDue(t *testing.T) {
	now := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		checked time.Time
		want    bool
	}{{time.Time{}, true}, {now.Add(-time.Minute), false}, {now.Add(-NodeCheckEvery), true}, {now.Add(time.Hour), true}} {
		if got := (NodeWatch{Checked: c.checked}).Due(now); got != c.want {
			t.Errorf("Due after %v = %v, want %v", now.Sub(c.checked), got, c.want)
		}
	}
}

func TestUpdateNodeWatchKeepsTheRecord(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	if err := UpdateNodeWatch(func(w *NodeWatch) { w.Note(now, map[string]bool{"http://a": true, "http://b": false}) }); err != nil {
		t.Fatal(err)
	}
	got := LoadNodeWatch()
	if !got.Checked.Equal(now) || got.Silent["http://b"].Checks != 1 || !got.Silent["http://b"].Since.Equal(now) {
		t.Errorf("record = %+v", got)
	}
}
