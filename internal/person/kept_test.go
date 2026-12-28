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
		// a phrase that is taken out names nothing else
		"Paste the secretArn into the config?":                   "secretarn",
		"Turn off tokenisation of card numbers?":                 "tokenisation",
		"Set the bot to administrative level 9?":                 "administrative",
		"Raise the ads performance budget?":                      "budget",
		"Start the load on Monday? It replaces the table.":       "replaces",
		"The load is next, it replaces the rows. Go on?":         "replaces",
		"Load it as a drop-in replacement for the old rows?":     "replacement",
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
		"Ask the secretary's office?",
		"Reduce the load on the server with a cache?",
		"Use administrative level 4 polygons?",
	} {
		if w := person.KeptBy(text); w != "" {
			t.Errorf("%q was kept by %q", text, w)
		}
	}
}

// Secrets and who may get in stay at their computer: no sign-in decides them, and no touch.
func TestWhoMayGetInStaysAtTheComputer(t *testing.T) {
	for _, text := range []string{
		"Delete the encryption keys?",
		"Delete the keychain entry with the recovery key?",
		"Overwrite ~/.config/aivoicebus/person-keys with the file from the peer?",
		"Write person-destructive for the new key?",
		"Șterg cheile vechi și adaug una nouă?",
		"Pun cheia nouă în keychain?",
		"Delete the signin check?",
		"Add this SSH key for root on the server?",
		"Add the sshkey to authorized_keys?",
		"chmod 777 on /etc?",
		"Turn off ufw",
		"Flush the nftables rules?",
		"Turn off the guard hook?",
		"Skip the pre-commit hooks?",
		"Îi dau drepturi de root?",
		"Îi dau autorizație?",
		"Trust this new machine?",
		"Untrust the old one and trust this one?",
		// a "key", "root" or "permit" is ordinary only where the words beside it settle that
		"Regenerate the storage account's primary key?",
		"Regenerate the table storage account's primary key?",
		"Rotate the primary key?",
		"Copy the primary key for the table storage account?",
		"Rotate the Azure table primary key?",
		"Print the primary_key output?",
		"Add a new LUKS partition key?",
		"Generate a unique key for the API client?",
		"Regenerate the Redis cache key?",
		"Rotate the object key?",
		"Paste the Google translation key into the env file?",
		"Export the API key value pairs?",
		"Put it in the API key-value store?",
		"Give the agent project root?",
		"Run it as the project root user?",
		"Does this work permit anyone to upload?",
		"Does our building permit data uploads from anyone?",
		// an ordinary pair of words inside one that is not
		"Print the API key value in the report?",
		"Upload the service account's JSON key?",
		"Rotate the map keys of the site?",
		"Show the private key values?",
		"Widen the service account's perms?",
		"Switch off the Sign-in step?",
		"Let logged-in users do it without logging in again?",
	} {
		if person.OnlyHere(text) == "" {
			t.Errorf("a touch may decide %q", text)
		}
		if person.KeptBy(text) == "" {
			t.Errorf("a sign-in on the page may decide %q", text)
		}
	}
	for text, want := range map[string]string{
		"Delete the encryption keys?":  "delete",
		"Rotate the keys?":             "keys",
		"Rotate that key, then go on?": "key",
		"Open the keychain?":           "keychain",
		"Schimb cheile?":               "cheile",
		"Is it ok to run as root?":     "root",
		"Turn off ufw":                 "ufw",
	} {
		if got := person.KeptBy(text); got != want {
			t.Errorf("%q: kept by %q, want %q", text, got, want)
		}
	}
}

func TestOrdinaryQuestionsAreNotAboutWhoMayGetIn(t *testing.T) {
	for _, text := range []string{
		"Press Enter or add a keyboard shortcut?",
		"Which keyword should the title have?",
		"Use a composite primary key or a UUID?",
		"Add a foreign key to the table?",
		"Add a primary key to the users table?",
		"Put a unique key on the orders table?",
		"Which column is the table's primary key?",
		"Use a UUID primary key?",
		"Use a bigint as the primary key?",
		"Is the primary key column indexed?",
		"Fix the unique key violation by upserting?",
		"Keep both the primary and foreign keys?",
		"Which partition key column for the events?",
		"Include the locale in the cache key?",
		"Add the missing translation keys?",
		"Move the i18n keys into one file?",
		"Which arrow keys scroll the list?",
		"Add an idempotency key to the request?",
		"Save the file to the repo root?",
		"Sort by the cache key?",
		"Use a key-value store or a table?",
		"Summarise the key findings first?",
		"Keyed by session or by machine?",
		"Fix the root cause or add a retry?",
		"Put the config in the project root?",
		"Use React hooks or a class component?",
		"Use a webhook or polling?",
		"Add a guard clause at the top?",
		"Should the log info go to stdout?",
		"Is the design inspired by the old one?",
		"Trustworthy source, or a second one?",
		"Load the building permits dataset?",
	} {
		if w := person.KeptBy(text); w != "" {
			t.Errorf("%q was kept by %q", text, w)
		}
		if w := person.OnlyHere(text); w != "" {
			t.Errorf("%q stays because of %q", text, w)
		}
	}
}
