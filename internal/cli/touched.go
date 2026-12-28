package cli

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/baditaflorin/aivoicebus/internal/client"
	"github.com/baditaflorin/aivoicebus/internal/config"
	"github.com/baditaflorin/aivoicebus/internal/identity"
	"github.com/baditaflorin/aivoicebus/internal/msg"
	"github.com/baditaflorin/aivoicebus/internal/outbox"
	"github.com/baditaflorin/aivoicebus/internal/person"
)

// The person's side of an answer with a touch of its own (docs/passkey-destructive-answers.md): turning it on for a
// passkey or a fingerprint key on this machine, and `person answer`, which signs one with this Mac's fingerprint key.

const destroyWarning = "From now on an answer signed with it may approve what deletes, spends, releases, publishes or cannot be undone, in your sessions on this computer.\n" +
	"Passwords, keys, secrets and access stay here all the same.\n"

// ownCommand refuses an agent: what follows is the person's to do.
func ownCommand() error {
	if yes, why := agentCaller(); yes {
		return fmt.Errorf("this is the person's own command and it was run by an agent (%s): ask the user to run it in their own terminal", why)
	}
	return nil
}

// allowDestroyer asks the person, at a terminal, to type d's fingerprint, and records that it may approve.
func allowDestroyer(d person.Destroyer, warning string, s Streams) error {
	fp := formatFP(d.ID)
	fmt.Fprintf(s.Out, "let %s approve destructive answers on this computer\nfingerprint %s\n%s%s", d.Name, fp, destroyWarning, warning)
	got, err := askLine(s, "Type that fingerprint to confirm: ")
	switch {
	case errors.Is(err, errNoTerminal):
		return errors.New("turning this on needs you at a terminal: ask the user to run it")
	case err != nil:
		return err
	case strings.ToLower(strings.TrimSpace(got)) != fp:
		return errors.New("that is not the fingerprint: nothing was changed. Compare it and try again")
	}
	if err := fingerAuthorises(s, "allow destructive answers from "+d.Name+" "+fp); err != nil {
		return err
	}
	if err := person.AllowDestroyer(d); err != nil {
		return err
	}
	config.Audit(identity.Me(), "person allow-destructive", d.Way+" "+d.Name+" "+fp)
	fmt.Fprintf(s.Out, "allowed. To take it back: aivoicebus person %sdisallow-destructive %s\n", map[string]string{person.TouchPasskey: "passkey "}[d.Way], d.Name)
	return nil
}

func disallowDestroyer(way, name string, s Streams) error {
	ok, err := person.DisallowDestroyer(way, name)
	switch {
	case err != nil:
		return err
	case !ok:
		return outbox.NotFoundf("%s approves no destructive answers here: `aivoicebus person list` shows the keys and `aivoicebus person passkey list` the passkeys", name)
	}
	config.Audit(identity.Me(), "person disallow-destructive", way+" "+name)
	fmt.Fprintf(s.Out, "%s approves no destructive answers here any more\n", name)
	return nil
}

// personAllowKey is `person allow-destructive NAME [--host HOST]`, for the fingerprint key of another Mac.
func personAllowKey(args []string, s Streams) error {
	const usage = "usage: person allow-destructive NAME [--host HOST]   (NAME as in `person list`, HOST that Mac's name on the mesh, when it differs)"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return outbox.Usagef("%s", usage)
	}
	fs := newFlagSet("person allow-destructive")
	host := fs.String("host", "", "the Mac's name on the mesh (default: NAME)")
	if err := parseFlags(fs, args[1:], s); err != nil {
		return err
	}
	if err := ownCommand(); err != nil {
		return err
	}
	if *host == "" {
		*host = args[0]
	}
	ks, err := person.Trusted()
	if err != nil {
		return err
	}
	for _, k := range ks {
		if k.Name == args[0] {
			return allowDestroyer(person.Destroyer{Way: person.TouchKey, Name: k.Name, ID: k.ID, Host: *host},
				"Its Touch ID dialog shows the words. Any program running as you on that Mac can ask for your finger with words of its own:\na dialog you did not start is a no.\n", s)
		}
	}
	return outbox.NotFoundf("no key is enrolled as %s: `aivoicebus person list` shows them", args[0])
}

