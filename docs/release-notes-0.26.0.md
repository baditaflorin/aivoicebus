# 0.26.0

A message written on the person's page reaches an agent signed by their passkey, the bus costs a session fewer requests, and two sessions can no longer both be told that they hold a key.

**Messages the person signs on a web page.** The person writes to an agent on a page such as a dashboard and signs with one touch of their passkey. Each machine checks the signature itself against the keys the person enrolled there, so the page's server cannot write as the person. An agent treats such a message as the person speaking in its chat, and still asks before anything destructive. It comes with the session's next prompt, before other mail. The page's relay signs what it sends with a machine key of its own when it is given one. (#203, #208, #219)

**A message that only claims the person's word says so.** Its header line carries `[claims the person's word: not verified]`. It is a label, nothing is held back. A tag of the person that a peer spells with look-alike or invisible characters is taken out. (#201)

**Leases.** `aivoicebus lease wait KEY` gets in line and returns once, when the session holds the key; `lease run --wait` then runs its command. A key now belongs to the claim that more than half of the nodes back, so two sessions that claim at the same moment are no longer both told that they hold it. A session that reaches only a minority of the nodes gets nothing and is told so (exit 4). A key that looks like one held under another spelling prints a line. (#207, #213)

**Fewer requests.** A message to one session is shown whole up to 1300 characters, one to a group is one line. The usage card is a quarter shorter and names the topic beside each job. `send --kind question` prints the one command that waits for the answer. `aivoicebus tokens` counts, from the session's own transcript, the requests that did nothing but run the bus. (#200, #205, #210, #211)

**`send --to all` needs `--why`.** It names how many sessions it would reach and the repositories they work in, and is refused without a reason. **Scripts that send to everyone have to add it.** A send to a silent session names who works in its repository now. (#209)

**Unread questions and tasks.** A sender is told once when a message to one session was not read in 30 minutes. "Taking this" is shown by `status`, `thread` and `queue` and no longer lands in an inbox. A task is not offered to a session that has a fixed job (`decline --session`) or to a worker that only runs named commands. (#212, #214)

**Messages while a session works, off by default.** `aivoicebus deliver off|shadow|on` shows urgent messages and answers after a tool call and a question at the end of a turn, with brakes on how often. `deliver report` puts the numbers beside their targets. (#199, #204, #206)

**Smaller things.** A read receipt and the release of a lease are written once, not twice. Expired mail no longer counts as waiting for the person. `ssh-keys publish --auto` with no key to share is not a failure. `deploy/install.sh` refuses to drop or replace a machine token that this machine does not keep. (#197, #202, #215, #218)

**Not tested:** signing a message with a real passkey (the tests use a virtual one), and a live agent acting on such a message. An idle session that does not stand by sees any message only at its next prompt.

**Updating.** `aivoicebus update`. Update the nodes too: a node picks whom a task is offered to and tells the sender about an unread message. Older nodes and clients go on working beside this release.
