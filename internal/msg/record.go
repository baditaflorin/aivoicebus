package msg

import (
	"slices"
	"strings"
)

// Some lease keys hold a record, not work: a fact the bus keeps for as long as it is true, such as who answers
// for a subject or what a machine's public SSH key is. Whoever wrote one is not busy with it, and it does not
// say who is on anything. Every place that asks who is at work asks IsRecordKey, so a new kind of record is
// added here and nowhere else.

// SSHKeyPrefix starts the key of a public SSH key record (package sshkeys).
const SSHKeyPrefix = "sshpub:"

var recordPrefixes = []string{OwnerPrefix, SSHKeyPrefix}

// IsRecordKey reports whether a lease on key is a record rather than work in hand.
func IsRecordKey(key string) bool {
	return slices.ContainsFunc(recordPrefixes, func(p string) bool { return strings.HasPrefix(key, p) })
}
