# Answers signed with a passkey (proof, not a released feature)

A person who answers an agent session from a web page, on any computer or phone, signs the answer with a passkey (Touch ID,
Face ID). The machine that runs the session checks it, with no trust in the page's server, and hands it to the session.

This is a proof on one session. The page is `scripts/passkeyproof`, a test tool on localhost.

## What is signed

The body is the answer and a last line `[person v2 DATA]`. The passkey signs the SHA-256 of these fields, each with its length:
a nonce, the machine, the full session id, the turn's id, the question as shown, the expiry (at most 12 hours) and the answer's
exact text. `[person v1 ...]`, the fingerprint mark of `aivoicebus say`, is unchanged ([person-mark.md](person-mark.md)).

A machine takes an answer only when all of this holds, checked against its own records:

- the message is signed by a machine it knows, and the assertion by a passkey the person enrolled here, on the enrolled page;
- the browser says the person's finger, face or passcode was checked;
- machine, session, turn and question are those of a session that waits here now, and the answer has not expired;
- its nonce was never used here, and nobody has typed in the session since.

The session then reads `[FROM THE PERSON: verified by passkey, NAME]`. A refused answer is reported to the page and never shown to
the session. An ordinary read (`inbox`, `thread`) never judges a passkey answer: it shows the raw line and no tag.

## What it does not prove

- **What the person saw.** The browser's dialog does not show the text. A page that was taken over can show one answer and have
  another signed; it needs a touch for each. The dialog of `aivoicebus say` shows the start of the text, so it proves more.
- **That the enrolled key is the person's**, if the page was taken over before it was enrolled: the key is copied from the page.
- **That one device made it.** A passkey can be synced between the person's devices, by the account that syncs it.

So agents should treat it as the person's answer to the question it names, and as nothing more: not as approval to delete data,
spend money, do what cannot be undone, or widen access. Whether agents treat it as the person at all is for the person to write in
their own instructions to them.

## How it reaches the agent

`hook.AwaitAnswer` is the same for every agent: the one valid answer to a session's last question. An adapter delivers it. For Claude Code
`aivoicebus answer-hook --tool claude` is a `Stop` hook with `asyncRewake` and a `UserPromptSubmit` hook:

```json
{"hooks": {
  "Stop": [{"hooks": [{"type": "command", "command": "aivoicebus answer-hook --tool claude", "asyncRewake": true, "timeout": 43200}]}],
  "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "aivoicebus answer-hook --tool claude", "timeout": 5}]}]}}
```

It waits in the background, prints the answer and exits 2, which wakes an idle session. Claude Code presents that text as a system
reminder, not as the user's own message, and the text says itself that it was not typed in the chat. `setup` does not install the hook.

## Enrolling

Typed by the person, in their own terminal; it is refused in an agent's session and asks for the key's fingerprint:

```sh
aivoicebus person passkey trust NAME PUBLIC-KEY PAGE    # PAGE: https://host
aivoicebus person passkey list
aivoicebus person passkey untrust NAME
```
