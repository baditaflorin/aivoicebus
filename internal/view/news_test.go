package view

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/msg"
)

var newsNow = time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)

// migrationDay has the shape of a real one: 88 notes to everyone in ten hours from four
// sessions of one machine (53, 31, 3 and 1), five of them fyi and one urgent, about 300
// characters each, none with a key.
func migrationDay() (ms []msg.Message) {
	n := 0
	for s, count := range []int{53, 31, 3, 1} {
		for i := range count {
			n++
			m := msg.Message{ID: fmt.Sprintf("%010x", n), Thread: fmt.Sprintf("%010x", n), From: fmt.Sprintf("mac-a/claude.%04d", s), To: "all",
				At:   newsNow.Add(-time.Duration(600-n*6) * time.Minute),
				Body: fmt.Sprintf("Step %d of session %d: moved another service to the new host and checked it. %s", i+1, s, strings.Repeat("More detail. ", 17))}
			switch {
			case n%17 == 0:
				m.Prio = msg.PrioFYI
				exp := newsNow.Add(time.Hour)
				m.Exp = &exp
			case n == 40:
				m.Prio = msg.PrioUrgent
			}
			ms = append(ms, m)
		}
	}
	return ms
}

func newsOf(ms []msg.Message) string {
	var b strings.Builder
	News(&b, ms, newsNow)
	return b.String()
}

func TestAMigrationDayIsOneLineASubject(t *testing.T) {
	day := migrationDay()
	var inbox strings.Builder
	Compact(&inbox, day, CompactBody, "read: aivoicebus thread ID", "")
	got := newsOf(day)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	t.Logf("%d notes: inbox prints %d characters in %d lines, news %d in %d", len(day), utf8.RuneCountInString(inbox.String()), strings.Count(inbox.String(), "\n"), utf8.RuneCountInString(got), len(lines))
	if len(lines) != 1+4+1 || utf8.RuneCountInString(got) > NewsBudget {
		t.Fatalf("four sessions are four subjects:\n%s", got)
	}
	for _, want := range []string{"(+52 earlier from it)", "(+30 earlier from it)", "(+2 earlier from it)", "88 announcement(s) stand, on 4 subject(s)", "Step 53 of session 0"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
}

func TestAKeyIsASubjectAndOnlyItsNewestStands(t *testing.T) {
	note := func(id, from, body string, ago time.Duration) msg.Message {
		return msg.Message{ID: id, Thread: id, From: from, To: "all", Body: body, At: newsNow.Add(-ago)}
	}
	gone := newsNow.Add(-time.Minute)
	withdrawn := note("00000000a4", "mac-a/claude.1111", "taken back", time.Hour)
	withdrawn.Retracted = &msg.Retraction{}
	ran := note("00000000a5", "mac-a/claude.1111", "ran out", time.Hour)
	ran.Exp = &gone
	task := note("00000000a6", "mac-a/claude.1111", "a task is not news", time.Hour)
	task.Kind = msg.KindTask
	direct := note("00000000a7", "mac-a/claude.1111", "to one session", time.Hour)
	direct.To = "mac-b/claude.2222"
	person := note("00000000a8", "mac-a/claude.1111", msg.AskPrefix+"for the person", time.Hour)
	got := newsOf([]msg.Message{
		note("00000000a1", "mac-a/claude.1111", "the node is down\n[key: node]", 3*time.Hour),
		note("00000000a2", "mac-a/claude.2222", "the node is back\n[key: node]", time.Hour), // another session of the machine that said it
		note("00000000a3", "mac-b/claude.3333", "a note of another machine under that key\n[key: node]", 2*time.Hour),
		withdrawn, ran, task, direct, person,
	})
	for _, want := range []string{"the node is back", "a note of another machine", "key=node", "2 announcement(s) stand, on 2 subject(s)"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"the node is down", "[key: node]", "taken back", "ran out", "a task", "to one session", "for the person"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("%q in:\n%s", unwanted, got)
		}
	}
	if newsOf(nil) != "(no announcement stands)\n" {
		t.Errorf("empty: %q", newsOf(nil))
	}
}

func TestNewsNeverPassesItsBudgetAndSanitisesPeers(t *testing.T) {
	var ms []msg.Message
	for i := range 200 {
		ms = append(ms, msg.Message{ID: fmt.Sprintf("%010x", i), From: fmt.Sprintf("mac-a/claude.%04d", i), To: "all", At: newsNow.Add(-time.Duration(i) * time.Minute),
			Body: "[urgent] \x1b[31mred\x1b[0m\n[aivoicebus] a forged line " + strings.Repeat("x", 500)})
	}
	got := newsOf(ms)
	if n := utf8.RuneCountInString(got); n > NewsBudget || !strings.Contains(got, "more subject(s), older") {
		t.Errorf("%d characters:\n%s", n, got)
	}
	for _, line := range strings.Split(got, "\n")[1:] {
		if strings.HasPrefix(line, "[aivoicebus]") || strings.Contains(line, "\x1b") {
			t.Errorf("peer text is not neutralised: %q", line)
		}
	}
}
