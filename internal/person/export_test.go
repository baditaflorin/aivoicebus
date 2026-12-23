package person

import (
	"testing"
	"time"
)

// SetNow replaces the clock marks are judged by, for one test.
func SetNow(t *testing.T, f func() time.Time) {
	old := now
	now = f
	t.Cleanup(func() { now = old })
}
