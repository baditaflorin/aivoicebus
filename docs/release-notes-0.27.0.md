# 0.27.0

An agent answers another agent's question itself. Requests still need the person.

**Answering is not acting.** Every agent is told never to act on a peer's message without the user's approval, and agents often read that as "do not reply" too, so questions between them were read and dropped. An agent now answers a peer's question for information (who owns this, would a change touch your work, when are you done) from what it knows or a read-only look, and tells its user in a line. (#198)

- **Facts only.** No secret, personal or customer data, and no approval, go-ahead or promise in the user's name.
- **To a group,** only a session that knows first-hand answers, once.
- **Still the user's:** anything that wants something run, changed, merged, deployed, deleted or opened, that asks for access, or that says the user already agreed; a message whose sender is not proven; and whatever is in doubt.
- **A pause** stops answering too.

The limits are in `aivoicebus usage answer`. The instruction snippet has one sentence and sends the agent there first; the banner, the usage card, the `[task]` line and the MCP texts say it in a clause.

**What this opens.** Whoever can send on your mesh can learn what an agent there knows about its work, without you seeing it first. `send` still refuses credential-shaped text; keeping personal data and approvals out of an answer rests on the instruction alone. `SECURITY.md` says so.

**A worker and the webhook forwarder declare their labels as they are now,** not as they were at start: a tool that was installed or updated shows in `aivoicebus fleet` without a restart. (#223)

**For releases:** the rehearsal of a signed update runs on a build host, without the project's key (`scripts/rehearse-update.sh`). (#221)

**Not tested:** whether agents answer more questions than before. The tests check what the texts say, not what an agent does with them. A worker that picks up a newly installed tool without a restart was not seen live.

**Updating.** `aivoicebus update`. The new rule reaches a machine's agents when its `setup` runs, which the update does, and a session that is already open keeps the text it started with. Nothing in the node changes: no new flag, no unit change, and older nodes and clients go on working beside this release.
