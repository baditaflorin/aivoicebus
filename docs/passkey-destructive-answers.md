# Answering a destructive question away from its machine

A question about deleting, overwriting, spending, releasing, publishing or anything that cannot be undone is not decided by
a [sign-in on the page](passkey-answers.md). It can be answered from elsewhere in two ways, each with a finger on **that one
answer**. Both are **off until you turn them on**, on the machine that asks.

| | On the web page | On another Mac of yours |
|---|---|---|
| Signed by | the passkey, one touch per answer | the Mac's fingerprint key ([person-mark.md](person-mark.md)) |
| Does the Touch ID dialog show the words? | **no** | yes: machine, answer, start of the question |
| Turn on (on the asking machine) | `aivoicebus person passkey allow-destructive NAME` | `aivoicebus person allow-destructive NAME [--host HOST]` |
| Turn off | `aivoicebus person passkey disallow-destructive NAME` | `aivoicebus person disallow-destructive NAME` |
| Answer | the card's button, which names the answer | `aivoicebus person answer`, then `aivoicebus person answer ID` |

`NAME` is the passkey or key as `person passkey list` or `person list` shows it. `HOST` is the other Mac's name on the mesh,
when that differs from the key's name. Turning it on asks you to type the key's fingerprint at a terminal (and for your
finger, on a Mac with a key); an agent cannot run it.

## When a machine waits

Only while the page keeps your questions (you signed in there and chose for how long): that is how a machine knows you are
away. So each machine needs a passkey enrolled for that, also when you only answer from a laptop. With no hold the agent's
app asks, as always. A person at the machine takes a waiting question back with `aivoicebus person questions take`.

Only a question asked with the question tool waits like this (a closing question with choices is sent there first). One
that a turn already ended with stays at its machine.

## What stays at the computer regardless

Passkeys, passwords, secrets, tokens, keys, credentials, access, permissions, sign-in, `sudo`, `root`, admin, firewall, and
disabling or bypassing a guard. An answer that widens access could widen what answers can do. A question with words of
both kinds is the computer's, and so is an answer that brings such a word ("yes, and give me sudo").

## What is signed and checked

A fixed tag, a nonce, the machine, the full session id, the question's id, the questions exactly as the machine sent them,
an expiry at most 2 minutes away, and the answers. The tags of the two ways differ, so a signature of one never counts as
the other's, or as a message or a sign-in.

The machine checks it against its own record of what it asked: the passkey or key is one you allowed here and still
enrolled, finger, face or passcode was checked (passkey), the signature fits, it has not expired and was never used. A
sign-in or a hold counts for nothing. A new key under an old name is not allowed until you allow it. The agent is told that
the answer had its own touch and approves what the question names and nothing else; the machine writes it to its audit log
and shows a notification.

## What it does not protect against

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
- The dialog shows only the start of a long question; the terminal shows all of it.
- It needs a Mac with Touch ID.

**Both:**

- **The word list is a net, not a proof.** "Shall I go on?" before a deletion is answerable from the page with no extra
  touch, and a question about access worded without any of the words above can be approved with one.
- **The agent.** It can read more into an answer than it says. Its own permission prompts are unchanged.

## Versions

The asking machine and the page's relay both need a release that has this. An older relay refuses such a question whole, and
the app asks. An older hook never sends one.
