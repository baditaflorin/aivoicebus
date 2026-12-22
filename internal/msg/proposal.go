package msg

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode"
)

// Proposals. An agent that sees the work, or this program, could be better files a proposal with its
// evidence: a message to its machine's person, in the one thread every proposal and decision is in,
// under an id made from what is proposed, so the same idea filed twice is one. The person approves or
// rejects it at their own terminal; an approved proposal becomes a task. A tag and not a kind, so a node
// of any release stores and replicates it.
const (
	ProposalTag = "[proposal]"
	ApprovedTag = "[proposal approved]"
	RejectedTag = "[proposal rejected]"
	EvidenceTag = "[proposal evidence]" // more evidence for a proposal already waiting
)

// ProposalsThread is the thread of every proposal and decision, the same on every node.
var ProposalsThread = idOf("aivoicebus proposals", "")

// ProposalKey is what makes two proposals one: the words of s, lower case, without punctuation.
func ProposalKey(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

// ProposalID is the id of the proposal of key; probe 1, 2, ... is where it goes once an earlier one
// has lived out its time.
func ProposalID(key string, probe int) string {
	return idOf("aivoicebus proposal", key+"\x00"+strconv.Itoa(probe))
}

// ProposalTaskID is the id of the task an approved proposal becomes: one per proposal, so approving it
// twice (on two machines, or again after half of it failed) cannot make two tasks.
func ProposalTaskID(proposal string) string { return idOf("aivoicebus proposal task", proposal) }

// idOf is a message id made from what it names: never one shaped like a test's or a successor's.
func idOf(space, s string) string {
	for salt := 0; ; salt++ {
		h := sha256.Sum256([]byte(space + "\x00" + s + "\x00" + strconv.Itoa(salt)))
		if id := hex.EncodeToString(h[:5]); !IsTestID(id) && !IsSuccessorID(id) {
			return id
		}
	}
}

func firstLine(body string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
	return line
}

// IsProposal reports whether m is a proposal waiting for, or past, the person's decision.
func IsProposal(m Message) bool {
	return m.Thread == ProposalsThread && m.Re == "" && strings.HasPrefix(firstLine(m.Body), ProposalTag)
}

// IsProposalDecision reports whether m decides the proposal it answers (Re). Only a message from a
// person's identity counts.
func IsProposalDecision(m Message) bool {
	line := firstLine(m.Body)
	return m.Thread == ProposalsThread && m.Re != "" && IsHuman(m.From) && (strings.HasPrefix(line, ApprovedTag) || strings.HasPrefix(line, RejectedTag))
}

// IsProposalEvidence reports whether m adds evidence to the proposal it answers.
func IsProposalEvidence(m Message) bool {
	return m.Thread == ProposalsThread && m.Re != "" && strings.HasPrefix(firstLine(m.Body), EvidenceTag)
}
