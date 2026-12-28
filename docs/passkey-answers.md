# Answering an agent's question from a web page

An agent asks its person a question with options. The person, on any computer or phone, touches a passkey (Touch ID, Face ID) once and
then answers from a web page for up to 20 minutes. Questions asked while the person is away are kept for the page. The machine that runs the agent checks every answer itself and gives it to the agent
as the answer to that question. Nothing is typed or pasted in the agent's app.

## What is signed

1. **The sign-in.** The browser makes a temporary P-256 key it cannot export. The passkey signs, in one touch, that key's public half, a
   nonce, an expiry at most 20 minutes away, and until when machines may keep questions for the page: the **hold**, at most 8 hours
   (`person.SignIn`).
2. **Each answer.** The temporary key signs a nonce, the machine, the full session id, the question's random id, the questions exactly as
   the machine sent them, an expiry no later than the sign-in's, and the answers (`person.Answer`). The answer carries the sign-in.

A hold only makes an agent wait. It answers nothing: after the 20 minutes an answer needs a new touch, however long the hold lasts.

The page's server passes both on. It holds neither key, so it can lose or delay an answer, but not make, change or reuse one. A machine takes
an answer only when all of this holds against its own records:

- the sign-in is by a passkey the person enrolled on this machine, on the enrolled page, with finger, face or passcode checked;
- the answer is by that sign-in's key, for this machine, this session and the question that waits now, with the words it asked;
- neither has expired, and the nonce was never used here.

A refused answer is told to the page with its reason, and the question stays open. A machine that does not know the passkey says that too
(`unknown`, with nothing of the question), and one that has the hook but no passkey says so at most once an hour, so that the page can name
it. The page's server remembers the public keys made for the page, to show how a machine enrols one. That gives no trust: no machine
takes a key from there, and enrolling is still the person's own command on that machine. `[person v1 ...]`, the fingerprint mark of
`aivoicebus say`, is something else and unchanged ([person-mark.md](person-mark.md)). The same passkey also signs messages the person writes on the page,
one touch each ([person-messages.md](person-messages.md)).

## What it does not prove

- **What the person saw.** The passkey's dialog shows no answer. Whoever takes over the page while a sign-in lasts can answer questions
  as the person, without another touch, until it ends. (A dialog per answer would not show the words either.)
- **That the enrolled key is the person's**, if the page was taken over before enrolment: the key is copied from the page.
- **That one device made it.** A passkey can be synced between devices by the account that syncs it.

## What these answers may not decide, and how far that is enforced

An answer from the page may approve a merge, a deploy or a load of data that its question names, also to production: whoever takes over the
page while a sign-in lasts can approve one too. A load that replaces what is there stays in the app, and so does anything else about production. It must never authorise deleting data, spending money, anything else irreversible, or wider access. The agent sees an
ordinary answer to its question, so this is not enforced by the signature. Two things stand in its way, and neither is a proof:

- The hook keeps a question in the agent's app when its words, options or descriptions sound like one of these, or are about secrets or
  who may get in (`person.KeptBy` in `internal/person/kept.go`, English and Romanian), and refuses an answer from the page that does. It
  matches words: a question that hides what it is about ("Shall I go on?") gets through, and a harmless one is sometimes kept in the app.
  A few words of design and engineering that hold one of those stems ("drop-down", "payload", "bundle budget", "foreign key") are taken
  out first; keep that list short, since each one widens what the page may decide. A word that is also a secret's name is taken out only
  where the words beside it settle what it is: "add a primary key to the users table" passes, "regenerate the primary key" does not. A destructive one can be answered away from its
  machine with a touch of its own, once you turn that on there: [passkey-destructive-answers.md](passkey-destructive-answers.md).
- With every answer the agent is told that it came from the page and does not authorise any of these. An agent can ignore that.

The agent's own permission prompts are untouched: no answer from here approves one.

A question may also carry a part that nobody is shown and nobody signs, such as an option's preview or a field the tool gets later. Only
`question`, `header`, `multiSelect`, `options` with `label` and `description`, and the call's `metadata` are known. With anything else the
question is kept as below, with that part's name for the word.

## Where a kept question waits

The page says where to answer it, instead of offering an answer of its own:

- **A question an agent waits with** (`AskUserQuestion`): while questions are kept for the page, the hook tells it once that one waits on
  this machine, with the word that keeps it (`app_only` in `person.Question`). The question and its header go, the choices do not.
  Nothing listens for an answer, and the relay refuses one. A relay that does not know the field refuses the whole notice. The page drops it
  once the app's question is answered, refused or broken off: the machine's listener reads that in the session's transcript, and the
  `Stop` and `SessionStart` hooks close what is left (on Windows, which has no listener, only they do). It takes no hook beyond the three below. It is also dropped when the session brings
  another question. With no hold, nothing is sent: these words stay on the machine.
- **A question a turn ended with**: the page has its text already from the activity log, and asks the relay which of those it may not decide
  (`POST /check`, the same list).

