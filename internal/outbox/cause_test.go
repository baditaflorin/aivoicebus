package outbox

import (
	"errors"
	"fmt"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

func TestCauseOfAFailure(t *testing.T) {
	tagged := Tag("secret", errors.New("refused: it holds a credential"))
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{tagged, "secret"},
		{fmt.Errorf("sending: %w", tagged), "secret"},
		{&client.StatusError{Code: 429, Reason: msg.RefusedRateSender}, "node:rate_sender"},
		{&client.StatusError{Code: 500, Text: "boom"}, "node:http-500"},
		{client.ErrNoURL, "no-node-configured"},
		{Usagef("usage: x"), "usage"},
		{NotFoundf("no message"), "not-found"},
		{errors.New("something else"), "failed"},
	} {
		if got := CauseOf(c.err); got != c.want {
			t.Errorf("CauseOf(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	if Tag("x", nil) != nil || tagged.Error() != "refused: it holds a credential" || !errors.Is(Tag("u", Usagef("no")), ErrUsage) {
		t.Error("a tagged error does not read and match as before")
	}
}
