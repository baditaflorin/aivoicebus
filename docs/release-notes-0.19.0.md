# 0.19.0

The trackpad taps learn to tell who is talking, to follow a long job and an agent that needs you, and a new keyboard light and a `needs` list answer the same question from other angles: what waits for you? Everything is opt-in and nothing changes on the wire.

**Sessions of one Mac talking to each other make only a faint tick.** A new event, `local`, is a much fainter, shorter tap (the `pat` pattern, 35% of your level; on the speakers the quietest of macOS's own sounds) for a send to this machine alone and for mail from another session of this machine, so agents can chatter on a laptop all day without you feeling every word. What needs you keeps its own event at its own strength even when a session of this Mac sent it: an escalated task, a stuck agent, an approval, an urgent message. The listener taps it too.

**You feel your own task move.** `claimed` (a session took a task this machine sent) and `answered` (an answer or a reply to a message this machine sent arrived) close the loop at the sender, in the voice of the machine that took or answered. The record of what this machine sent is the one `retract` already keeps (ids, senders, targets and times, never text); a claim of a task that is not this machine's still taps nothing.

**Be told when a long job ends.** `aivoicebus after -- make test` runs a command exactly as typed (exit code and signals kept) and taps `passed` or `failed` when it ends; `aivoicebus after --pr 12` waits for a pull request's checks with your own `gh` and taps the same. Nothing under ten seconds taps, a job you stopped yourself does not, and `sound set passed|failed PATTERN|off` changes them.

**Agents can call you.** `aivoicebus tap EVENT` makes one tap for a script (it prints nothing and always exits 0), and `aivoicebus sound hooks install` (opt-in, per Mac) makes Claude Code, Codex and Gemini CLI tap `approval` when they wait for a permission or a choice and `done` when a turn that lasted 30 seconds or more ends. Hooks print nothing an agent could read and never block; `sound hooks uninstall` removes exactly what `install` wrote.

**A light for the keyboard.** `aivoicebus light on` flashes the keyboard backlight of a MacBook for what needs you (an approval, a stuck agent, an urgent message, a task nobody took), another output of the same events, off until you turn it on, silenced by the same quiet hours and Focus as the taps. It changes only the brightness (never the auto-brightness setting) and always puts the level back, even if the helper is killed in the middle of a flash.

**One list of what waits for you.** `aivoicebus needs` lists everything that waits for this machine's person, oldest first: approvals, token hands, questions to you, stuck agents, tasks only you can do, untaken tasks told to you, messages to `<machine>/human`, and what is held from agents, each with its age, the sending session, a safe one-line subject and the exact command to type (printed, never run). It only reads. `--count`, `--within`, `--json` and `--check` (exit 9 when something waits) are there for scripts; `--all-machines` reads the whole board the way `view` does and refuses an agent's session. `approve` and `deny` now settle the request for you too, as `answer` already did, so a decided approval no longer stays listed. `view` has a Needs tab built by the same code.

**Which Macs tap.** `aivoicebus who --has taps` (or `taps:trackpad`, `taps:speaker`) says which machines have taps turned on and how, and tasks can ask for the `haptic` or `speaker` capability.

This is not a protocol change and touches no wire-format file: nodes and older clients need nothing. Nothing new is on by default: sounds, the listener, the hooks and the light are the person's to turn on.
