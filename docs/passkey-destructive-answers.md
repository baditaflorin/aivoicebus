# Answering a destructive question away from its machine

A question about deleting, overwriting, spending, releasing, publishing or anything that cannot be undone is not decided by
a [sign-in on the page](passkey-answers.md). It can be answered from elsewhere in two ways, each with a finger on **that one
answer**. Both are **off until you turn them on**, on the machine that asks.

| | On the web page | On another Mac of yours |
|---|---|---|
| Signed by | the passkey, one touch per answer | the Mac's fingerprint key ([person-mark.md](person-mark.md)) |
| Does the Touch ID dialog show the words? | **no** | yes: the machine, and each answer with the start of its question |
| Turn on (on the asking machine) | `aivoicebus person passkey allow-destructive NAME` | `aivoicebus person allow-destructive NAME [--host HOST]` |
| Turn off | `aivoicebus person passkey disallow-destructive NAME` | `aivoicebus person disallow-destructive NAME` |
| Answer | the card's button, which names the answer | `aivoicebus person answer`, then `aivoicebus person answer ID` |

`NAME` is the passkey or key as `person passkey list` or `person list` shows it. `HOST` is the other Mac's name on the mesh,
when that differs from the key's name. Turning it on asks you to type the key's fingerprint at a terminal, and for your
finger on a Mac with a fingerprint key. The command refuses when it sees that an agent runs it. That stops an agent that
follows the rules, and is no wall against one that does not ([below](#what-it-does-not-protect-against)).

Forgetting a passkey or a key (`person passkey untrust`, `person untrust`) takes this permission with it: enrolled again,
it is off.

## When a machine waits

Only while the page keeps your questions (you signed in there and chose for how long): that is how a machine knows you are
away. So each machine needs a passkey enrolled for that, also when you only answer from a laptop. With no hold the agent's
app asks, as always. A person at the machine takes a waiting question back with `aivoicebus person questions take`.

Only a question asked with the question tool waits like this (a closing question with choices is sent there first). One
that a turn already ended with stays at its machine.

## What stays at the computer regardless

Passkeys, passwords, secrets, tokens, keys and keychains, credentials, trust, access, permissions, authorisation, sign-in,
`sudo`, `root`, admin, `chmod` and `chown`, firewall, guards and hooks, and disabling or bypassing one, in English and
Romanian (`person.OnlyHere` in `internal/person/destroy.go`). No touch and no sign-in on the page decides these: an answer
that widens access could widen what answers can do. A question with words of both kinds is the computer's, and so is an
answer that brings such a word ("yes, and give me sudo"). A few ordinary phrases that hold one of those stems ("foreign key",
"root cause", "design tokens") are taken out first. "Primary key", "unique key", "cache key" and "project root" are also
names of secrets and of the administrator, so they are taken out only where the words beside them say database, code or a
directory.

So is a question with **a part that nobody would read or sign**: the page draws, `person answer` prints and the signature
covers the question, its header, whether several may be chosen, and each option's label and description. Anything else the
question tool carries (an option's `preview`, a field a later version adds) keeps the question at its computer.

## What is signed and checked

A fixed tag, a nonce, the machine, the full session id, the question's id, the questions exactly as the machine sent them,
an expiry at most 2 minutes away, and the answers. `person answer` prints every part of the questions it signs, a screen at a
time: line breaks of the agent's are kept, runs of empty lines are counted, and each of its lines starts with a bar. The tags of the two ways differ, so a signature of one never counts as
the other's, or as a message or a sign-in.

`person answer` lists a question only when it came from that machine's inbox for that question, and believes only that
inbox about whether the answer was taken or the question is gone. That is as good as the mesh's word for a sender: with a
token per machine a peer elsewhere cannot use another machine's name; a session on the asking machine can, and so can anyone
who holds a token the machines share. It can put a false line on your list or tell you an answer was taken; it cannot
make the asking machine accept an answer you did not sign.

The machine checks it against its own record of what it asked: the passkey or key is one you allowed here and still
enrolled, finger, face or passcode was checked (passkey), the signature fits, it has not expired and was never used. A
sign-in or a hold counts for nothing. A new key under an old name is not allowed until you allow it. The agent is told that
the answer had its own touch and approves what the question names and nothing else; the machine writes it to its audit log
and shows a notification.

## What it does not protect against

**On the asking machine, from a program that runs as you**, agents included. **Nothing here stops it.** The passkeys, the
keys and the permission are files in `~/.config/aivoicebus` (`person-passkeys`, `person-keys`, `person-destructive`): it can
write its own key into them and sign its own answers, or change the hooks or the program that checks. Your finger on the
command guards the command, not the files, and the list a fingerprint would be checked against is one of them. On Linux,
and on a Mac without a fingerprint key, the command asks for no finger at all: only for a terminal and for no sign of an
agent, and a program can make both. These answers protect against the page, the mesh and its peers, not against this
machine's own account; there the agent's permission prompts are what counts.

**On the web page:**

- **A page that lies.** The passkey dialog shows no words. Whoever controls the page (a script injected into it, or a
  taken-over page server, which serves the script) can show "Keep the old table?" and have your finger sign "Delete it" for
  another waiting question. It can also call the button "Sign in". **The signature proves that you touched, not what you
  read.** A touch per answer limits the damage to one answer per touch; it does not prevent it.
- **A synced passkey** answers from any device of the account that syncs it.
- **Enrolment.** The public key is copied from the page, so a page already taken over at enrolment can give you its own.

**On another Mac:**

- **A program running as you on that Mac**, agents included, can ask the key for a signature with a reason of its own. It
  cannot touch the sensor. A dialog you did not start is a no.
- The dialog shows only the start of a long question and of a long answer; the terminal shows all of it.
- It needs a Mac with Touch ID.

**Both:**

- **The word list is a net, not a proof.** "Shall I go on?" before a deletion is answerable from the page with no extra
  touch, and a question about access worded without any of the words above can be approved with one.
- **The agent.** It can read more into an answer than it says. Its own permission prompts are unchanged.

## Versions

The asking machine and the page's relay both need a release that has this. An older relay refuses such a question whole, and
the app asks. An older hook never sends one.