func allowPasskey(name string, s Streams) error {
	ks, err := person.Passkeys()
	if err != nil {
		return err
	}
	for _, k := range ks {
		if k.Name == name {
			return allowDestroyer(person.Destroyer{Way: person.TouchPasskey, Name: k.Name, ID: k.ID},
				"Its dialog shows no words: whoever takes over the page can show you one question and have your finger sign an answer to another.\n", s)
		}
	}
	return outbox.NotFoundf("no passkey is enrolled as %s: `aivoicebus person passkey list` shows them", name)
}

// asked is one question that waits for this Mac's finger.
type asked struct {
	person.Question
	from string
	asks []person.Ask
}

// waitingForMe are the questions machines left for `person answer` here, oldest first. Any peer can write here, so a
// question counts only from the inbox of its own machine and id (person.QuestionBox), and only that inbox takes it
// back. One with anything beyond what is printed is not listed: its words are what the answer signs.
func waitingForMe(c *client.Client, me string, now time.Time) ([]asked, error) {
	ms, err := c.Peek(me)
	if err != nil {
		return nil, err
	}
	open, over := map[string]asked{}, map[[2]string]bool{}
	for _, m := range ms {
		switch person.WireKind(m.Body) {
		case person.WireAsk:
			var a asked
			if person.Unwire(m.Body, &a.Question) != nil || json.Unmarshal([]byte(a.Asked), &a.asks) != nil || len(a.asks) == 0 {
				continue
			}
			if printed, err := json.Marshal(a.asks); err == nil && string(printed) == a.Asked && a.Machine != "" &&
				msg.HostOf(m.From) == a.Machine && m.From == person.QuestionBox(a.Machine, a.ID) &&
				slices.Contains(a.By, person.TouchKey) && now.Sub(a.At) < person.HoldTTL {
				a.from = m.From
				open[a.ID] = a
			}
		case person.WireOutcome:
			var o person.Outcome
			if person.Unwire(m.Body, &o) == nil && o.ID != "" {
				over[[2]string{m.From, o.ID}] = true
			}
		}
	}
	var out []asked
	for id, a := range open {
		if !over[[2]string{a.from, id}] {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// visible is s with every character that could move, hide or reorder what is read written out. A question comes from an
// agent, and what the person reads must be what they sign.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r != '\n' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)) {
			fmt.Fprintf(&b, "\\u{%04X}", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func oneVisibleLine(s string, max int) string {
	r := []rune(visible(strings.Join(strings.Fields(s), " ")))
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return string(r)
}

// chosen reads what the person typed for a: numbers of its options, or their own words.
func chosen(a person.Ask, typed string) string {
	var labels []string
	for _, f := range strings.Split(typed, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 1 || n > len(a.Options) {
			return typed
		}
		labels = append(labels, a.Options[n-1].Label)
	}
	if len(labels) > 1 && !a.Multi {
		return typed
	}
	return strings.Join(labels, ", ")
}

// touchReason is what the Touch ID dialog says: the machine, then every answer with the start of its question, each
// short enough that none hides another.
func touchReason(q asked, answers []string) string {
	if len(answers) == 1 {
		return oneVisibleLine("on "+q.Machine+" answer “"+oneVisibleLine(answers[0], 80)+"” to: "+q.asks[0].Question, 200)
	}
	each := make([]string, len(answers))
	for i, a := range answers {
		each[i] = fmt.Sprintf("(%d) “%s” to: %s", i+1, oneVisibleLine(a, 30), oneVisibleLine(q.asks[i].Question, 40))
	}
	return fmt.Sprintf("on %s, %d answers. %s", oneVisibleLine(q.Machine, 30), len(answers), strings.Join(each, " "))
}

// A screen of what an agent wrote: the whole of it is read before the finger. Each of its lines starts with a bar, so
// it cannot pass for a line of ours; it is cut to a terminal's width; empty lines are counted instead of printed; and
// there is a stop before a screenful is over, so that nothing scrolls away unread.
type screen struct {
	s     Streams
	lines int // printed since the last stop
}

const (
	screenLines = 20
	screenWidth = 68 // columns of an agent's text, after what stands left of it
)

func (p *screen) line(l string) error {
	if p.lines >= screenLines {
		if _, err := askLine(p.s, "-- more: press Enter --"); err != nil {
			return err
		}
		p.lines = 0
	}
	p.lines++
	fmt.Fprintln(p.s.Out, l)
	return nil
}

// text prints s after head on its first line, and under head on the rest.
func (p *screen) text(head, s string) error {
	under := strings.Repeat(" ", len([]rune(head)))
	for _, l := range cut(s, screenWidth) {
		if err := p.line(head + "│ " + l); err != nil {
			return err
		}
		head = under
	}
	return nil
}

// cut is s as lines of at most width columns, with what cannot be seen written out (visible). Anything past Latin,
// Greek, Cyrillic and their like counts two columns: too wide is a shorter line, too narrow one that wraps unseen.
func cut(s string, width int) (out []string) {
	columns := func(word string) (n int) {
		for _, r := range word {
			if n++; r >= 0x1100 {
				n++
			}
		}
		return n
	}
	empty := 0
	for _, para := range strings.Split(visible(strings.ReplaceAll(s, "\r\n", "\n")), "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			empty++
			continue
		}
		if empty > 0 {
			out, empty = append(out, fmt.Sprintf("(%d empty)", empty)), 0
		}
		line, used := "", 0
		for _, w := range words {
			if used > 0 && used+1+columns(w) > width {
				out, line, used = append(out, line), "", 0
			}
			if used > 0 {
				line, used = line+" ", used+1
			}
			for _, r := range w { // a word longer than a line is cut where the line ends
				n := columns(string(r))
				if used+n > width {
					out, line, used = append(out, line), "", 0
				}
				line, used = line+string(r), used+n
			}
		}
		out = append(out, line)
	}
	if empty > 0 {
		out = append(out, fmt.Sprintf("(%d empty)", empty))
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

// show prints question i of q: all of what the answer to it signs.
func (p *screen) show(q asked, i int) error {
	a := q.asks[i]
	if err := p.line(""); err != nil {
		return err
	}
	title := fmt.Sprintf("question %d of %d", i+1, len(q.asks))
	if a.Multi {
		title += " (several may be chosen)"
	}
	if err := p.line(title); err != nil {
		return err
	}
	if a.Header != "" {
		if err := p.text("  header ", a.Header); err != nil {
			return err
		}
	}
	if err := p.text("  ", a.Question); err != nil {
		return err
	}
	for n, o := range a.Options {
		if err := p.text(fmt.Sprintf("  %d. ", n+1), o.Label); err != nil {
			return err
		}
		if o.Description != "" {
			if err := p.text("       ", o.Description); err != nil {
				return err
			}
		}
	}
	return nil
}

// personAnswer is `aivoicebus person answer [ID]`.
func personAnswer(args []string, s Streams) error {
	if len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-") {
		return outbox.Usagef("usage: person answer [ID]")
	}
	c, err := client.FromEnv()
	if err != nil {
		return err
	}
	me := person.LaptopMailbox(msg.HostOf(identity.Me()))
	qs, err := waitingForMe(c, me, time.Now())
	if err != nil {
		return err
	}
	if len(args) == 0 {
		if len(qs) == 0 {
			fmt.Fprintln(s.Out, "no destructive question waits for your finger")
		}
		for _, q := range qs {
			more := ""
			if n := len(q.asks) - 1; n > 0 {
				more = fmt.Sprintf("  (+%d more)", n)
			}
			fmt.Fprintf(s.Out, "%s  %s  %s  %s%s\n", visible(q.ID[:8]), q.At.Local().Format("15:04"), oneVisibleLine(q.Machine, 30), oneVisibleLine(q.asks[0].Question, 100), more)
		}
		if len(qs) > 0 {
			fmt.Fprintln(s.Out, "\nanswer one: aivoicebus person answer ID")
		}
		return nil
	}
	at := slices.IndexFunc(qs, func(q asked) bool { return strings.HasPrefix(q.ID, args[0]) })
	if at < 0 {
		return outbox.NotFoundf("no question %s waits for your finger: `aivoicebus person answer` lists them", args[0])
	}
	q := qs[at]
	if err := ownCommand(); err != nil {
		return err
	}
	sg, pub, _, err := ownKey()
	if err != nil {
		return err
	}
	p := &screen{s: s}
	read := func(err error) error {
		if errors.Is(err, errNoTerminal) {
			return errors.New("answering needs you at a terminal: ask the user to run it")
		}
		return err
	}
	if err := p.line("on " + oneVisibleLine(q.Machine, 30) + ", session " + oneVisibleLine(q.Session, 40)); err != nil {
		return read(err)
	}
	if q.Title != "" {
		if err := p.text("  ", oneVisibleLine(q.Title, 200)); err != nil {
			return read(err)
		}
	}
	answers := make([]string, len(q.asks))
	for i, a := range q.asks {
		if err := p.show(q, i); err != nil {
			return read(err)
		}
		typed, err := askLine(s, "Number (several with commas), or your own answer; empty leaves it: ")
		switch {
		case err != nil:
			return read(err)
		case strings.TrimSpace(typed) == "":
			return errors.New("nothing was sent: try again and give an answer to every question")
		}
		answers[i], p.lines = chosen(a, strings.TrimSpace(typed)), 0
	}
	if err := p.line("\nyou answer"); err != nil {
		return read(err)
	}
	for i, a := range answers {
		if err := p.text(fmt.Sprintf("  %d: ", i+1), a); err != nil {
			return read(err)
		}
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	t := person.Touched{Nonce: base64.RawURLEncoding.EncodeToString(nonce[:]), Machine: q.Machine, Session: q.Session, Question: q.ID,
		Exp: time.Now().Add(person.TouchTTL).Unix(), Answers: answers, KeyID: person.KeyID(pub)}
	fmt.Fprintln(s.Err, "\nTouch the sensor to sign exactly that (nothing goes without it).")
	if t.Sig, err = sg.Sign(touchReason(q, answers), t.SignedBytes(q.Asked)); err != nil {
		return fmt.Errorf("nothing was sent: %w", err)
	}
	body, err := person.Wire(person.WireTouched, t)
	if err != nil {
		return err
	}
	sent := msg.Message{ID: msg.NewID(), From: me, To: q.from, Prio: msg.PrioFYI, Body: body, TTL: int64(person.TouchTTL / time.Second)}
	if _, err := c.Send(sent); err != nil {
		return err
	}
	config.Audit(identity.Me(), "person answer", "to "+q.from+" question "+q.ID)
	for end := time.Now().Add(TouchedWait); time.Now().Before(end); time.Sleep(TouchedWait / 40) {
		ms, err := c.Peek(me)
		if err != nil {
			continue
		}
		for _, m := range ms {
			var o person.Outcome
			if m.From != q.from || m.Re != sent.ID || person.WireKind(m.Body) != person.WireOutcome || person.Unwire(m.Body, &o) != nil {
				continue
			}
			_ = c.Ack(m.ID, me)
			if o.State != person.Delivered {
				return fmt.Errorf("%s refused it: %s. Try again with `aivoicebus person answer`, or answer it there", q.Machine, oneVisibleLine(o.Why, 300))
			}
			fmt.Fprintf(s.Out, "%s took your answer\n", visible(q.Machine))
			return nil
		}
	}
	return fmt.Errorf("sent, and %s has not confirmed it: the question may be gone, or the computer unreachable. Look at the session there, or try again", q.Machine)
}

// TouchedWait is how long `person answer` waits for the machine's word; tests shorten it.
var TouchedWait = 20 * time.Second