The machine records every question it keeps and the word, in its audit file (`aivoicebus audit`).

## How long a question waits, and when the app asks instead

While a hold is on, a question waits for the page: when nobody is signed in, when the page is closed, and through a restart of its server
of up to 5 minutes (the relay keeps the open questions in a file, `answers.Options.Keep`). The hook prints nothing, and the agent asks in its
own app, when:

- no passkey is enrolled on the machine, or the mesh cannot be reached: at once;
- the question is one the page may not decide, or has a part the page does not show (an option's `preview`, any field
  beyond the question, header, choices and their labels and descriptions): at once, after the notice above;
- no hold is on: at once when the page says so of itself (below), else after its reply, or 5 seconds without one;
- the hold ends, by its time or because the person ends it on the page;
- the person hands the question back, on the page or at the computer;
- the page's server or the mesh has been silent for 5 minutes, or the page no longer knows the question (looked at every 10 minutes).

While a question waits, the app at the computer shows its tool as running. To answer there instead, without the page or the mesh:

```sh
aivoicebus person questions              # the questions kept here
aivoicebus person questions take [ID]    # all of them, or one: the app asks within a few seconds
```

## What the page says of itself

A hook should not write a message to learn what rarely changes. The relay declares it instead, as labels of the identity
`hub/join-reader` (a probe identity: no session, offered no task), which the nodes keep in their rosters and pass on to each
other. No record is added to the log.

| Label | Meaning |
|---|---|
| `page` | an id of the relay, a new one when it forgot what it kept |
| `hold` | until when questions are kept for the person (unix seconds), `0` when they are not |
| `here` | `1` while the person is signed in on the page or looked at it in the last 90 seconds |

It is said when it changes, at once after an action on the page, and once a minute. What a hook makes of it:

- `hold=0`: it asks in the app at once and writes nothing.
- A hold: the sign-in behind it is asked for once, kept in `person-hold.json` on the machine and checked again each time it is
  used. A question then names it, and the page does not send it again.
- `here=0`: a question of a turn that is over is not offered yet. It is, within seconds, when somebody looks.
- A relay that says nothing (an older one), or not for 3 minutes: the hook asks by message, as before.

A forged state can make a hook ask in the app, or offer a question to the page; it cannot make it believe a hold, which only the
person's signature does. A machine token speaks only for its own machine's name. A dashboard should read the questions with
`?hidden=1` while nobody can see them (a background tab), or the person counts as looking for as long as the tab is open.

Every message between a hook and the page expires after an hour.

## Questions at the end of a turn

An agent in Claude's desktop app often ends its turn with a question in the app's `wrap_up` tool. Nothing waits then, so no page can answer it.
**Only while a hold is on**, the same hook stops such a call and gives the reason: ask it with `AskUserQuestion` first. The text says that
it comes from a hook and not from the person. It cannot loop: one question is stopped once, another only after the session did use the question
tool, and after three stops without an answer from the page the session is left alone for 12 hours. A question with the app's own
button for a merge, a commit or a pull request is stopped too: the agent asks it in words and does it itself when told to, under its own
permission rules. Questions the page may not decide, and buttons only the app can carry out (archive, new session), are not stopped.

## Questions of a turn that is over

A turn that ended with a question, in `wrap_up` or as the last line of the closing message, is offered to the page too, hold or no hold, when
somebody is there to see it. Nobody waits for it, so the page keeps it apart from the questions of agents that stopped. An answer takes two steps, and what wakes the session is
never the answer:

1. The machine checks the signed answer exactly as above, for this session and these words, and keeps it.
2. The session's `Stop` hook wakes it with a text that says it is a hook, approves nothing and carries no answer, and gives it the input to call
   `AskUserQuestion` with. That tool's hook then gives the kept answer as the tool's result, once.

That input is what the person saw: the question in the same words and the choices they had, each choice's description repeating its label. Where
there were fewer than two choices, two fixed ones make up the number the tool wants (`Let me type my answer`, `Not now`), under the header
`Question`. A description, header, choice or field of the session's own was read by nobody, so with one, or with other words, or if the question
now sounds like something the page may not decide, the kept answer is thrown away, the page says so, and the question is a new one, shown whole
to whoever answers it. A woken session has 5 minutes to ask.

What the page is told: `kept` (checked, the session is paused), `waking`, then `delivered` only once the question tool has the answer, or
`refused` with the reason. `closed` means the session went on by itself.

**A paused session cannot be woken.** Claude's desktop app stops the process of idle sessions, soon when memory is short (a median of 18 idle
minutes on one busy Mac), and only a message starts it again; opening the session does not. The page is told, and the answer is kept, for up to 8
hours after the turn ended. Any word written to the session there starts it, and its `SessionStart` hook wakes it for the answer at once. The text then
adds that what the person wrote since counts more. While a hold is on, closing questions go to the question tool, and a session that waits in it is not paused.

