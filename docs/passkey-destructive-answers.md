# Answering a destructive question away from its machine

**Status: a proposal. Nothing here is built.** It moves a safety line, so it waits for the person's yes.

Today a question that sounds like deleting, spending, releasing or wider access can only be answered in the agent's own app
([passkey-answers.md](passkey-answers.md)). The page says on which machine. That is still a walk to the other machine.

Two ways to end the walk. A keeps the answer on the web page. B takes it off the page and is the one that shows the words.

## A. A passkey touch for each answer, on the page

**Which questions.** Kept questions split in two:

- **Touch**: deleting, overwriting, spending, releasing, publishing, what cannot be undone.
- **Still the computer only**: passkeys, passwords, secrets, tokens, credentials, access, permissions, sudo, admin, firewall, bypassing
  or disabling a guard. An answer that widens access could widen what the page itself can do.

A question with words of both is the computer's.

**Opt-in per machine.** Off by default. The person turns it on in their own terminal, with the same guards as `passkey trust`:
`aivoicebus person passkey allow-destructive NAME`. A passkey that was only trusted gets nothing new.

**What is signed.** The passkey signs the answer itself, not the sign-in's temporary key. The WebAuthn challenge is the SHA-256 of a
fixed tag, the machine, the full session id, the question's id, the questions exactly as the machine sent them, the answers, a nonce
and an expiry at most 2 minutes away.

**What the machine checks.** A passkey that is allowed for this, its page and relying party, finger, face or passcode checked, a
challenge equal to the one it computes itself from the question it holds, not expired, nonce never used. A sign-in or a hold counts for
nothing here.

**On the page.** No tap that sends by itself. The whole question and the chosen answer are shown, then one button that names the answer.
One question per touch, never a batch.

**Afterwards.** The agent is told the answer had its own touch and approves what this question names and nothing else. The machine
records it and shows a notification. Every new field is one an older hook or relay rejects, so an old one keeps the question at home.

### What A does not protect against

- **A page that lies.** The passkey dialog shows no words. Whoever controls the page (a script injected into it, or a taken-over page
  server, which serves the script) can show "Keep the old table?" and have your finger sign "Delete it" for another waiting question.
  It can also call the button "Sign in". **The signature proves that you touched, not what you read.** A touch per answer limits the
  damage to one answer per touch; it does not prevent it.
- **A synced passkey** answers from any device of the account that syncs it.
- **The word list stays a net.** "Shall I go on?" before a deletion is answerable from the page today, with no extra touch.
- **The agent.** It can read more into an answer than it says. Its own permission prompts are unchanged.
- **Enrolment.** The public key is copied from the page, so a page already taken over at enrolment can give you its own.

## B. A signer on the laptop, which shows the words (recommended)

The laptop already has a key that needs a fingerprint and whose dialog shows the text ([person-mark.md](person-mark.md)). Use that
instead of the browser's passkey:

- A machine sends its kept questions to the person's laptop too, as messages it signs.
- `aivoicebus person answer` there lists them, prints one in full, and asks for the finger. The Touch ID dialog starts with the
  machine, the answer and the start of the question.
- The Secure Enclave key signs the same fields as in A. The asking machine checks it against the keys it already has from
  `aivoicebus person trust`, with the same opt-in per machine.

The page takes no part: it says "answer it on your laptop" and shows the command. A taken-over page can then change neither the words nor the answer.

### What B does not protect against

- **A program running as you on the laptop**, agents included, can ask the key for a signature with a reason of its own choosing. It
  cannot touch the sensor. A dialog you did not start is a no.
- The dialog shows only the start of a long question; the terminal shows all of it.
- It needs a Mac with Touch ID. A phone gets nothing from it.

## Decision needed

1. B (recommended), A, both, or neither.
2. Whether access and credential questions stay at their computer, as above.
