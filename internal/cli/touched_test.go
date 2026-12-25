package cli

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

func TestWhatThePersonSignsIsWhatTheyRead(t *testing.T) {
	a := person.Ask{Question: "Delete it?", Options: []person.Option{{Label: "Delete"}, {Label: "Keep"}}}
	for typed, want := range map[string]string{"1": "Delete", "2": "Keep", "3": "3", "1,2": "1,2", "no, keep it": "no, keep it"} {
		if got := chosen(a, typed); got != want {
			t.Errorf("%q: %q", typed, got)
		}
	}
	a.Multi = true
	if got := chosen(a, "1, 2"); got != "Delete, Keep" {
		t.Error(got)
	}
	// nothing an agent writes can hide or reorder what is read
	if got := visible("keep\x1b[2K\u202eeteled\nnext"); got != "keep\\u{001B}[2K\\u{202E}eteled\nnext" {
		t.Errorf("%q", got)
	}
	q := asked{Question: person.Question{Machine: "air"}, asks: []person.Ask{{Question: strings.Repeat("long ", 100)}}}
	if got := touchReason(q, []string{"Delete it"}); !strings.HasPrefix(got, "on air answer “Delete it” to: long") {
		t.Error(got)
	}
}
