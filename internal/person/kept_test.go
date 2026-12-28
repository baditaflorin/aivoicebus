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
		// words of design and maps that also name who may do what
		"Turn on Accessibility for Terminal in System Settings?": "accessibility",
		"Pornesc Accesibilitatea pentru Terminal?":               "accesibilitatea",
		"Give the bot a higher administrative level?":            "administrative",
		"Open the administrative area to everyone?":              "administrative",
		"Add the bot to the administrative unit?":                "administrative",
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
		"Run the accessibility audit first?",
		"Are the accessibility labels right?",
		"Use administrative level 8 boundaries?",
		"Shade the administrative areas layer?",
		"Which design tokens for the header?",
		"Use a tokenizer for this?",
		"Raise the bundle budget baseline, or split the chunk?",
		"Within the error budget: go on?",
		"Map administrative divisions or postcodes?",
		"Email the secretariat?",
	} {
		if w := person.KeptBy(text); w != "" {
			t.Errorf("%q was kept by %q", text, w)
		}
	}
}
