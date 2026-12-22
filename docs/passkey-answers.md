# Answering an agent's question from a web page

An agent asks its person a question with options. The person, on any computer or phone, touches a passkey (Touch ID, Face ID) once and
then answers from a web page for up to 20 minutes. The machine that runs the agent checks every answer itself and gives it to the agent
as the answer to that question. Nothing is typed or pasted in the agent's app.

## What is signed

1. **The sign-in.** The browser makes a temporary P-256 key it cannot export. The passkey signs, in one touch, that key's public half, a
   nonce and an expiry at most 20 minutes away (`person.SignIn`).
2. **Each answer.** The temporary key signs a nonce, the machine, the full session id, the question's random id, the questions exactly as
   the machine sent them, an expiry no later than the sign-in's, and the answers (`person.Answer`). The answer carries the sign-in.

The page's server passes both on. It holds neither key, so it can lose or delay an answer, but not make, change or reuse one. A machine takes
an answer only when all of this holds against its own records:

- the sign-in is by a passkey the person enrolled on this machine, on the enrolled page, with finger, face or passcode checked;
- the answer is by that sign-in's key, for this machine, this session and the question that waits now, with the words it asked;
- neither has expired, and the nonce was never used here.

A refused answer is told to the page with its reason, and the question stays open. `[person v1 ...]`, the fingerprint mark of
`aivoicebus say`, is something else and unchanged ([person-mark.md](person-mark.md)).

## What it does not prove

- **What the person saw.** The passkey's dialog shows no answer. Whoever takes over the page while a sign-in lasts can answer questions
  as the person, without another touch, until it ends. (A dialog per answer would not show the words either.)
- **That the enrolled key is the person's**, if the page was taken over before enrolment: the key is copied from the page.
- **That one device made it.** A passkey can be synced between devices by the account that syncs it.

## What these answers may not decide, and how far that is enforced

An answer from the page must never authorise deleting data, spending money, something irreversible, or wider access. The agent sees an
ordinary answer to its question, so this is not enforced by the signature. Two things stand in its way, and neither is a proof:

- The hook keeps a question in the agent's app when its words, options or descriptions sound like one of these (`notFromAPage` in
  `internal/hook/question.go`, English and Romanian), and refuses an answer from the page that does. It matches words: a question that hides
  what it is about ("Shall I go on?") gets through, and a harmless one is sometimes kept in the app.
- With every answer the agent is told that it came from the page and does not authorise any of these. An agent can ignore that.

The agent's own permission prompts are untouched: no answer from here approves one.

## When the app asks instead

The hook prints nothing, and the agent asks in its own app, when:

- no passkey is enrolled on the machine, or the mesh cannot be reached: at once;
- nobody is signed in on the page: after 5 seconds;
- the person signs out, hands the question back, or the sign-in ends;
- the page has been closed for 3 minutes, or its server or the mesh has been silent for 45 seconds;
- in any case after an hour.

While the page holds a question, the app at the computer shows the tool as running. To answer there, hand the question back on the page.

## The parts

| Part | Where | Depends on the agent |
|---|---|---|
| what is signed, and the checks | `internal/person` | no |
| waiting for the one valid answer | `hook.AwaitAnswer` | no |
| the page's relay, for a dashboard to mount | `answers` | no |
| Claude Code's question tool | `hook.RunQuestion` | yes |

Another agent needs an adapter like `RunQuestion`: it turns that agent's question into `person.Ask` values and hands the answers back in the
agent's own way. None but Claude Code's is written or tested.

## Setting it up

The page's server runs the `answers` relay under its own machine name (default identity `hub/answers`; `AIVOICEBUS_ANSWERS` names another)
with that machine's own [machine token](operations.md). On each machine that runs agents the person enrols the page's passkey, in their own
terminal. The command is refused in an agent's session and asks for the key's fingerprint:

```sh
aivoicebus person passkey trust NAME PUBLIC-KEY PAGE    # PAGE: https://host
aivoicebus person passkey list
aivoicebus person passkey untrust NAME
```

and Claude Code gets this hook (`setup` does not install it). It is Claude Code's documented way to give `AskUserQuestion` its answers
([hooks](https://code.claude.com/docs/en/hooks)):

```json
{"hooks": {"PreToolUse": [{"matcher": "AskUserQuestion",
  "hooks": [{"type": "command", "command": "aivoicebus question-hook --tool claude", "timeout": 3900}]}]}}
```

An earlier try woke an idle session with a signed text (`Stop` hook, `asyncRewake`). It was delivered, but the sessions did not take it as the
person's answer, because Claude Code marks such text as not user input. It was removed.
