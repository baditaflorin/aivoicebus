package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

// Proposals (msg/proposal.go). Agents file and read them; approving and rejecting are the person's,
// typed at their own terminal with the approver passphrase, as `approve` and `deny` are. The decision
// is signed with that key and counts only where the signature verifies.

const proposalUsage = `usage: proposal add "what should change" --evidence "what shows it" [--evidence ...] [--key NAME] [--for MACHINE] | list [--all] [--json] | show ID | approve ID | reject ID ["why"]`

const (
	proposalTitleRunes    = 120
	proposalEvidenceRunes = 300
	proposalEvidenceMax   = 8
)

func init() { agentReads["proposal"] = true } // `proposal list` and `show` are read into an agent's context

// The states of a proposal.
const (
	proposalOpen     = "open"
	proposalApproved = "approved"
	proposalRejected = "rejected"
	proposalGone     = "expired" // lived out its time, or withdrawn: it can be filed again
)

type proposal struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	Title    string    `json:"title"`
	For      string    `json:"for"`
	From     string    `json:"from"`
	At       time.Time `json:"at"`
	Evidence []string  `json:"evidence"`
	Decision string    `json:"decision,omitempty"` // what the person's decision says after its tag
	// Unchecked names a sender of a decision that did not count: this machine could not check it.
	Unchecked string `json:"unchecked,omitempty"`
	m         msg.Message
}

func proposalCmd(args []string, s Streams) error {
	if len(args) == 0 {
		return outbox.Usagef(proposalUsage)
	}
	switch args[0] {
	case "add":
		return proposalAdd(args[1:], s)
	case "list":
		return proposalList(args[1:], s)
	case "show":
		return proposalShow(args[1:], s)
	case "approve", "reject":
		return proposalDecide(args[0], args[1:], s)
	}
	return outbox.Usagef(proposalUsage)
}

// readProposals is every proposal the nodes hold, oldest first, with what was said about each.
func readProposals(c *client.Client, now time.Time) ([]*proposal, error) {
	ms, err := c.Thread(msg.ProposalsThread)
	if err != nil {
		return nil, err
	}
	var out []*proposal
	byID := map[string]*proposal{}
	key, _ := config.ApproverPublic() // no approver key here: no decision can be checked here
	for _, m := range ms {
		if !msg.IsProposal(m) {
			continue
		}
		text, held := view.Shown(m) // what is held from agents stays held here
		p := &proposal{ID: m.ID, Status: proposalOpen, From: m.From, At: m.At, For: msg.HostOf(m.From), Evidence: []string{}, m: m}
		lines := strings.Split(strings.TrimSpace(view.Sanitise(text)), "\n")
		p.Title = view.OneLine(strings.TrimSpace(strings.TrimPrefix(lines[0], msg.ProposalTag)), proposalTitleRunes)
		if !held {
			for _, l := range lines[1:] {
				if host, ok := strings.CutPrefix(l, "for: "); ok && msg.TargetProblem(host) == "" {
					p.For = strings.TrimSpace(host)
				} else if e, ok := strings.CutPrefix(l, "evidence: "); ok {
					p.Evidence = append(p.Evidence, view.OneLine(e, proposalEvidenceRunes))
				}
			}
		}
		if exp, ok := m.ExpiresAt(); m.Retracted != nil || (ok && now.After(exp)) {
			p.Status = proposalGone
		}
		byID[m.ID], out = p, append(out, p)
	}
	for _, m := range ms {
		p := byID[m.Re]
		if p == nil || m.Retracted != nil {
			continue
		}
		text, held := view.Shown(m)
		lines := strings.Split(strings.TrimSpace(view.Sanitise(text)), "\n")
		switch {
		case msg.IsProposalDecision(m) && p.Status == proposalOpen:
			if !msg.CheckDecision(p.m, m, key) {
				p.Unchecked = view.Name(m.From, msg.MaxIdentity)
				break
			}
			// Signed by this machine's person: read what was signed, not what is shown of it.
			lines = strings.Split(strings.TrimSpace(view.Sanitise(m.Body)), "\n")
			if why, ok := strings.CutPrefix(lines[0], msg.ApprovedTag); ok {
				p.Status, p.Decision = proposalApproved, view.OneLine(strings.TrimSpace(why), proposalEvidenceRunes)
			} else if why, ok := strings.CutPrefix(lines[0], msg.RejectedTag); ok {
				p.Status, p.Decision = proposalRejected, view.OneLine(strings.TrimSpace(why), proposalEvidenceRunes)
			}
		case msg.IsProposalEvidence(m) && !held:
			for _, l := range lines[1:] {
				if e, ok := strings.CutPrefix(l, "evidence: "); ok {
					if e = view.OneLine(e, proposalEvidenceRunes); !slices.Contains(p.Evidence, e) {
						p.Evidence = append(p.Evidence, e)
					}
				}
			}
		}
	}
	return out, nil
}

