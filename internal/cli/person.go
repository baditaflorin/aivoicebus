package cli

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/person"
	"github.com/baditaflorin/aivoicebus/internal/view"
)

const personUsage = `usage:
  aivoicebus person init [--name NAME]          make this Mac's fingerprint key (Secure Enclave) and enrol it here
  aivoicebus person show                        this Mac's key, and the line to type on your other machines
  aivoicebus person list                        the keys enrolled here (the Macs whose fingerprint this machine believes)
  aivoicebus person trust NAME PUBLIC-KEY       enrol another Mac's key here (you type its fingerprint to confirm)
  aivoicebus person untrust NAME                forget a key (a lost or replaced Mac)
  aivoicebus person test                        sign a made-up challenge with your finger and check it, sending nothing

  aivoicebus person passkey trust NAME PUBLIC-KEY PAGE   believe answers and messages signed with a passkey on that web page
  aivoicebus person passkey list | untrust NAME
  aivoicebus person passkey enrol-on HOST...   enrol this machine's passkey on other Macs over ssh, from here
  aivoicebus person questions [take [ID]]       the questions kept for that page; take: ask them in the app instead

  Destructive questions (delete, spend, release, publish), answered away from the computer that asks. Off until you
  turn it on, on that computer:
  aivoicebus person passkey allow-destructive NAME     a touch per answer on the web page (its dialog shows no words)
  aivoicebus person allow-destructive NAME [--host H]  or with another Mac's fingerprint key (its dialog shows them)
  aivoicebus person [passkey] disallow-destructive NAME
  aivoicebus person answer [ID]                 on that other Mac: read the waiting ones and sign one with your finger

  aivoicebus say --to TARGET "text"             send as yourself: you touch the sensor, readers see [FROM THE PERSON]

A message from you is otherwise a message from one of the sessions on your Mac, and any of them (an agent
that a web page talked into it, say) can write the same words. A fingerprint mark cannot be made by them:
the key is in the Secure Enclave and signs only with your finger.`

// personCmd is `aivoicebus person ...`: the person's fingerprint key and the list of the keys this
// machine believes.
func personCmd(args []string, s Streams) error {
	if len(args) == 0 || wantsHelp(args) {
		fmt.Fprintln(s.Out, personUsage)
		if len(args) == 0 {
			return exitError{2}
		}
		return nil
	}
	switch args[0] {
	case "init":
		return personInit(args[1:], s)
	case "show":
		return personShow(args[1:], s)
	case "list":
		return personList(args[1:], s)
	case "trust":
		return personTrust(args[1:], s)
	case "untrust":
		return personUntrust(args[1:], s)
	case "test":
		return personTest(args[1:], s)
	}
	switch args[0] {
	case "passkey":
		return personPasskey(args[1:], s)
	case "questions":
		return personQuestions(args[1:], s)
	case "answer":
		return personAnswer(args[1:], s)
	case "allow-destructive":
		return personAllowKey(args[1:], s)
	case "disallow-destructive":
		if len(args) != 2 {
			return outbox.Usagef("usage: person disallow-destructive NAME")
		}
		return disallowDestroyer(person.TouchKey, args[1], s)
	}
	return outbox.Usagef("unknown person command %q (init, show, list, trust, untrust, test, passkey, questions, answer, allow-destructive or disallow-destructive): `aivoicebus person -h` lists them", args[0])
}

func defaultPersonName() string {
	name := msg.HostOf(identity.Me())
	var b strings.Builder
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() > 40 {
		return b.String()[:40]
	}
	return b.String()
}

