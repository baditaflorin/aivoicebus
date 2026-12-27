package view

import (
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/baditaflorin/aivoicebus/internal/attach"
	"github.com/baditaflorin/aivoicebus/internal/msg"
)

// CompactBody is how many runes of a body the compact inbox shows. A message that is longer ends
// in an ellipsis; `thread ID` (or the whole inbox with `--full`) shows the rest. One to this session
// alone is shown up to DirectWhole: opening it would cost far more than its text.
const CompactBody = 160

// InboxHistoryPageNote explains why a page cursor cannot establish a snapshot.
const InboxHistoryPageNote = "[aivoicebus] Inbox history pages use full message id order, independent of arrival time. The same ids page the same way across nodes. Earlier messages may have changed or arrived late; read again from the first page when needed."

// compactTargetRunes is the longest target shown on a compact line: a selector is a few terms, and
// the whole of it is in `thread`.
const compactTargetRunes = 60

// Compact is ForAgent for a reader who looks before reading: the untrusted banner, then one line
// per message,
//
//	ID  FROM  AGE  -> TARGET  [tags]  first maxBody runes of the body…
//
// then, when some body was cut, the line that says how to read more (read; full). It exists
// because an inbox read costs what it prints: 35 broadcasts are 14 KB shown whole and a bit under half
// of that as lines. What a peer wrote gets the very treatment Messages gives it, by the same
// functions and so by the same rules as they change: a held message is its notice (sealedOrText, which
// asks Screen), the fields of the line are HeaderRef and HeaderName (a sender with a blank or a square
// bracket cannot end its field and write the next ones), the body is sanitise (escapes, invisible
// characters and control tags gone, every line that could pass for the program's own quoted with
// "> "), and the tags are tagParts (signature, held, unsigned, priority, kind, expiry...). Then the
// whitespace of the body runs together, so a body cannot start a second line, and the one thing a
// line has that a header and its body do not, a body right after the tags, is guarded: a body that
// starts with a square bracket is quoted too (tagLike), so it cannot pass for one more marker. A
// task keeps its line under it that says how to take it, or that it is for the person: that is an
// instruction to the reader, not peer text.
func Compact(w io.Writer, ms []msg.Message, maxBody int, read, full string) {
	st := StyleOf(w)
	fmt.Fprintln(w, st.UntrustedBanner())
	at := now()
	cut := false
	for _, m := range ms {
		body, wasCut := compactBody(m, maxBody)
		cut = cut || wasCut
		line := fmt.Sprintf("%s  %s  %s  %s %s%s", st.ID(HeaderRef(m.ID)), st.From(HeaderName(m.From)), st.Dim(Age(m.At, at)),
			st.Dim("->"), oneField(Name(msg.ShortTarget(m.To), compactTargetRunes)), tags(m, st))
		if body != "" {
			line += "  " + body
		}
		fmt.Fprintln(w, line)
		fmt.Fprint(w, taskLine(m, st))
	}
	if !cut || read == "" { // nothing was left out, so there is nothing to open
		return
	}
	if full != "" {
		read += "; " + full
	}
	fmt.Fprintln(w, st.Dim(read))
}

// compactBody is m's body as one line of at most maxBody runes (and an ellipsis when it was cut),
// with the notice that an amendment replaces a message the reader had read in front of it. cut says
// whether anything of the body was left out.
func compactBody(m msg.Message, maxBody int) (line string, cut bool) {
	text, notice := sealedOrText(m)
	flat := strings.Join(strings.Fields(sanitise(attach.Render(m.ID, text))), " ")
	if !notice && tagLike(flat) { // peer text: it may not open like the markers that precede it
		flat = "> " + flat
	}
	if maxBody == CompactBody && !msg.IsBroadcast(m.To) {
		maxBody = DirectWhole
	}
	if r := []rune(flat); maxBody > 0 && len(r) > maxBody && !notice {
		flat = strings.TrimRight(string(r[:graphemeCut(r, maxBody)]), " ") + "…"
		cut = true
	}
	if m.Amends != nil && m.Amends.Read != "" { // told what it replaces, in words that are the program's, not a peer's
		flat = msg.AmendNotice(m.At, OneLine(m.Amends.Read, msg.MaxRef)) + " " + flat
	}
	return flat, cut
}

// tagLike reports whether a body, as one line, starts the way a marker of the line does (a square
// bracket, after any blank and with look-alikes folded as framingLike folds them): on the header
// line of Messages the body is below the markers, on a compact line it follows them directly.
func tagLike(line string) bool {
	t := strings.TrimLeftFunc(line, func(r rune) bool { return unicode.IsSpace(r) || msg.BlankLetter(r) })
	if t == "" || strings.HasPrefix(t, "> ") {
		return false
	}
	if r := []rune(t); len(r) > framingRunes {
		t = string(r[:framingRunes])
	}
	return strings.HasPrefix(msg.ScreenText(t), "[")
}

// Age is how long ago t was, as a short word for a line that is read at a glance: "now" under a
// minute (and for a clock that is ahead of this one), then 5m ago, 3h ago, 2d ago. "?" when the
// message carries no time.
func Age(t, now time.Time) string {
	if t.IsZero() {
		return "?"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
}
