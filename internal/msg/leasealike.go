package msg

import (
	"slices"
	"strings"
	"unicode"
)

// Keys that look like one another. A lease guards what its key says, so two sessions that spell one
// thing two ways both hold it and neither hears of the other. Nothing here decides who holds a key:
// it is for a warning, so it would rather miss a pair than cry wolf about two servers of one name.

// leaseKeyGeneric are words that say what is done to a thing, or where, and never which thing.
var leaseKeyGeneric = map[string]bool{"build": true, "deploy": true, "lease": true, "load": true, "main": true, "merge": true, "migrate": true,
	"prod": true, "production": true, "release": true, "restart": true, "rollout": true, "run": true, "stage": true, "staging": true, "test": true}

// leaseKeyWords is a key's words: lowercase, split at everything but letters and digits, each without
// a plural s.
func leaseKeyWords(key string) []string {
	ws := strings.FieldsFunc(strings.ToLower(key), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range ws {
		if len(w) > 3 && !strings.HasSuffix(w, "ss") {
			ws[i] = strings.TrimSuffix(w, "s")
		}
	}
	return ws
}

// SameLeaseThing reports whether two different keys look like two spellings of one thing: the same
// words (deploy:prod/api, deploy-prod-api), or all the words of one in a row inside the other
// (register-users, load:prod/db/register-users, register-users-2). The words in common must name
// something: two of them that are not all generic, or a single long one that ends the longer key.
func SameLeaseThing(a, b string) bool {
	if a == b || IsLineKey(a) || IsLineKey(b) || strings.HasPrefix(a, OwnerPrefix) || strings.HasPrefix(b, OwnerPrefix) {
		return false
	}
	short, long := leaseKeyWords(a), leaseKeyWords(b)
	if len(short) > len(long) {
		short, long = long, short
	}
	named := slices.ContainsFunc(short, func(w string) bool { return !leaseKeyGeneric[w] })
	if !named {
		return slices.Equal(short, long) && len(short) > 0
	}
	at := -1
	for i := 0; i+len(short) <= len(long) && at < 0; i++ {
		if slices.Equal(short, long[i:i+len(short)]) {
			at = i
		}
	}
	switch {
	case at < 0:
		return false
	case len(short) == len(long):
		return true
	case len(short) == 1:
		return len([]rune(short[0])) >= 6 && at == len(long)-1
	}
	return true
}

// AlikeLeases are the leases held now by others than me on keys that look like key, one for each key.
func AlikeLeases(live []Lease, key, me string) []Lease {
	var out []Lease
	for _, h := range Holders(live) {
		if h.By != me && SameLeaseThing(key, h.Key) {
			out = append(out, h)
		}
	}
	return out
}