func personInit(args []string, s Streams) error {
	fs := newFlagSet("person init")
	name := fs.String("name", "", "what to call this Mac's key (default: this machine's name); other machines show it after [FROM THE PERSON]")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	if *name == "" {
		*name = defaultPersonName()
	}
	if !person.ValidName(*name) {
		return outbox.Usagef("--name is letters, digits and . _ - only, up to 40 characters")
	}
	if err := person.Supported(); err != nil {
		return err
	}
	if person.HasKey() {
		fmt.Fprintln(s.Out, "this Mac has a fingerprint key already: `aivoicebus person show`")
		return nil
	}
	path, built, err := person.Setup()
	if err != nil {
		return err
	}
	if built {
		fmt.Fprintf(s.Out, "built the fingerprint helper (%s)\n", path)
	}
	if err := person.Check(); err != nil {
		return fmt.Errorf("this Mac cannot make the key: %w", err)
	}
	pub, err := person.Generate()
	if err != nil {
		return err
	}
	if _, err := person.Trust(*name, base64.StdEncoding.EncodeToString(pub)); err != nil {
		return err
	}
	config.Audit(identity.Me(), "person init", "fingerprint key "+person.Fingerprint(pub)+" named "+*name)
	fmt.Fprintf(s.Out, "made this Mac's fingerprint key: %s, fingerprint %s\n", *name, person.Fingerprint(pub))
	fmt.Fprintln(s.Out, "It lives in the Secure Enclave: it cannot be copied off this Mac and signs only when you touch the sensor.")
	printEnrol(s.Out, *name, pub)
	return nil
}

func printEnrol(w io.Writer, name string, pub []byte) {
	fmt.Fprintf(w, "\nOn every other machine that should believe this Mac, you type (in a terminal there, not through a message):\n\n  aivoicebus person trust %s %s\n\n", name, base64.StdEncoding.EncodeToString(pub))
	fmt.Fprintf(w, "It asks for the fingerprint, which must read %s here and there.\nThen `aivoicebus say --to MACHINE \"text\"` sends a message those machines show as [FROM THE PERSON].\n", person.Fingerprint(pub))
}

// ownKey is this Mac's key (public), the name it is enrolled under here, and the signer.
func ownKey() (person.Signer, []byte, string, error) {
	sg, err := person.Open()
	if err != nil {
		return nil, nil, "", err
	}
	pub, err := sg.Public()
	if err != nil {
		return nil, nil, "", err
	}
	name := ""
	if ks, err := person.Trusted(); err == nil {
		for _, k := range ks {
			if k.ID == person.KeyID(pub) {
				name = k.Name
			}
		}
	}
	return sg, pub, name, nil
}

func personShow(args []string, s Streams) error {
	if len(args) > 0 {
		return outbox.Usagef("usage: person show")
	}
	_, pub, name, err := ownKey()
	if err != nil {
		return err
	}
	if name == "" {
		name = defaultPersonName()
		fmt.Fprintf(s.Err, "note: this Mac's key is not enrolled here yet: `aivoicebus person trust %s %s`\n", name, base64.StdEncoding.EncodeToString(pub))
	}
	fmt.Fprintf(s.Out, "this Mac's fingerprint key: %s, fingerprint %s\n", name, person.Fingerprint(pub))
	printEnrol(s.Out, name, pub)
	return nil
}

func personList(args []string, s Streams) error {
	if len(args) > 0 {
		return outbox.Usagef("usage: person list")
	}
	ks, err := person.Trusted()
	if err != nil {
		return err
	}
	own := ""
	if person.HasKey() {
		if _, pub, _, err := ownKey(); err == nil {
			own = person.KeyID(pub)
		}
	}
	if len(ks) == 0 {
		fmt.Fprintln(s.Out, "no key is enrolled here: nothing shows [FROM THE PERSON] on this machine. `aivoicebus person init` makes this Mac's, `person trust` adds another's.")
		return nil
	}
	for _, k := range ks {
		here := ""
		if k.ID == own {
			here = "  (this Mac)"
		}
		fmt.Fprintf(s.Out, "%-24s %s  enrolled %s%s\n", k.Name, formatFP(k.ID), k.Added, here)
	}
	return nil
}

func formatFP(id string) string {
	if len(id) != 16 {
		return id
	}
	return id[0:4] + "-" + id[4:8] + "-" + id[8:12] + "-" + id[12:16]
}