func findProposal(ps []*proposal, id string) *proposal {
	for _, p := range ps {
		if p.ID == id {
			return p
		}
	}
	return nil
}

type evidenceFlag []string

func (e *evidenceFlag) String() string { return strings.Join(*e, "; ") }
func (e *evidenceFlag) Set(v string) error {
	if v = view.OneLine(v, proposalEvidenceRunes); v != "" && !slices.Contains(*e, v) {
		*e = append(*e, v)
	}
	return nil
}

func evidenceLines(es []string) string {
	var b strings.Builder
	for _, e := range es {
		b.WriteString("\nevidence: " + e)
	}
	return b.String()
}

func proposalAdd(args []string, s Streams) error {
	fs := newFlagSet("proposal add")
	var evidence evidenceFlag
	fs.Var(&evidence, "evidence", "what shows it is worth doing: a measure, a message id, a log line without secrets (repeatable)")
	keyFlag := fs.String("key", "", "what makes this proposal the same as another, when the words may differ (default: the title's words)")
	host := fs.String("for", "", "the machine the task goes to once approved (default: this one)")
	var words []string
	if err := parseInterleaved(fs, args, s, &words); err != nil {
		return err
	}
	title := view.OneLine(strings.Join(words, " "), proposalTitleRunes)
	key := msg.ProposalKey(title)
	if *keyFlag != "" {
		key = msg.ProposalKey(*keyFlag)
	}
	if title == "" || key == "" || len(evidence) == 0 {
		return outbox.Usagef("a proposal needs what should change and at least one --evidence: %s", proposalUsage)
	}
	if len(evidence) > proposalEvidenceMax {
		return outbox.Usagef("at most %d --evidence: keep what shows it best", proposalEvidenceMax)
	}
	c, err := sessionClient()
	if err != nil {
		return err
	}
	me := identity.Me()
	target := strings.ToLower(strings.TrimSpace(*host))
	if target == "" {
		target = msg.HostOf(me)
	}
	if msg.TargetProblem(target) != "" || strings.Contains(target, "/") {
		return outbox.Usagef("--for names one machine, not %s (`aivoicebus who` lists them)", view.Name(target, msg.MaxIdentity))
	}
	now := time.Now()
	ps, err := readProposals(c, now)
	if err != nil {
		return err
	}
	for probe := 0; probe < 32; probe++ {
		id := msg.ProposalID(key, probe)
		switch p := findProposal(ps, id); {
		case p == nil:
			plan, err := outbox.Prepare(c, outbox.Request{To: msg.HumanOf(me), Thread: msg.ProposalsThread, TTL: "30d", TargetSaid: true,
				Body: msg.ProposalTag + " " + title + "\nfor: " + target + evidenceLines(evidence)}, s.Err)
			if err != nil {
				return err
			}
			plan.Msg.ID = id
			if _, err := plan.SendOnce(c); err != nil {
				if client.IDTaken(err) { // filed by someone else a moment ago
					return fmt.Errorf("this was just proposed by another session (%s): run it again to add your evidence", id)
				}
				return err
			}
			fmt.Fprintf(s.Out, "proposal %s filed: it waits for the person (aivoicebus proposal list)\n", id)
			return nil
		case p.Status == proposalGone:
			continue
		case p.Status != proposalOpen:
			fmt.Fprintf(s.Out, "proposal %s was already %s by the person: nothing filed (aivoicebus proposal show %s)\n", id, p.Status, id)
			return nil
		default:
			fresh := slices.DeleteFunc(slices.Clone([]string(evidence)), func(e string) bool { return slices.Contains(p.Evidence, e) })
			if len(fresh) == 0 {
				fmt.Fprintf(s.Out, "proposal %s already waits for the person, with this evidence: nothing added\n", id)
				return nil
			}
			plan, err := outbox.Prepare(c, outbox.Request{To: p.m.To, Re: id, Thread: msg.ProposalsThread, TargetSaid: true,
				Body: msg.EvidenceTag + evidenceLines(fresh)}, s.Err)
			if err != nil {
				return err
			}
			if _, err := plan.Send(c); err != nil {
				return err
			}
			fmt.Fprintf(s.Out, "proposal %s already waits for the person: added your evidence to it\n", id)
			return nil
		}
	}
	return errors.New("this has been proposed too many times over: ask the user directly")
}