What it costs: a waiting hook is a shell asleep on a named pipe (nothing polls). One listener a machine, `question-hook --listen`, looks at the
mesh every 5 seconds, every second while the person is signed in, and reads what the page says at most every 10 seconds; a hook starts it, and it ends when no question is left. Not on Windows.

## The parts

| Part | Where | Depends on the agent |
|---|---|---|
| what is signed, and the checks | `internal/person` | no |
| waiting for the one valid answer | `hook.AwaitAnswer` | no |
| the page's relay, for a dashboard to mount | `answers` | no |
| Claude Code's question tool | `hook.RunQuestion` | yes |
| turns that are over: the listener | `hook.Listen` | no |
| turns that are over: the hooks that wait and wake | `hook.RunEnded` | yes |

Another agent needs an adapter like `RunQuestion`: it turns that agent's question into `person.Ask` values and hands the answers back in the
agent's own way. None but Claude Code's is written or tested.

## Setting it up

The page's server runs the `answers` relay under its own machine name (default identity `hub/answers`; `AIVOICEBUS_ANSWERS` names another)
with that machine's own [machine token](operations.md), and signs what it sends with a machine key of its own (`Options.Key`), made
once by the person where the page's secrets are kept:

```sh
openssl rand -base64 32      # 32 random bytes: the relay's machine key, a secret like its token
```

The key says which server sent a message, never that the person did. Each machine pins it at the first message it reads, so from then on an
unsigned message under that name is held back: keep the key, and after replacing it run `aivoicebus keys forget HOST` on each machine. On each machine that runs agents the person enrols the page's passkey, in their own
terminal. The command is refused in an agent's session and asks for the key's fingerprint:

```sh
aivoicebus person passkey trust NAME PUBLIC-KEY PAGE    # PAGE: https://host
aivoicebus person passkey list
aivoicebus person passkey untrust NAME
```

**Your other Macs, from the one you are on.** Once a passkey is enrolled here, one command enrols it on others you can ssh to:

```sh
aivoicebus person passkey enrol-on air imac      # HOST as you ssh to it
```

It adds no way to enrol: on each host it runs that host's own `person passkey trust`, with your terminal, so the host shows
the fingerprint and asks you to type it. An agent is refused on the machine you run it from, before anything is sent; the
host can only tell an agent that runs on it, not what is at the other end of an ssh connection. A Mac with a fingerprint key of its own also wants a finger on it,
which ssh cannot give: the command then prints the one line to paste there.

`aivoicebus setup` (so also `update`, `join` and `doctor --fix`) puts these three hooks into Claude Code's
`~/.claude/settings.json`, on every machine, with a passkey or without. It is Claude Code's documented way to give
`AskUserQuestion` its answers ([hooks](https://code.claude.com/docs/en/hooks)). The timeout is longer than the longest
hold; a hook cut off by it leaves the question to the app. The last two are for turns that are over:

```json
{"hooks": {"PreToolUse": [{"matcher": "AskUserQuestion|mcp__ccd_turn__wrap_up",
  "hooks": [{"type": "command", "command": "[ -x \"$HOME/.local/bin/aivoicebus\" ] || exit 0; exec \"$HOME/.local/bin/aivoicebus\" question-hook --tool claude", "timeout": 30000}]}],
 "Stop": [{
  "hooks": [{"type": "command", "command": "[ -x \"$HOME/.local/bin/aivoicebus\" ] || exit 0; exec \"$HOME/.local/bin/aivoicebus\" question-hook --tool claude", "timeout": 30000, "asyncRewake": true}]}],
 "SessionStart": [{"matcher": "resume",
  "hooks": [{"type": "command", "command": "[ -x \"$HOME/.local/bin/aivoicebus\" ] || exit 0; exec \"$HOME/.local/bin/aivoicebus\" question-hook --tool claude", "timeout": 30000, "asyncRewake": true}]}]}}
```

The last two are for turns that are over: with `PreToolUse` alone, no question a turn ended with is offered to the page.
The timeout is longer than the longest hold; a hook cut off by it leaves the question to the app. `exec` makes the program
the direct child of the agent, which it watches and wakes, and nothing may follow it: the wake is its exit status 2.

A machine with no passkey gets them too. Its hooks send no question, only a notice, at most once an hour, that it
has no passkey: that is how the page knows which computer still needs one. Hooks added by hand earlier are replaced
by these, not added twice. `doctor` warns when one of the three is missing or different, and `uninstall` removes them.
In a project with a `.aivoicebus-off` file in its root (looked for from the session's folder up to the root of the git
checkout; outside one, in that folder), or in a session with `AIVOICEBUS_OFF` set, all three send nothing, the notice
included.

An earlier try woke an idle session with a signed text (`Stop` hook, `asyncRewake`). It was delivered, but the sessions did not take it as the
person's answer, because Claude Code marks such text as not user input. That is right, and it is why the text that wakes a session now carries none.