// fingerAuthorises asks for the person's finger (when this Mac has a key) before a change to the list of
// keys the machine believes, so a process that only runs as the user cannot add its own key.
func fingerAuthorises(s Streams, what string) error {
	if !person.HasKey() {
		return nil
	}
	sg, pub, _, err := ownKey()
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	payload := []byte("aivoicebus-person-v1 admin\n" + what + "\n" + base64.StdEncoding.EncodeToString(nonce[:]))
	fmt.Fprintf(s.Err, "Touch the sensor to confirm: %s\n", what)
	sig, err := sg.Sign("aivoicebus: "+what, payload)
	if err != nil {
		return fmt.Errorf("nothing was changed: %w", err)
	}
	pk, _, err := person.ParsePublic(base64.StdEncoding.EncodeToString(pub))
	if err != nil || !person.Verify(pk, payload, sig) {
		return errors.New("nothing was changed: the signature did not verify; try again")
	}
	return nil
}

func personTrust(args []string, s Streams) error {
	if len(args) != 2 || strings.HasPrefix(args[0], "-") {
		return outbox.Usagef("usage: person trust NAME PUBLIC-KEY   (the line `aivoicebus person show` prints on the other Mac)")
	}
	name, text := args[0], args[1]
	if !person.ValidName(name) {
		return outbox.Usagef("%q is not a name: letters, digits and . _ - only, up to 40 characters", name)
	}
	_, raw, err := person.ParsePublic(text)
	if err != nil {
		return fmt.Errorf("that is %v: copy the whole key from `aivoicebus person show` on the other Mac", err)
	}
	fp := person.Fingerprint(raw)
	fmt.Fprintf(s.Out, "enrol %s\nfingerprint %s\nFrom now on a message signed with this key shows as [FROM THE PERSON], and agents here treat it as you speaking.\n", name, fp)
	got, err := askLine(s, "Type the fingerprint the other Mac shows (`aivoicebus person show` there): ")
	switch {
	case errors.Is(err, errNoTerminal):
		return errors.New("enrolling a key needs you at a terminal, to type its fingerprint: ask the user to run it")
	case err != nil:
		return err
	case strings.ToLower(strings.TrimSpace(got)) != fp:
		return fmt.Errorf("that is not %s: nothing was enrolled. Run `aivoicebus person show` on the other Mac, compare, and try again", fp)
	}
	if err := fingerAuthorises(s, "enrol "+name+" "+fp); err != nil {
		return err
	}
	if _, err := person.Trust(name, text); err != nil {
		return err
	}
	config.Audit(identity.Me(), "person trust", name+" "+fp)
	fmt.Fprintf(s.Out, "enrolled %s (%s)\n", name, fp)
	return nil
}

func personUntrust(args []string, s Streams) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return outbox.Usagef("usage: person untrust NAME")
	}
	ks, err := person.Trusted()
	if err != nil {
		return err
	}
	var fp string
	for _, k := range ks {
		if k.Name == args[0] || k.ID == args[0] {
			fp = formatFP(k.ID)
		}
	}
	if fp == "" {
		return outbox.NotFoundf("no key is enrolled as %s: `aivoicebus person list` shows them", args[0])
	}
	if ok, err := askYesNo(s, "Stop believing "+args[0]+" ("+fp+")? [y/N] "); err != nil || !ok {
		if errors.Is(err, errNoTerminal) {
			return errors.New("removing a key needs you at a terminal: ask the user to run it")
		}
		return errors.New("nothing was changed: try again and answer y to confirm")
	}
	if err := fingerAuthorises(s, "forget "+args[0]+" "+fp); err != nil {
		return err
	}
	if _, err := person.Untrust(args[0]); err != nil {
		return err
	}
	config.Audit(identity.Me(), "person untrust", args[0]+" "+fp)
	fmt.Fprintf(s.Out, "forgot %s: messages signed with it show a mark that is not valid\n", args[0])
	return nil
}

