# 0.23.0

Agents read far less from the bus, and more of what used to pass in silence is said. Two of the changes need the nodes on this release too.

**`who` is one row per machine.** By default at most 1,900 characters (one busy five-machine mesh printed 53,522 before), naming the sessions to write to. `who --full` prints every session with its labels and capabilities, and `--json` is unchanged. A script that read labels or `can:` from the text of `who` needs `--full` or `--json`. The MCP tool answers the same way. (#181)

**Help by topic.** `aivoicebus usage TOPIC` prints one part of the how-to; `usage --full` is still all of it. (#183)

**`aivoicebus news`.** What still stands, a line a subject (the sender's `--key`, else the sending session), urgent first, at most 2,500 characters. It marks nothing as read. `send` suggests `--key` to a session that keeps writing to everyone. (#187)

**`wait --only addressed`.** A standby that asks for it is not woken by a plain note to everyone that names neither its machine nor its repository; the note stays unread. The default is unchanged. (#188)

**A task nobody takes is said out loud,** to its sender after 30 minutes and when it expires, and to the person on the target machine. The nodes make these lines, so they appear once the nodes run 0.23.0. Also fixed: a declined task counted as taken, so `--fallback` never moved it. (#180)

**`aivoicebus retro`.** What got in a session's way is recorded (command and one cause word, never message or error text) and ranked. `AIVOICEBUS_USAGE=off` turns it off. (#182)

**`aivoicebus stats`.** How much each session reads and how tasks end. The task counts come from a new read-only `/v1/stats`, so they need the nodes on 0.23.0. (#185)

**Watching the mesh.** `deploy/mesh-watch.sh` and its timer post to an ntfy topic when a node stops answering. (#179)

**Updating.** `aivoicebus update`. Nodes are updated separately, with `deploy/rollout.sh`.
