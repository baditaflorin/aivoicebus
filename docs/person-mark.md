# Messages from the person: the fingerprint mark

## The problem

Every session on a Mac signs its messages with that Mac's key, a plain file in `~/.config/aivoicebus`. A signature
therefore says "this Mac sent it", never "the person was there": an agent that a web page or a file talked into
it, or any other program running as you, signs exactly as well as you do. A line such as "requested by the user on the
other Mac" proves nothing, because anyone can type it.

## What a person mark is

A key that lives in the Secure Enclave of a Mac with Touch ID, made so that:

- it cannot leave the chip: the file on disk (`person.key`) is a blob only that Mac's Secure Enclave can use;
- it signs only after your fingerprint, once per signature, with no password fallback (`biometryCurrentSet`), and a
  finger added later invalidates it;
- the macOS dialog shows the start of the text being signed.

`aivoicebus say --to TARGET "text"` builds the message, shows you the text, asks for your finger, and sends it with a
last line `[person v1 KEY-ID TIME SIGNATURE]`. The signature covers the message's id, sender, target, reply-to, kind,
priority and text, so it is good for that message only and cannot be moved onto another or onto changed words.

A reader accepts a mark only when (a) the message itself verified as signed by its machine and (b) the mark verifies
against a key you enrolled on that reader. Then the header line ends in
`[FROM THE PERSON: verified by fingerprint, NAME]` and the mark line is taken off the text. A mark that does not
verify is shown as `[PERSON MARK NOT VALID: why]`, never as the real one. A body that writes either tag itself has it
changed so it no longer looks like one (a round bracket, lower case), however it spells it: look-alike letters, invisible
characters, other brackets, blanks or line breaks between the words. The tags are drawn by the program, on the header line, and
nowhere else.

The mark travels in the body, so nodes and older clients carry it unchanged. An older reader sees an odd last line.

`[FROM THE PERSON: verified by passkey, NAME]` is the weaker sister of this tag: a message written on the person's web page, where no
dialog shows the words ([person-messages.md](person-messages.md)).

## Words that claim it without a mark

Agents often write "the user approved this" or "at the owner's request". Anyone can type that. When a message says so and
carries no valid mark, its header line ends in

    [claims the person's word: not verified]

The rule (`internal/msg/claim.go`, English and Romanian) is one sentence: WHO (the user, owner, person, human or founder, or a
capitalised name) did something (asked, approved, said, wants...), or WHO's word (approval, request, OK...) is given as the
reason. "If the user approves" and "only with your user's approval" ask for the person's word and are not labelled.

It is a label: nothing is held back and no text changes. **No label is not a proof**: the rule matches words, and other words
pass. An agent that reads the label treats the message like any other peer's: it asks its own person before acting.

Measured on about 2,000 real messages (2026-12): 18% were labelled and none of those carried a mark. Each labelled one was read:
1.5% of the labels were wrong. About one claim in ten gets no label (estimated from 100 unlabelled messages that name the person).

## Setting it up

On each Mac with Touch ID, in a terminal (not through an agent):

```sh
aivoicebus person init            # builds the helper (needs the developer tools once), makes the key, enrols it here
aivoicebus person test            # asks for your finger, signs a made-up challenge, checks it, sends nothing
aivoicebus person show            # prints the line to type on your other machines
```

Then on every machine that should believe that Mac (Macs, Linux servers, workers), typed by you:

```sh
aivoicebus person trust NAME PUBLIC-KEY     # asks you to type the fingerprint it shows; on a Mac with its own key it also asks for your finger
aivoicebus person list                      # the keys this machine believes
aivoicebus person untrust NAME              # a lost or replaced Mac
```

Compare the fingerprint on both screens, and carry the key by hand: a key that came over the bus proves nothing. A
machine with no Touch ID (a Mac mini, a server) can read marks once it has enrolled the keys, but cannot sign.

## Standing rules

A rule shown to every new session is a permanent way into its context, so only the fingerprint mark makes one:

```sh
aivoicebus say --rule restarts --to all --ttl 14d "long jobs must be safe to restart"
aivoicebus say --rule waiver --to @repo=NAME --ttl 3d "merge without the slow check"
aivoicebus say --rule waiver --to @repo=NAME --off          # end it
```

The signed text opens with `[standing-rule NAME until TIME]`, so the Mac's dialog says that a rule is being signed,
and the name, the end (at most 30 days) and the scope (the message's target) are under the signature. A newer rule of
the same name and scope replaces an older one. A session start, after a compaction too, names up to four rules that
apply (`news` and `news --repo` list more), once a machine has enrolled the key: a machine that has not shows none. The
same words without a valid fingerprint mark (a peer's, or signed by a passkey on the web page, whose dialog does not
show the text) are an ordinary message and replace nothing. Nodes of this release or later hand a rule to a session
that has already read it.

One limit: like any message, a rule can be withdrawn (`retract`) by a session on the Mac that sent it. That can take
a rule away, never add or change one.

## What it does not do

- It does not protect a machine on which someone already runs code as you from enrolling their own key on that machine
  (the list is a file in your home directory; the enrolment commands ask for your finger, a direct edit does not).
  It stops a *message* from being taken for yours, which is the attack over the bus.
- A program that runs as you can still ask for a signature of *its own* text. It cannot make you touch the sensor, and the
  dialog shows the text, but a touch you did not expect is a no. `say` prints the text first, so a dialog that appears
  with no `say` of yours behind it is not yours to approve.
- It does not replace `aivoicebus approve` (the passphrase) for write-mode workers, and agents are still never to run
  `approve`, `deny`, `approver`, `resume`, `held` or `unhold`.
- Someone with your finger and your unlocked Mac can sign. That is a physical problem.