// parseInterleaved parses flags wherever they stand among the words.
func parseInterleaved(fs *flag.FlagSet, args []string, s Streams, words *[]string) error {
	for {
		if err := parseFlags(fs, args, s); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return nil
		}
		*words = append(*words, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func proposalList(args []string, s Streams) error {
	fs := newFlagSet("proposal list")
	all := fs.Bool("all", false, "also the approved, rejected and expired ones")
	asJSON := fs.Bool("json", false, "print them as JSON")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return outbox.Usagef(proposalUsage)
	}
	c, err := sessionClient()
	if err != nil {
		return err
	}
	now := time.Now()
	ps, err := readProposals(c, now)
	if err != nil {
		return err
	}
	if !*all {
		ps = slices.DeleteFunc(ps, func(p *proposal) bool { return p.Status != proposalOpen })
	}
	if *asJSON {
		if ps == nil {
			ps = []*proposal{}
		}
		return writeJSON(s.Out, ps)
	}
	if len(ps) == 0 {
		fmt.Fprintln(s.Out, "no proposal waits for the person")
		return nil
	}
	fmt.Fprintln(s.Out, view.StyleOf(s.Out).UntrustedBanner())
	for _, p := range ps {
		fmt.Fprintf(s.Out, "%s  %-8s %d evidence  %s  from %s  %s\n", p.ID, p.Status, len(p.Evidence), view.When(p.At, now), view.Name(p.From, msg.MaxIdentity), p.Title)
	}
	return nil
}

func printProposal(w io.Writer, p *proposal) {
	fmt.Fprintf(w, "proposal %s (%s), from %s on %s, for %s\n%s\n", p.ID, p.Status, view.Name(p.From, msg.MaxIdentity), p.At.Local().Format("Jan 2 15:04"), view.Name(p.For, msg.MaxIdentity), p.Title)
	for _, e := range p.Evidence {
		fmt.Fprintln(w, "  evidence:", e)
	}
	if p.Decision != "" {
		fmt.Fprintln(w, "  decision:", p.Decision)
	}
	if p.Unchecked != "" && p.Status == proposalOpen {
		fmt.Fprintf(w, "  not counted: a decision from %s that this machine's approver key did not sign (the person decides on %s)\n", p.Unchecked, view.Name(msg.HostOf(p.m.To), msg.MaxIdentity))
	}
}

func proposalShow(args []string, s Streams) error {
	if len(args) != 1 || !msg.ValidID(args[0]) {
		return outbox.Usagef(proposalUsage)
	}
	c, err := sessionClient()
	if err != nil {
		return err
	}
	ps, err := readProposals(c, time.Now())
	if err != nil {
		return err
	}
	p := findProposal(ps, args[0])
	if p == nil {
		return outbox.NotFoundf("%s is not a proposal the nodes hold: `aivoicebus proposal list --all` lists them", args[0])
	}
	fmt.Fprintln(s.Out, view.StyleOf(s.Out).UntrustedBanner())
	printProposal(s.Out, p)
	return nil
}

// proposalDecide is the person's approve or reject.
func proposalDecide(word string, args []string, s Streams) error {
	if err := personOnly("proposal " + word); err != nil {
		return err
	}
	if len(args) == 0 || !msg.ValidID(args[0]) || (word == "approve" && len(args) != 1) {
		return outbox.Usagef(proposalUsage)
	}
	id, why := args[0], view.OneLine(strings.Join(args[1:], " "), proposalEvidenceRunes)
	c, err := client.FromEnv()
	if err != nil {
		return err
	}
	ps, err := readProposals(c, time.Now())
	if err != nil {
		return err
	}
	p := findProposal(ps, id)
	switch {
	case p == nil:
		return outbox.NotFoundf("%s is not a proposal the nodes hold: `aivoicebus proposal list --all` lists them", id)
	case p.m.To != msg.HumanOf(identity.Me()):
		return fmt.Errorf("proposal %s waits for the person on %s, and only there can the signature of a decision be checked: run `aivoicebus proposal %s %s` on that machine", id, view.Name(msg.HostOf(p.m.To), msg.MaxIdentity), word, id)
	case p.Status != proposalOpen:
		return fmt.Errorf("proposal %s is %s already: `aivoicebus proposal show %s` says what was decided", id, p.Status, id)
	}
	fmt.Fprintln(s.Err, view.UntrustedBanner)
	printProposal(s.Err, p)
	pass, err := readPassphrase(fmt.Sprintf("Approver passphrase, to %s it: ", word))
	if err != nil {
		return fmt.Errorf("proposal %s needs a person at a terminal: %v", word, err)
	}
	signer, err := config.OpenApprover(pass)
	if err != nil {
		return err
	}
	me := identity.Me()
	human := msg.HumanOf(me)
	decision := msg.RejectedTag + " " + why
	if word == "approve" {
		plan, err := outbox.Prepare(c, outbox.Request{To: p.For, Kind: msg.KindTask, From: human, Queue: true, TargetSaid: true,
			Body: "Approved proposal " + id + ": " + p.Title + evidenceLines(p.Evidence)}, s.Err)
		if err != nil {
			return err
		}
		plan.Msg.ID = msg.ProposalTaskID(id)
		if _, err := plan.SendOnce(c); err != nil && !client.IDTaken(err) { // taken: the task was sent before
			return err
		}
		decision = msg.ApprovedTag + " task " + plan.Msg.ID
	}
	// The decision goes to whoever filed it, signed.
	plan, err := outbox.Prepare(c, outbox.Request{To: p.From, Re: id, Thread: msg.ProposalsThread, Kind: msg.KindAnswer, From: human, TargetSaid: true,
		Body: msg.SignedDecision(p.m, decision, signer)}, io.Discard)
	if err != nil {
		return err
	}
	if _, err := plan.Send(c); err != nil {
		return err
	}
	_ = c.Ack(id, human)
	config.Audit(me, "proposal-"+word, "proposal "+id+" from "+p.From)
	if word == "approve" {
		fmt.Fprintf(s.Out, "approved %s: sent to %s as task %s (aivoicebus status %s)\n", id, view.Name(p.For, msg.MaxIdentity), msg.ProposalTaskID(id), msg.ProposalTaskID(id))
		return nil
	}
	fmt.Fprintf(s.Out, "rejected %s\n", id)
	return nil
}