func personTest(args []string, s Streams) error {
	if len(args) > 0 {
		return outbox.Usagef("usage: person test")
	}
	sg, pub, name, err := ownKey()
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	payload := []byte("aivoicebus-person-v1 test\n" + base64.StdEncoding.EncodeToString(nonce[:]))
	fmt.Fprintln(s.Err, "Touch the sensor: a made-up challenge is signed here and checked, nothing is sent.")
	sig, err := sg.Sign("aivoicebus: test the fingerprint key (nothing is sent)", payload)
	if err != nil {
		return err
	}
	pk, _, err := person.ParsePublic(base64.StdEncoding.EncodeToString(pub))
	if err != nil || !person.Verify(pk, payload, sig) {
		return errors.New("the signature did not verify: the key and the helper disagree; try again")
	}
	if name == "" {
		name = "(not enrolled here)"
	}
	fmt.Fprintf(s.Out, "ok: your finger signed a challenge with %s, fingerprint %s, and it verifies\n", name, person.Fingerprint(pub))
	return nil
}

// ruleShown refuses a rule the fingerprint dialog would not show whole (msg.ShownWhole), and says how
// much of it is left for the words after the line that names the rule.
func ruleShown(body string) (string, error) {
	if msg.ShownWhole(body) {
		return body, nil
	}
	head, _, _ := strings.Cut(body, "\n")
	return "", outbox.Usagef("the fingerprint dialog shows %d characters of what you sign, which leaves %d for the words of this rule: say it shorter",
		msg.DialogRunes, msg.DialogRunes-utf8.RuneCountInString(head)-1)
}

// ruleBody checks what say --rule was given and returns the signed text of the rule (msg.RuleBody).
func ruleBody(name, text string, to, ttl *string, off, other bool) (string, error) {
	scope := strings.ToLower(strings.TrimSpace(*to))
	switch {
	case !msg.ValidWantKey(name):
		return "", outbox.Usagef("--rule NAME is letters, digits and . _ : @ - only, at most 64 characters")
	case !msg.RuleScope(scope):
		return "", outbox.Usagef("a standing rule goes to --to all or --to @repo=NAME, the sessions it applies to")
	case other:
		return "", outbox.Usagef("--rule does not combine with --re, --thread, --kind, --prio or --private: run it again without them")
	case off:
		if *ttl == "" {
			*ttl = "30d"
		}
		return ruleShown(msg.RuleBody(name, text, time.Time{}, true))
	case strings.TrimSpace(text) == "":
		return "", outbox.Usagef(`say --rule NAME --to all --ttl 14d "the rule"`)
	}
	d, err := msg.ParseTTL(*ttl)
	if err != nil {
		return "", outbox.Usagef("a standing rule ends: give --ttl (e.g. 14d, at most 30d): %v", err)
	}
	return ruleShown(msg.RuleBody(name, text, time.Now().Add(d), false))
}

