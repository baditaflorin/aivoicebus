package attach

import (
	"strings"
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/secrets"
)

// A file send was refused in CI because its random seal read as an API key.
func TestASealThatReadsAsAKeyIsMadeAgain(t *testing.T) {
	looksLikeKey := "v1.AAAA-fb" + "_" + strings.Repeat("a1", 10) // put together here, so no scanner reads it as one
	if _, ok := secrets.Strong(looksLikeKey); !ok {
		t.Fatal("the sample is not taken for a key")
	}
	seals := []string{looksLikeKey, "v1.AAAAclean"}
	n := 0
	l, err := notASecret(func() (Link, error) {
		n++
		return Link{URL: "https://pipe.example.com/x", Sealed: seals[min(n-1, 1)]}, nil
	})
	if err != nil || n != 2 || l.Sealed != "v1.AAAAclean" {
		t.Errorf("%d seals, %q, %v", n, l.Sealed, err)
	}
}
