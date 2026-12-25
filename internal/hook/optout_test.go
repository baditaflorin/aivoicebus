package hook

import (
	"os"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

// A project that opted out sends the page nothing through any of the three hooks: no question, and without a
// passkey not the notice either.
func TestAnOptedOutProjectSendsNothingToThePage(t *testing.T) {
	l := newEndedLab(t)
	t.Chdir(t.TempDir())
	if err := os.WriteFile(OptOutFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	silent := func() {
		t.Helper()
		for _, in := range []string{call(colours), wrapUp("Cards or list?", "")} {
			if out := hookOn(t, in); out != "" {
				t.Fatal(out)
			}
		}
		l.stop(t, "Cards or list?")
		if ms, _ := l.c.Peek(person.PageDefault); len(ms) != 0 {
			t.Fatal("the page was told:", ms)
		}
	}
	silent()
	if ok, err := person.UntrustPasskey("test-key"); !ok || err != nil {
		t.Fatal(err)
	}
	silent()
}
