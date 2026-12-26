package person_test

import (
	"testing"

	"github.com/baditaflorin/aivoicebus/internal/person"
)

func TestTheWordThatKeepsAQuestionIsNamed(t *testing.T) {
	for text, want := range map[string]string{
		"Delete the old table?":                        "delete",
		"Shall I start deleting?":                      "deleting",
		"Ștergem tabelul?":                             "ștergem",
		"It costs $5 a month":                          "costs",
		"Top up $20?":                                  "$2",
		"Restart production?":                          "production",
		"Load it into production and replace the rows": "replace",
		"Is the bucket publicly accessible?":           "accessible",
		"Drop in the old table?":                       "drop",
		"Remove the drop zone?":                        "remove",
		"Delete the payload?":                          "delete",
		"Truncate text_log?":                           "truncate",
		"Grant administrative access?":                 "grant",
		"Raise the budget?":                            "budget",
		"Apply the sshd drop-in?":                      "drop",
		"Keep the dropdown_table?":                     "dropdown",
	} {
		if got := person.KeptBy(text); got != want {
			t.Errorf("%q: kept by %q, want %q", text, got, want)
		}
	}
}

func TestWordsOfDesignKeepNothing(t *testing.T) {
	for _, text := range []string{
		"Open a drop-down or show tabs?",
		"A dropdown, or drag and drop?",
		"Add a drop-shadow to the card?",
		"Use it as a drop-in replacement?",
		"Plot the drop-off rate?",
		"Send the payload as JSON or as a form?",
		"Fix accessibility first?",
		"Îmbunătățim accesibilitatea?",
		"Which design tokens for the header?",
		"Use a tokenizer for this?",
		"Raise the bundle budget baseline, or split the chunk?",
		"Within the error budget: go on?",
		"Map administrative units or postcodes?",
		"Email the secretariat?",
	} {
		if w := person.KeptBy(text); w != "" {
			t.Errorf("%q was kept by %q", text, w)
		}
	}
}