// sayCmd is `aivoicebus say`: a message from the person, with their fingerprint's mark on it.
func sayCmd(args []string, s Streams) error {
	fs := newFlagSet("say")
	to := fs.String("to", "", "all | host | host/agent | */agent | host/* | @repo=x | owner:SUBJECT (see: aivoicebus usage); default for --re: whoever wrote that message")
	re := fs.String("re", "", "reply to message id (or its first characters, if they name one message)")
	thread := fs.String("thread", "", "thread id (default: new, or the reply's)")
	prio := fs.String("prio", "", strings.Join(msg.PrioNames(), " | ")+" (default ask)")
	kind := fs.String("kind", "", strings.Join(msg.KindNames(), " | ")+": a task for one session among those it reaches")
	ttl := fs.String("ttl", "", "how long the message stays relevant, e.g. 90m, 2h, 3d")
	queue := fs.Bool("queue", false, "send a selector message even if none of the sessions it matches was seen lately")
	force := fs.Bool("force", false, "send despite the guardrails")
	private := fs.Bool("private", false, "seal the text to the recipient machine's key (one machine or session)")
	dry := fs.Bool("dry-run", false, "check the message and say who it would reach, without asking for your finger or sending")
	rule := fs.String("rule", "", "make it a standing rule of this name, shown to every new session it applies to: with --to all or --to @repo=NAME and --ttl (at most 30d); the same name and --to replaces it")
	off := fs.Bool("off", false, "with --rule: end that rule")
	if err := parseFlags(fs, args, s); err != nil {
		return err
	}
	words, err := trailingFlags(fs, s)
	if err != nil {
		return err
	}
	body := strings.Join(words, " ")
	if body == "-" || body == "" && !*off {
		b, _ := io.ReadAll(s.In)
		body = strings.TrimSpace(string(b))
	}
	switch {
	case *off && *rule == "":
		return outbox.Usagef("--off goes with --rule NAME")
	case *rule != "":
		if body, err = ruleBody(*rule, body, to, ttl, *off, *private || *re != "" || *thread != "" || *kind != "" || *prio != ""); err != nil {
			return err
		}
	}
	var (
		sg   person.Signer
		pub  []byte
		name string
	)
	if !*dry {
		if sg, pub, name, err = ownKey(); err != nil {
			return err
		}
	}
	c, err := client.FromEnv()
	if err != nil {
		return err
	}
	if err := ownerTarget(c, to, kind, &body, *prio, false, s); err != nil {
		return err
	}
	// A rule is for sessions that do not exist yet, so the checks for a target nobody reads are not for it.
	plan, err := outbox.Prepare(c, outbox.Request{To: *to, Body: body, Re: *re, Thread: *thread, Prio: *prio, TTL: *ttl, Kind: *kind,
		Queue: *queue || *rule != "", Force: *force, Authored: *rule == "", ReadWithin: outbox.ReadWithin}, s.Err)
	if err != nil {
		return err
	}
	if *private {
		if t := plan.Msg.To; t == "all" || strings.HasPrefix(t, "@") || strings.HasPrefix(t, "*/") {
			return outbox.Usagef("--private goes to one machine (laptop-b) or one of its sessions, not to %s", t)
		}
	}
	if *dry {
		plan.Describe(s.Out)
		fmt.Fprintln(s.Out, "  mark      your fingerprint would be asked for, and the message would carry it")
		return nil
	}
	m := plan.Msg
	text := m.Body
	if len(text)+1+person.MarkMax > msg.MaxBody {
		return outbox.Usagef("the text is too long for a signed message: %d bytes and a mark must fit in %d", len(text), msg.MaxBody)
	}
	at := time.Now().Unix()
	payload := person.Payload(m, text, at)
	fmt.Fprintf(s.Err, "to %s:\n%s\n\nTouch the sensor to sign and send (nothing goes without it; %s to give up).\n", view.Name(m.To, msg.MaxIdentity), view.OneLine(text, 400), person.SignWait)
	sig, err := sg.Sign(person.Reason(view.Name(msg.ShortTarget(m.To), msg.MaxIdentity), text), payload)
	if err != nil {
		return fmt.Errorf("nothing was sent: %w", err)
	}
	pk, _, err := person.ParsePublic(base64.StdEncoding.EncodeToString(pub))
	if err != nil || !person.Verify(pk, payload, sig) {
		return errors.New("nothing was sent: the signature does not verify against this Mac's own key; try again")
	}
	plan.Msg.Body = person.Attach(text, person.Mark(person.KeyID(pub), at, sig))
	if *private {
		box, err := boxKeyFor(c, msg.HostOf(plan.Msg.To))
		if err != nil {
			return err
		}
		sealed, err := msg.Seal(plan.Msg.Body, box)
		if err != nil {
			return err
		}
		plan.Msg.Body = sealed
	}
	out, err := plan.SendOnce(c)
	if err != nil {
		if client.IDTaken(err) {
			return errors.New("nothing was sent: a node already holds this message's id (a one in a trillion draw, and a signed message cannot change its id): run it again")
		}
		return err
	}
	config.Audit(identity.Me(), "say", "to "+m.To+" as "+name+", message "+out.ID)
	fmt.Fprintln(s.Out, "sent", out.ID, "thread", out.Thread)
	undo := "undo: aivoicebus retract " + out.ID
	switch {
	case *off:
		undo = "the rule is ended: it stands again only if you say it again"
	case *rule != "":
		undo = "end it: aivoicebus say --rule " + *rule + " --to " + *to + " --off (retract " + out.ID + " ends it too; neither brings an older rule back)"
	}
	fmt.Fprintf(s.Err, "  signed with your fingerprint (%s, %s)\n%s\n", name, person.Fingerprint(pub), undo)
	return nil
}
