package outbox

import (
	"errors"
	"strconv"

	"github.com/baditaflorin/aivoicebus/internal/client"
)

// Causes. The friction log (`aivoicebus retro`) ranks what got in a session's way by a cause word,
// never by an error's text, which may quote a peer or name what was refused.

type causeError struct {
	cause string
	err   error
}

func (e *causeError) Error() string { return e.err.Error() }
func (e *causeError) Unwrap() error { return e.err }

// Tag names the cause of err. The error reads and matches as before.
func Tag(cause string, err error) error {
	if err == nil {
		return nil
	}
	return &causeError{cause, err}
}

// Tagged is the cause Tag gave err, "" when it gave none.
func Tagged(err error) string {
	var c *causeError
	if errors.As(err, &c) {
		return c.cause
	}
	return ""
}

// CauseOf is the cause word of a failure: the one it was tagged with, a node's own word for its
// refusal, or what kind of failure it is.
func CauseOf(err error) string {
	var se *client.StatusError
	switch {
	case err == nil:
		return ""
	case Tagged(err) != "":
		return Tagged(err)
	case errors.Is(err, client.ErrNoURL):
		return "no-node-configured"
	case client.IsUnreachable(err):
		return "unreachable"
	case errors.As(err, &se):
		if why := se.Refused(); why != "" {
			return "node:" + why
		}
		return "node:http-" + strconv.Itoa(se.Code)
	case errors.Is(err, ErrAmbiguous):
		return "ambiguous"
	case errors.Is(err, ErrUsage):
		return "usage"
	case errors.Is(err, ErrNotFound):
		return "not-found"
	}
	return "failed"
}
