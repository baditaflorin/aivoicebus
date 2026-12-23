package msg

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Proposals. An agent that sees the work, or this program, could be better files a proposal with its
// evidence: a message to its machine's person, in the one thread every proposal and decision is in,
// under an id made from what is proposed, so the same idea filed twice is one. The person approves or
// rejects it at their own terminal, on the machine where it waits; an approved proposal becomes a task.
// A tag and not a kind, so a node of any release stores and replicates it.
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

// A decision counts only with the approver key's signature: any holder of a machine token can send a
// message that names itself the person. The tag and the signed text are not an approval's
// (approval.go), so such a signature runs no task and installs no token, and a node, which keeps
// approval signatures out of ordinary messages, stores this one.
const proposalSigTag = "[proposal-sig v1 "

// proposalStatement is what is signed: the proposal as it was filed (its id comes from its words, so
// the time tells it from a later one of the same words) and the decision's own line.
func proposalStatement(proposal Message, line string) []byte {
	return []byte("aivoicebus-proposal v1\n" + proposal.ID + "\n" + proposal.At.UTC().Format(time.RFC3339Nano) + "\n" + line)
}

// SignedDecision is the body of the person's decision on proposal: line, and key's signature.
func SignedDecision(proposal Message, line string, key ed25519.PrivateKey) string {
	line = strings.TrimSpace(line)
	return line + "\n" + proposalSigTag + base64.StdEncoding.EncodeToString(ed25519.Sign(key, proposalStatement(proposal, line))) + "]"
}

// CheckDecision reports whether d is a decision on proposal signed by key.
func CheckDecision(proposal, d Message, key ed25519.PublicKey) bool {
	line, rest, _ := strings.Cut(strings.TrimSpace(d.Body), "\n")
	b64, ok := strings.CutPrefix(strings.TrimSpace(rest), proposalSigTag)
	if !ok || !IsProposalDecision(d) || d.Re != proposal.ID || len(key) != ed25519.PublicKeySize {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(b64, "]"))
	return err == nil && ed25519.Verify(key, proposalStatement(proposal, strings.TrimSpace(line)), sig)
}
