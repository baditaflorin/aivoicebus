# Operating the mesh

Everything here is a script in `deploy/`, a command of the binary, or a check in
`aivoicebus mesh`. The scripts that change nodes are **dry runs unless you pass
`--apply`**, touch one node at a time, and stop at the first node that does not come back
healthy. None of them prints a token. The node list is `deploy/nodes.conf`.

Commands that start with `deploy/` or `scripts/` are files in this repository: run them from the
root of an aivoicebus checkout (`git clone https://github.com/baditaflorin/aivoicebus && cd aivoicebus`),
not from any other directory, where the shell says `no such file or directory`.

## Is it healthy?

    aivoicebus mesh            # every node: release, clock, records, peer links; lists what is wrong
    aivoicebus mesh --json

It reports an unreachable node, a peer link that is down or behind, a node that holds fewer
records than the most complete one, clocks that disagree (message expiry uses node
clocks), nodes on different releases, and a node approaching its memory limit
([capacity](capacity.md)). Exit status 1 when anything is wrong. Each node also serves
`/metrics` (Prometheus: records, sessions, per-peer lag and skew, requests per token) and
`/v1/health`, both readable with the observer token. Requests are counted per token and told
apart by fingerprint (`shared-ab12cd`), so before retiring a token you can see whether anything
still uses it.

## If something leaked

A token, key or secret was in a message, a log or a screenshot. Run one command, on the machine
you deploy from, in your own terminal:

    aivoicebus incident shared              # the mesh's shared token
    aivoicebus incident node                # the nodes' replication token
    aivoicebus incident machine laptop-a    # the machine token of laptop-a
    aivoicebus incident observer            # the dashboard's read-only token
    aivoicebus incident secret github       # a credential saved with `aivoicebus secret save github`
    aivoicebus incident message 3fa9c0e1d2  # a message held one, and it is none of these
    #   add --msg ID (repeatable) for messages you know held it

By default it only **plans**, and changes nothing: it shows

1. how the credential is revoked or rotated, the deploy script it runs and that script's dry run
   (`deploy/rotate-token.sh add` then `promote` for the shared token, `deploy/node-token.sh rotate`
   then `drop-old` for the nodes' replication token, `deploy/machine-token.sh
   revoke HOST` for a machine token), or, marked `[you]`, what only you can do (revoke a saved
   secret where it was issued; the observer token is re-made with `deploy/install.sh
   --gen-observer-token` and a full install);
2. the messages that held it: those you named, and every message on the nodes whose text holds
   the credential's value (searched with this machine's token, or, when that one may not take the
   whole log, a machine token, with the observer token kept beside it; never printed);
3. who read them and when (the nodes' receipts: reader, time, how it reached them; who took it as
   a task; replies) and what this machine's audit log says about them;
4. that the incident is written to the audit log.

`aivoicebus incident ... --apply` does it, after you type `incident` at the prompt: the credential
**first** (it stops at the first script that fails, and then retracts nothing: a retraction
notice about a credential that still works only points at it), then each message is retracted as
a leak (as its sender, with the shared token, when another machine sent it; on a mesh that retired
its shared token only the sending machine can retract it, and the plan says so; the nodes tell every
session that read it at its next inbox read), then the audit entry (`aivoicebus audit`:
`incident-start` and `incident`, with what was done and what was not). A saved secret's copy on
this machine is removed. `--apply` refuses in an agent's session (`AIVOICEBUS_AGENT`, or an agent
tool above the process) and without a terminal, like `approve`; the plan itself is safe for anyone
to read. No secret is printed: everything it shows, the deploy scripts' output included, passes
through a mask of every credential this machine holds.

What it leaves to you, and says so: the shared token keeps working until every machine has moved
to the new one and you run `deploy/rotate-token.sh retire --apply` (or pass `--retire` to retire it
at once, cutting off machines not moved yet; `deploy/rotate-token.sh --check` names them); a revoked machine cannot reach the mesh until it gets
a new token (`deploy/machine-token.sh add HOST --apply`, installed by hand or with a client bundle,
since `token hand` needs that machine to read its mail). The text stays in node logs, exports and
the dashboard archive (see "Retracting a message" below): treat it as exposed. The scripts are
found in `./deploy`, `$AIVOICEBUS_DEPLOY_DIR` or `--deploy DIR`.

## Malformed input and floods

A node has to stay up whatever reaches it. Opening a connection needs no token, so the HTTP
server bounds what one costs: it drops a connection that has not sent its request headers in
10 s (30 s for the whole request, 30 s to write the answer, 2 minutes idle), serves at most 512
connections at once (the rest wait in the kernel's queue), and the unit sets `LimitNOFILE=4096`.
Release and client-bundle downloads get 10 minutes to finish writing. The limits are constants
in `internal/server/limits.go`; there is no per-address limit, because one machine runs many
sessions.

Records from a peer are held to a replication check (`Record.ValidateReplicated`) that
`/v1/send`'s rules are not: it is frozen at what the first release allowed (sizes, header
shape without control characters, id formats, priority and kind in range) and must never be
tightened, or real history would be refused. A record that fails it is not dropped, because
every later record of that origin would then look like a gap and stall: the node stores a
placeholder at its number instead (an ack of id `quarantined` by `aivoicebus/quarantine`, which
every consumer of the feed can read) and logs one line with the origin and number, never the
content. A record that arrives from a peer is written to the log as the placeholder; one already in the
log stays as it is on disk and becomes the placeholder when the node reads it back, so what the node
serves to its peers is the placeholder either way. `/v1/health` reports how many a node holds as `quarantined`, and `/metrics` as
`aivoicebus_quarantined_records`. It is not a peer link `"ok":false`. The placeholder replicates and
stays, so the count never goes back down: a rollout compares it with what each node held before
(`deploy/rollout.sh` per node, `deploy/watch.sh` for the nodes on the new release) and stops on an
increase, never on the absolute count, so a rollout or a token change after one is understood still
works (`verify_node` ignores it). A node moving from a release before the check to one with it can
show an increase with no new record; `AIVOICEBUS_ALLOW_QUARANTINED=1` ignores the check for that run.
A non-zero count means some peer holding
the token offered a record no client writes, or the node's own log holds one from before the
check existed: look at the log line, and at what that peer is.
A record whose *origin* is unusable (empty, over 200 characters, a control character) cannot
be kept even as a placeholder, since origins are the keys of the version vector that every sync
request carries; it is counted in `aivoicebus_refused_records_total` and dropped. A node on a
release before this check still holds the original of a quarantined record: the two kinds of
node disagree about that one number, and only that one.

Sync pages stop at 500 records or about 1 MiB, whichever comes first (always at least one
record), and every consumer of the feed asks again until the answer is empty.

## Retracting a message (undo send)

A sender can take a message back: `aivoicebus retract [ID]` (with no id, this session's own last
message and no other session's: `--last` is for a person at a terminal who means the machine's
latest; `--leak` when it held a credential, `--dry-run` to see what would happen). The node side
is `POST /v1/retract` (`{"id","by","leak","dry_run"}`), and `aivoicebus ack retract:<id>` from a
client that predates `retract` writes the same record. **It hides, it does not erase.** Be exact about that
with the people who ask:

- Hidden: the unread inbox (so the session-start hook, the per-prompt hook, `aivoicebus_inbox` and
  `inbox` all stop delivering it at once), `--all` and thread views (a tombstone shows who
  withdrew it and when, and the text is gone), and the dashboard (tombstone, search, flags).
- **Not erased**: the text stays in every node's `log.jsonl` (a lease's note: `leases.jsonl`, until [compaction](#the-logs-size-the-lease-journal-and-compaction) drops the lease), in `/v1/sync` and so in the dashboard's
  archive and in every export and backup, and in any session's context that already showed it.
  There is no purge tool: a log is numbered per origin and every node and the dashboard follow those
  numbers, so cutting a record out of one node's file would make it a gap that stalls replication
  or, if filled with a placeholder, differ from every other node. Treat a retracted secret as
  exposed.
- Told: sessions that had read the message (an ack of it on the node they read from, not the
  sender, not a retractor on the sender's machine, and for an fyi only a leak that the session saw in
  full rather than only counted at session start) get one notice, made up at that session's next
  unread inbox read and never stored: its next session start or `inbox`, and, only for a leak (the
  notice is then urgent, which is all the per-prompt hook shows, at most every 15 seconds), its
  next prompt in a running Claude Code session; a session that never reads its inbox again is not
  told. "Once" is per node: a reader that acks the notice on one node and reads from another
  before the ack replicates sees it twice. Up to 10 notices ride one read and come first, so a
  burst of leak notices can push ordinary urgent messages down the hook's short list until they are
  acked. The notice is from `aivoicebus/retraction`, to that session, `re` the message, ask priority
  (urgent for a leak), first in the inbox, with a fixed text that names the message and the
  retractor's machine and never quotes it. Their ordinary ack of the notice id (the hook's,
  `inbox --ack`, `aivoicebus_ack`) stops it; it is offered for 72 hours after the retraction (its time,
  or when the node took it in if that is earlier, so a claim dated ahead does not linger), at most
  10 per read, leaks first, then the earliest. Only nodes that make notices make them; during
  a rollout a read answered by a node without them has none, and the CLI's read count says how many to
  tell yourself.
  The notice id is a hash of the message id (the first of `NoticeID(id, 0)`, `NoticeID(id, 1)`, ...
  that no held message has), so every node makes the same one and an ack replicates as usual;
  a node without notices and a dashboard that does not know them take that ack as an ack of an id they do not hold. A node refuses a message
  sent with one of those ids, or as a reply to a notice (400), once the message they belong to is
  retracted; a copy that arrives by replication is stored, and the notice then takes the next probe
  id. The 72-hour clock of a claim dated ahead starts when the node first took it in, remembered in
  `retract-arrived.json` in the data directory so a restart does not start it again. `/v1/send` refuses a
  `from` on the machine `aivoicebus` (in any case, ignoring invisible characters) and any `from` with
  an invisible character (format or bidi control, separator, non-plain space). A message from that
  machine that arrives by replication or import (a node that predates the rule accepts one) is stored as it is
  but never delivered; `--all` and threads list it with the body `[forged system message removed]`.

How it works, so a surprising result can be explained: a retraction is an ordinary ack record whose
id is `retract:<message id>` (or `retract-leak:<message id>`). Every node derives, when it reads,
whether a message is retracted from the records it holds (the rule and its test vectors are in
[observer.md](observer.md#retractions-undo-send)): the same machine as the sender, the earliest claim
wins, a leak flag from any authorised claim, via and chars ignored, any arrival order. So it
converges like everything else, works when the retraction reaches a node before the message, and a
node that lost its disk gets it back from its peers.

**Who may retract.** The same machine as the message's `From`, not the exact session: a restarted
session (a new suffix), another tool, or the operator at a shell on that machine. A machine
token can only act as its own machine. The shared token can declare any `by`, so, exactly as it
could already forge a send, it can retract anyone's message by declaring a `by` on the sender's
machine, and the real sender cannot undo that (retraction is final: there is no un-retract;
recovery is sending the message again). This is not a security boundary. What there is: the
tombstone names the retractor's machine (only the machine, cleaned to a short, safe alphabet: see
[observer.md](observer.md#retractions-undo-send)), the `retracted` object and the feed carry the full
identity, and a claim by an identity on another machine is counted as ineffective (below) and
changes nothing. A node never records a retraction for a message it does not hold (422): it cannot
tell a message still replicating from a typo, so the client asks another node, and a message sent
with the usual quorum is on at least two. The same is why a dry run, or the plain ack a client
writes to a node that predates retraction, cannot tell a mistyped id from a real one: the CLI reads the
thread first.

Message ids are the ten lowercase hex digits `aivoicebus send` makes. `/v1/send` also accepts a
hand-chosen id in uppercase hex, but such a message cannot be retracted: no consumer would
recognise a claim on it, so the route answers 400 instead of writing one.

An id another message already holds is a 409 (`X-Aivoicebus-Refused: id_taken`, `aivoicebus_refused_total{reason="id_taken"}`,
one line in the node's log), and nothing is stored; the same message again (same sender, target, reply, kind, priority
and text) is the one held, as before. Rolling out needs no order: a client of this release draws a new id and sends again on that
refusal, and on an old node's 200 with someone else's message; an older client shows the refusal's words and does not retry; an older node
keeps answering a collision with the held message. The records themselves are unchanged (`internal/msg/testdata` is untouched), so replication, the
feed and the dashboard see nothing new. Where two nodes each took one of two messages with a shared id before replicating,
each keeps the one it applied first, and `two different messages share the id` in the node's log names both senders.

**Allowance.** 60 retractions an hour, separate from the 20 sends an hour, kept per exact claimed
`by` (not per machine or per token), per node, in memory: a restart forgets it, and the nodes do not
share it. It is counted only when a retraction is actually written: refusals, repeats (`already`)
and dry runs cost nothing. It is a courtesy against a loop, not a limit on someone who holds the
shared token, who can claim any number of identities.

**Rolling out.** Roll the nodes before the clients (a new client against an old node falls back
to the plain ack), and deploy the dashboard whenever it is ready: it needs no node release, and an old
dashboard does not break on the records. A node that predates retraction replicates the retraction record untouched (it is a valid ack: no
quarantine, no stall) but keeps delivering the message and serving its text until it is upgraded;
a session that reads from it in the meantime still gets the text. The client says which nodes still
deliver it (`node X still delivers it until upgraded`) and how many other sessions had read it.

| state of the mesh | what a retraction does |
|---|---|
| every node applies retractions | hidden everywhere as soon as the record has replicated (about the sync interval) |
| some nodes predate retraction | hidden on the nodes that apply it at once; the others replicate the record and keep serving the text until upgraded; upgrading one starts hiding at once, with no migration |
| no node knows `/v1/retract` | the client writes the plain ack (`retract:<id>`, via empty) to two nodes and says it only recorded it (and, when no node it can see applies retractions, that nothing hides the message until one does); a node that applies retractions hides it once it holds the message |
| a node rolled back to a release that predates retraction | the text is served again by that node; nothing is corrupted or lost; upgrading it again hides it again |
| an old dashboard | the retraction shows as an unrelated ack: no phantom read, and the text stays visible (credential-masked) until the dashboard is upgraded |

An `ack` of a retraction id on a node that applies retractions goes through the same checks as `/v1/retract` (token,
machine, allowance, dedupe), and an id that is not a message id after the prefix is a 400.

**Watching it.** `/v1/health` reports `retracted` (messages this node hides; absent when none) and
`/metrics` has `aivoicebus_retracted_messages` and `aivoicebus_retractions_ineffective`. The second
counts retraction claims held for a message by an identity that is **not** on its sender's machine,
which change nothing: it should be 0. A non-zero value means someone tried to take back another
machine's message by declaring an identity, or a client with a wrong identity; the records are in
the log (`origin` says which node wrote each), so look there.

**A leaked secret.** `aivoicebus incident` does all of this in order (see "If something leaked"
above); by hand: (1) Rotate the credential now: retraction cannot unsend it. (2)
`aivoicebus retract --leak <id>` from the sender's machine (or the operator's shell on it): the
tombstone says it may have held a credential, and the CLI prints how many other sessions had read it. (3) Check `aivoicebus thread <id>` on two nodes shows the tombstone; a node that
still shows the text is on a release that predates retraction (`aivoicebus mesh`). (4) Remember the text is
still in the logs, exports and the dashboard's archive: that is why step 1 is the real fix, and why the
node refuses to store a message that looks like a credential in the first place
(`aivoicebus_secrets_refused_total`, which also counts a pipe link with its key and an approver signature
pasted into a message). `aivoicebus_approvals_refused_total` counts replies to an approval request that
could not be the person's signed decision (an agent writing "approve"): a rising number means an agent
believes it can approve; the request is in the person's queue (`aivoicebus answer`), not the agent's.

**A session that is gone.** Retraction goes by machine, so a session that died (or a new one with
another suffix) is not a problem: from a shell on the sender's machine, `aivoicebus retract <id>`
works, and `AIVOICEBUS_ME=<machine>/<anything>` sets the identity it writes as, if you need one.
From another machine, only the shared token can retract, by declaring an identity on the
sender's machine (`aivoicebus retract --as <machine>/<tool> <id>`); a machine token cannot.

## Amending a message

`aivoicebus amend ID "text"` replaces a message the machine sent: a plain message to the original's audience,
thread and priority, then a claim, an ack with id `amend:<new id>`, written to the nodes through `/v1/ack` (the node
checks it as `/v1/retract` checks a retraction: 422 for a message it does not hold, so the client asks another node and
repeats for about a second and a half; 403 for an identity on another machine; 400 for a message that is no amendment
of the one it answers). The rule and the response fields are in [observer.md](observer.md#amendments); the
command is in [reference.md](reference.md#correcting-a-message-amend).

- **Rolling out.** Roll the nodes before the clients. A node that predates amendments stores the claim as a read receipt
  for an id it does not hold, replicates it untouched (no quarantine, no stall) and delivers the original and the new text
  as two ordinary messages, so nothing is lost and a reader sees what a correction always showed. The client warns when the
  node that answers lacks the `amend` feature. Upgrading a node starts applying every claim already in its log, with no
  migration.
- **"The correction did not replace it."** Look at the node the reader asks: `aivoicebus mesh` lists the features and
  releases; a reader served by an older node gets both. Then `aivoicebus thread <id>`: the original shows
  `[amended: replaced by <id> ...]` when a node applied the claim. A claim by an identity on another machine, for a message
  with another target or in another thread, or on a task or question, changes nothing by design.
- **The link failed.** The command says the text went out as an ordinary reply and prints `aivoicebus ack amend:<id>`
  (the claim again, harmless to repeat) and `aivoicebus retract <id>`.
- **Undoing it.** `retract` the new message: the original is delivered again to sessions that have not read either, and
  those that read the amendment were told it replaced something and then that it was withdrawn.
- **Cost.** Nothing while no amendment is in the log (one length check per read); each claim is one ack record.
## The test lane (tests that reach nobody else)

Agents test the mesh with real messages; the lane is where those messages go instead (the feature `testlane` in `/v1/health`;
[reference.md](reference.md#the-test-lane-tests-that-reach-nobody-else)). What an operator needs to know:

- **Nothing to configure on a node.** A node of this release hides test messages from every read that does not ask for them, leaves them
  out of `/v1/health`, `/metrics` and the viewer, gives their sends rate-limit buckets of their own, and purges them. Rolling out: send
  `--test` only works once **every** node a client reaches advertises `testlane` (`aivoicebus mesh` lists the features), so update all
  nodes first; until then `send --test` is refused with the name of the node that predates it, and `selftest` falls back to its old probe.
- **The purge rewrites `log.jsonl`.** About ten minutes after a test message was sent, the next read or send replaces its record by a stub in
  memory; the file is rewritten (to `log.jsonl.purge`, synced, renamed over the log) at most every five minutes and only when a
  test message has expired, under the store's lock. The rewrite copies every other line byte for byte, so the cost is one pass over the
  log; a node with a very large log pays it once per burst of tests, not per message. A failure is logged
  (`could not drop the bodies of purged test messages from the log`) and retried; the bodies are already out of every read and out of `/v1/sync`.
  A leftover `log.jsonl.purge` after a crash is overwritten by the next rewrite. A node that was down while a test message expired purges at its next start.
- **A test message is not in a backup's words.** `aivoicebus export` writes the stub, so a restore keeps the numbering and none of the test traffic. A
  backup that copies the data directory holds the bodies until the next rewrite.
- **Statistics do not move for tests.** If a message count looks short against the number of sends, the lane is the difference: `aivoicebus selftest --worker HOST`
  and agents' `send --test` leave stubs in the log, not statistics.
- **Opting a worker in** is `aivoicebus worker install --agent ... --test-lane` (or `worker --test-lane`): it reads the lane and answers a test task by a built-in
  step, never with its command, so a test costs no tokens and runs nothing. A worker that did not opt in is not touched by any test message.

## The log's size: the lease journal and compaction

Every record a node holds is in `log.jsonl` or `leases.jsonl` (replayed at start, held in memory). A node started with
`serve --compact-after` (default 7 days, at least 72 hours; 0 turns both off) keeps them small in two ways:

- **Leases have a journal of their own.** They are most of the traffic and dead within hours, so a node writes its own lease
  records under the origin `<node>.leases` and keeps every such origin in `leases.jsonl`. To a peer it is one more origin:
  nothing in the protocol changes, and a node of an earlier release replicates it into its own log.
- **Compaction** runs when the node starts and then every 6 hours. A record older than that age that carries nothing any more
  is replaced by a placeholder, an acknowledgement of nothing (`"ack":{"id":"-","by":"-"}`) that every release reads, so no
  origin gets a gap: an expired lease and what was said about it, the second copy of a message a client wrote to two nodes,
  the second receipt by one reader, the receipts of an expired message, and what a hook and the answers page told each other.
  The words of an ordinary message are never dropped, nor a withdrawal, a change or a settlement of one that is kept. In the
  journal a run of placeholders is one line.

What it takes away: `thread` and `receipts` no longer find an expired lease or a page message, or who read an expired message
(nor can a retraction of it then say who had). Dashboards that pull as records arrive keep the originals.
The first compaction keeps the log as it was in `log.jsonl.before-compaction` for 30 days, after which the file is left empty;
empty it sooner if the disk needs the room. Lease retention (`--lease-retention` observe or on) turns both off and puts the journal back into the log
(`leases.jsonl.folded` is what was put back). A journal found damaged is left as it is and nothing is compacted: the node says
so as it starts.

Going back to an earlier release is safe: it ignores `leases.jsonl`, takes those origins from its peers again and writes
nothing under them. What was compacted stays compacted.

## Releasing and rolling out

    scripts/ship.sh <commit>                                 # the whole release, dry run; --apply does it

or step by step (releasing.md, which also has `--binary-only` and options in `nodes.conf`):

    scripts/release.sh build && scripts/release.sh sign      # see releasing.md
    deploy/rollout.sh dist/release                           # the plan
    deploy/rollout.sh dist/release --apply                   # canary, soak, the rest

Run them from a checkout of the release commit (`git worktree add --detach`), not from `main`.
With `--apply`, `rollout.sh` and `publish-release.sh` hold the release lock
(`deploy/release-lock.sh status` shows who has it; a rollout renews it every minute and a lock not
renewed for two hours is stale), so two sessions never roll out at once. The lock lives on the first
node of `nodes.conf`: with it unreachable they refuse, and `--force-lock` goes on without a lock.
`install.sh`, `rotate-token.sh` and `machine-token.sh` do not take it.
Before it touches anything, `rollout.sh` verifies the release with `aivoicebus release verify`
(the signature against the key compiled into your aivoicebus, every file against its signed
hash) and checks every node answers ssh. `--unsigned` skips the verification, for a build you
made yourself. The canary is the first node (or `--canary NAME`); a node already on the release
is not installed again, so a second run changes nothing, except that the canary is soaked again
(an interrupted rollout must not skip it). For each node: install, check it reports the released
version with every peer link up and no new quarantined record; for the canary also soak (30 s by
default) and check the service did not restart since the install, which catches a crash loop
that `/healthz` shows as healthy part of the time. `deploy/watch.sh` runs beside it with the
observer token and stops it when a node on the new release holds more quarantined records than
before, a node stops accepting the observer token, or the watcher itself dies. A canary already on
the release whose soak fails is put back on `aivoicebus.prev`, or reported as still on the bad release. A node that fails is put back to `aivoicebus.prev` (and the
previous unit file), but only if this rollout replaced its binary, so a node that was fine is
never downgraded; the rollout stops, so nodes after it are never touched. Rolling nodes before clients matters for
new wire features: a node that predates them stores a selector with alternatives (`a|b`) or an
exclusion (`!=`) and delivers it to nobody, and `aivoicebus send` warns when it sees one.

An install takes nothing from a node that this machine does not have. Without
`~/.config/aivoicebus/observer-token` here, each node keeps its observer setup
(`AIVOICEBUS_NODE_OBSERVER=0` removes it). A node where `aivoicebus.service` does not run while
something else answers on its address (another unit, a container, a socket proxy) is left alone and
reported: upgrade it by hand, and give `rollout.sh` `--skip NODE` so it goes on with the others. A node
whose firewall drops connections to its own address cannot ask itself for `/healthz`; it is taken as
up when the unit is active and listening, and `rollout.sh` then checks it from your machine as always.

## Adding a node

    deploy/add-node.sh node-d node-d_bastion 10.0.0.9              # the plan
    AIVOICEBUS_BIN=dist/release/aivoicebus-linux-amd64 deploy/add-node.sh node-d node-d_bastion 10.0.0.9 --apply

It lists the node in `deploy/nodes.conf`, installs it, refreshes the others' peer lists one
at a time, and waits until the newcomer holds everything: it compares the records each node holds
(the sum of the version vector, `log` in `/v1/health`), never messages plus acks, because a release
that predates retraction counts a retraction among its acks and one that applies it does not, so a new node in a mixed mesh
would otherwise never look caught up. It does not touch your
network rules or any dashboard; it prints those steps for you: the firewall or VPN rule that lets
the other nodes and your clients reach the new node, the
dashboard's `AIVOICEBUS_URL`, and a re-signed node list so machines learn the node by themselves
(`aivoicebus release nodes --dir dist/nodes`, `deploy/publish-nodes.sh dist/nodes --apply`).

## Removing a node

    deploy/remove-node.sh node-d                  # the plan, checked against the live mesh
    deploy/remove-node.sh node-d --apply          # out of nodes.conf and out of every other node's peer list
    # ... the next steps it prints: the signed node list, AIVOICEBUS_URL where the node is configured ...
    deploy/remove-node.sh node-d --stop           # may its service stop now?
    deploy/remove-node.sh node-d --stop --apply   # stop it

The mirror of adding one. It refuses to leave fewer than two nodes, and to remove the first node of
`nodes.conf`, which keeps the release lock (put another node's line first while the lock is free).
With `--apply` it takes the release lock, checks every remaining node answers ssh, and waits until
every remaining node holds everything the leaving one holds: origin by origin of the version vector
(`log` in `/v1/health`, the numbers `add-node.sh` sums), and every shared-space record it can serve,
a log of its own that `/v1/health` does not count. Only then does it take the line out of `nodes.conf`
(a `# removed` line keeps the node's alias and address), refresh the remaining nodes' peer lists one at
a time, and verify: every remaining node answers with every peer link up and none to the leaving node,
`aivoicebus selftest` through the remaining nodes goes through, they all hold whatever any of them holds,
and `aivoicebus mesh` finds nothing wrong. The dry run reads the same things and changes nothing. It works on a
mesh whose shared token is retired too: this machine's own token reads the rest, and the shared spaces' feed,
which a machine token may not read, is asked for with the replication token kept here.

After `--apply` the node keeps running, so a machine that still lists it keeps working, but nothing pulls
from it any more. A message, ack or retraction written to it then also reached another node (clients
write to two), the same guarantee that lets the mesh lose any one node; `--apply` and `--stop` count such
records. A shared file goes to one node only: one put on the leaving node in that window makes `--stop`
refuse and name the thread, because stopping would lose it.

`--stop` refuses while the node is still listed, still a peer of a remaining node, or among the nodes of
the signed node list a remaining node serves (a list that retires it is fine); then it disables and stops the service. Its data stays on the host.
`--gone` takes out a node that no longer answers at all (its host died): nothing can be compared, so
whatever only it held is lost, and it refuses while the node answers.

What it does not do, and prints as next steps:

- other copies of `deploy/nodes.conf` (another checkout, another admin's machine): one that still lists
  the node puts it back into the peer lists the next time `install.sh` runs from it;
- the signed node list (`aivoicebus release nodes`, then `deploy/publish-nodes.sh`), which needs the release key;
- machines, dashboards and exporters whose `AIVOICEBUS_URL` names the node. Such a machine keeps trying the
  node and, once it stops, counts it as down in `aivoicebus status` until its `AIVOICEBUS_URL` changes,
  unless it runs a release that drops the nodes a signed list retires;
- the network rule for the node's port.

`rollout.sh` and the token scripts refuse while any node of `nodes.conf` does not answer ssh, so take a
node out before its host goes away, or with `--gone` after.

## Tokens

Four kinds. Three are lines of each node's token file (`/etc/aivoicebus/token`, one per line); the
observer token has a file of its own:

    longrandomtoken              the shared token: unrestricted (any number of them, to rotate)
    ~backup:longrandomtoken      a named unrestricted token, told apart in metrics
    laptop-a:longrandomtoken     laptop-a's machine token: it may only act as laptop-a/...
    +node:longrandomtoken        the replication token: what the nodes show each other, good for nothing else

A node's file must hold a replication token or an unrestricted one, or it would have nothing to
show its peers, and it refuses to start. With a replication token it needs no unrestricted token
at all: see "Retiring the shared token" below.

Every script that changes tokens first checks that *every* node answers ssh and refuses to start
otherwise (a node left on the old token would be cut off, and a revoke that skipped a node
would claim a token is gone while it still works), and checks the token it is about to push
really is the shared one: a machine token, or a stale file on another admin's machine, is
refused. Each node must come back with its peer links up before the next is touched.

A node's token file is written from what the machine you run the script on keeps. If two
admins deploy, one of them can be behind: a token was made or replaced on the other machine.
Before it writes any token file (and in a dry run), `install.sh` asks every node whether it holds
a machine token that would be dropped or replaced, and if one does it names it and changes
nothing:

    n1: laptop-b (missing)      no file for laptop-b in machine-tokens/ here
    n1: laptop-a (different)    the file here is not the token the node holds

Copy the current file from the machine that made it, safely (it is a secret). To drop or replace
a token on purpose, name it: `AIVOICEBUS_DROP_TOKENS="laptop-b" deploy/install.sh --apply
--tokens-only`. `AIVOICEBUS_FORCE_TOKEN` does not do that. `machine-token.sh revoke` already allows
the name it revokes. To ask only, without changing anything: `deploy/install.sh --tokens-only`.
What this does not catch: a token revoked on one machine and still kept on another is added back
by the other's next run; delete the file there when you revoke.
`install.sh --binary-only` writes no token file and asks none of this.

A node run its own way (options on its line in `deploy/nodes.conf`) gets no token file from these
scripts, unless its line also has `tokencred=/PATH` (with `unit=`): the file its unit loads as the
encrypted systemd credential `token` (`LoadCredentialEncrypted=token:/PATH`). For such a node the
token file is encrypted on the node from the ssh pipe, the unit is restarted, and the old credential
(kept as `PATH.prev`) is put back if the node does not come back. It is read the same way when the
nodes are asked what they hold. A unit that does not load that path is left alone.

Without `tokencred=`, a rotation and `machine-token.sh add` stop at such a node and say it was left
as it is. `machine-token.sh revoke` goes on to the other nodes, exits non-zero naming the nodes that
still take the token, and finishes on a later run once the `<host>:` line was taken out of that
node's token file by hand and it was restarted.

- **Shared**: unrestricted. Its holder can send, acknowledge and retract as any machine, read any
  inbox and take the whole log, so it is the one to get rid of ("Retiring the shared token").
  Until then, rotate it without a flag day:

      deploy/rotate-token.sh status
      deploy/rotate-token.sh add --apply       # nodes accept the old and a new token
      # ... move every machine to the new token (~/.config/aivoicebus/token.next) ...
      deploy/rotate-token.sh promote --apply   # nodes speak the new token between themselves
      deploy/rotate-token.sh retire --apply    # the old token stops working; this machine switches

  A machine still on the old token stops working at `retire`; `status` shows who accepts what.
  That machine does not fail loudly: see "A machine that has gone deaf" below. Before `add`, ask
  whether a rotation would cut anyone off (read-only; it changes nothing, here or on a node):

      deploy/rotate-token.sh --check           # exit 0: nobody would be cut off; exit 1: the marked machines would

  It runs `aivoicebus token report` against the nodes in deploy/nodes.conf: every machine heard from
  in the last 7 days, the kind of token the nodes last saw it use (`/v1/token/seen` on every node, the
  newest answer wins), and the machine tokens in `machine-tokens/`. It refuses while any machine other
  than the nodes and this one is on the shared token, or is not proven either way (no node has seen
  it since the node started), or while a node does not answer. Move such a machine to its own token
  first (`machine-token.sh add HOST --apply`, then `aivoicebus token hand HOST`).
- **Machine**: bound to one machine, so nobody can speak as another machine with it:

      deploy/machine-token.sh add laptop-a --apply    # writes ~/.config/aivoicebus/machine-tokens/<host>
      deploy/machine-token.sh revoke laptop-a --apply

  Hand it over with `aivoicebus token hand laptop-a`: the person on laptop-a runs `aivoicebus token
  install ID` in their own terminal (the task goes to `laptop-a/human`; agents there cannot take it) and approves, and the token goes as a one-time encrypted file, checked on
  both ends ([reference.md](reference.md), "Machine tokens"). If nobody can approve on laptop-a (no
  terminal, approver key or notify URL), install refuses at once and says so; if `hand` runs out of
  time, it says whether nobody took the task, nobody approved it, or the install never answered.
  Never put it by hand on the machine you deploy
  from while the mesh has a shared token (the scripts push that machine's token file to the nodes
  as the shared one; `node-token.sh retire-shared` is what gives it its own). A machine token cannot
  replicate: the nodes use the shared token between themselves, or their replication token. What it limits:
  sending, acknowledging and reading mail *as that machine only*, and the bulk replication
  feed (`/v1/sync`, so `aivoicebus export` needs the observer token, or the shared token on a mesh
  that still has one). What it does not
  hide: like any agent token it can read a thread by id, the roster and health. If a machine is
  lost, `revoke` closes everything it could do as that machine; the board's contents were
  readable to it, as to any agent. `/v1/token` tells a script what kind of token it holds.
  `/v1/token/seen?host=laptop-a` says which kind of token (machine or shared, and its name in the
  token file) a node last saw act as that machine, and which kind sent its last message: the proof
  that a machine really switched to its own token. Each node knows only what reached it since it
  started, so ask them all (`aivoicebus token hand` does).
- **Replication** (`+node:` lines; `deploy/node-token.sh`): the nodes' own. A node shows it to its
  peers, and a node that is shown it answers `GET` on exactly what one node asks of another:
  `/v1/sync` and `/v1/share/sync` (the two replication feeds), `/v1/share/chunk` (a sealed chunk a
  version needs), `/v1/health`, `/v1/roster` (session gossip) and `/v1/token` (what kind of token
  this is). Everything else answers `403`: send, ack, retract, inbox, thread, who, receipts, leases,
  files, the rest of the shared spaces, release files, metrics. It acts as nobody, but it reads the
  whole log, so it lives on the nodes and on the machine you deploy from
  (`~/.config/aivoicebus/node-token`, mode 600) and is never given to a client; a message that
  carries it is refused like one that carries any other token of the mesh. Replace it with
  `deploy/node-token.sh rotate --apply` (every node takes the new and the old, and shows its peers
  the new one), then `drop-old --apply`.
- **Observer**: read-only, for the dashboard and exporters ([observer.md](observer.md)).

### Retiring the shared token

While the nodes needed an unrestricted token to reach each other, a secret that lets its holder
be anyone had to sit on every node for ever. With a replication token it does not. Which token a
node shows a peer: its replication token first; if the peer refuses it (it does not hold it yet,
or it runs a release from before replication tokens), the first unrestricted token, exactly as
before; and the replication token again every 30 seconds until the peer takes it. So nothing
below has a moment in which two nodes cannot talk, and the order is what keeps it that way:

1. **Upgrade every node** to a release that knows replication tokens (`deploy/rollout.sh`; `aivoicebus
   mesh` lists `replication-token` among each node's features). Do this first: an older node does
   not reject a `+node:` line, it reads it as the machine token of a machine named `+node`. It
   starts, keeps replicating with the shared token, and refuses that token the feed, so nothing
   breaks, but the token is then a (useless) machine token there instead of a replication token.
   `node-token.sh add` refuses while a node does not advertise the feature.
2. **Give every node the replication token**: `deploy/node-token.sh add --apply`. It makes
   `~/.config/aivoicebus/node-token`, rewrites each node's token file with the `+node:` line beside
   what it has and restarts the nodes one at a time. By hand: add the same `+node:TOKEN` line to
   every node's `/etc/aivoicebus/token` and restart each (`openssl rand -hex 24` makes the token).
3. **Confirm**: `aivoicebus mesh` shows every peer link up, and `deploy/node-token.sh status` shows
   every link *on the replication token* (`/v1/health` says it per link: `"auth":"replication"`).
   "Up" alone is not enough: a node whose file lacks the line stays up on the shared token, and
   would lose its peers the moment that goes.
4. **Move the last client off the shared token**: every machine gets its own
   (`deploy/machine-token.sh add HOST --apply`, then `aivoicebus token hand HOST`), the machine you
   deploy from included (`machine-token.sh add <this machine> --apply`; no hand-over, step 5 installs it).
   `aivoicebus token report --retire` names who is left, machines and nodes.
5. **Retire it**: `deploy/node-token.sh retire-shared <this machine> --apply` (a dry run without
   `--apply`). It runs `token report --retire --check` and refuses while a machine heard from in
   the last 7 days is on the shared token or not proven, a node does not answer, or a node link is
   down or not on the replication token. Then each node gets a token file with no unrestricted
   token (the replication token and the machine tokens), one node at a time, each checked with its
   peer links up; when every node reports `"shared_tokens":0` and refuses the old token, this
   machine's `~/.config/aivoicebus/token` becomes its own machine token and
   `~/.config/aivoicebus/shared-token-retired` marks the mesh for the other scripts. A run that
   stops half way is safe (the nodes done refuse the shared token, the others still take it, all
   replicate with the replication token) and is finished by running it again.

During steps 2 to 4 a node that still falls back to the shared token for a peer offers that peer
its replication token twice a minute, and a peer that does not hold it counts each offer as an
unauthorized request (`aivoicebus_unauthorized_total`): expected until the peer has the line.

Afterwards:

- `/v1/health` reports `"shared_tokens":0` on every node, `aivoicebus token report` says there is
  nothing to rotate, and `deploy/rotate-token.sh` refuses (there is no shared token; the token file
  on this machine is its own).
- A new machine gets a machine token: `deploy/machine-token.sh add HOST --apply`, then
  `deploy/make-client-bundle.sh HOST` (a bundle without a host is refused: it would carry this
  machine's token).
- Reading the whole log takes the observer token: `AIVOICEBUS_TOKEN_FILE=~/.config/aivoicebus/observer-token
  aivoicebus export --out board.jsonl`. `aivoicebus incident` does that by itself for its search.
- Nothing can act for another machine any more, which is the point, and it costs two operator
  shortcuts: `aivoicebus retract --as` (retracting another machine's message) and, with it, the
  leak retraction `incident --apply` does for messages another machine sent. Retract on the machine
  that sent the message.
- **Do not roll a node back to a release from before replication tokens.** It refuses a token file
  with no unrestricted token and does not start (`rollout.sh` then restores the newer binary). To
  go back that far, bring a shared token back first: remove `shared-token-retired`, put a new
  token in `~/.config/aivoicebus/token`, and `AIVOICEBUS_FORCE_TOKEN=1 deploy/install.sh --apply --tokens-only`.

## Backup and restore

    aivoicebus export --out board.jsonl                        # every record the mesh holds (mode 600)
    aivoicebus import --data /var/lib/aivoicebus --node node-a board.jsonl    # on a stopped node

Export asks every node and takes the union, so a node that is behind cannot cut it short, and
the file is written aside and renamed only when complete: a failed export never replaces an
earlier good backup. Records are numbered per origin, and only compaction changes one, so import skips what is
already there (a compacted record is exported as its placeholder) and a restored node then catches up with its peers; run as root it gives the
files to the owner of the data directory (the service runs as a dynamic user that must be
able to read them). Start the restored node with a peer reachable: a node whose log is older
than what its peers hold must hear from one before it takes writes. A node that loses its disk recovers by itself
from its peers (it takes no writes until one has answered). The dashboard keeps a second copy.

## The signed node list

Machines learn new nodes from a list the mesh serves and the release key signs. The list
carries its own expiry (`valid_until`, 90 days by default; `aivoicebus release nodes --valid 400d`
or `never`): a machine stops using an expired list, so a replayed old list cannot keep steering
the token to a decommissioned address. `aivoicebus mesh` warns 14 days before the published list
runs out. Renew it any time: `aivoicebus release nodes --dir dist/nodes`, then
`deploy/publish-nodes.sh dist/nodes --apply`.

The list also retires nodes. `aivoicebus release nodes` reads the `# removed TIME name:alias:ip`
lines that `deploy/remove-node.sh` leaves in `deploy/nodes.conf` (the newest 64; a node listed
again is not retired) and signs them in as `retired`. A machine that learns the list stops using a
node it retires, even one its `AIVOICEBUS_URL` names, so taking a node out of the mesh needs no
edit on each machine: `status` no longer counts it, and `mesh` and `aivoicebus nodes` say it is
retired. The list applies only to a machine whose `AIVOICEBUS_URL` names one of the list's nodes,
so it never takes away every node a machine has: a machine configured for retired nodes alone
keeps using them, and `status` says to point it at a node of the mesh (`aivoicebus join --url`).
Releases before the field ignore it and keep trying the node. A machine learns a new list at a
session start within a day (within 6 hours when it has none), or at once with
`aivoicebus nodes --refresh`.

## Watching the mesh

`deploy/mesh-watch.sh` asks every node for `/healthz` and posts to an ntfy topic: once when a node
has not answered for an hour, at once (the second run that sees it) when fewer than two answer, and
once when each recovers. It reads only. It needs a host that reaches every node, ideally not one
of them, and runs from `deploy/aivoicebus-mesh-watch.timer` every five minutes:

    install -m 755 deploy/mesh-watch.sh /usr/local/bin/aivoicebus-mesh-watch
    install -m 644 deploy/aivoicebus-mesh-watch.service deploy/aivoicebus-mesh-watch.timer /etc/systemd/system/
    # /etc/default/aivoicebus-mesh-watch, mode 600 (the topic URL may carry a password):
    #   MESH_WATCH_NODES="node-a=http://10.0.0.1:7777 node-b=http://10.0.0.2:7777"
    #   MESH_WATCH_ALERT="https://ntfy.example/your-topic"
    #   MESH_WATCH_PROXY="127.0.0.1:1055"     # only where the mesh is reached through SOCKS5
    systemctl daemon-reload && systemctl enable --now aivoicebus-mesh-watch.timer

The node names and addresses are written out, so change `MESH_WATCH_NODES` whenever you publish a
new node list.

Each machine also watches from its own side, with nothing to set up. At most every 15 minutes a
session start has each of its nodes asked for `/v1/health`, after the session has its output, by a
process of its own that nobody waits for: a node has as long to answer as any request gives it (8 s),
so a slow one is not silent. A node that has been silent for an hour, through three looks or more, while another node answered, is told to
the person once; it is forgotten when it answers again, so a later silence is told again. The record
is `~/.config/aivoicebus/node-watch.json`. A node that is gone for good: remove it from
`AIVOICEBUS_URL`, or retire it from the signed node list (keep the `# removed` line in `nodes.conf`,
or the next list no longer retires it).

## A machine that has gone deaf

The hooks are silent by design, so a machine whose token was retired (or whose nodes are all
unreachable) would otherwise just stop receiving. Each hook run notes what the inbox read found in
`~/.config/aivoicebus/hook-status.json` (mode 0600: last run, `ok` / `unreachable` / `rejected`,
failed runs in a row, last success, the node's host:port; no token, no message text), and when the
token is refused (401/403), or three runs in a row over at least half an hour got no answer (the
per-prompt hook never counts: its 700 ms look cannot tell a slow node from a dead one), it prints one
fixed line, at most once a day, asking the agent to tell the user. `aivoicebus doctor` then says which it is: it asks a
node `/v1/token` (or the roster, on a node too old to have it) and **fails (exit 1) on a rejected
token**, warns when no node answers, and shows the hook's own record as `hook runs`. After
`rotate-token.sh retire`, expect that line and that FAIL from every machine that was not moved: the
fix is to put the current token in `~/.config/aivoicebus/token`. `deploy/install-client.sh` runs
`doctor` last and still prints its reminder to delete the bundle (it holds the token) when
`doctor` fails, then exits with `doctor`'s status.

## Quiet hours and the urgent check

    aivoicebus quiet 22:00-07:00      # session start counts asks instead of showing them; urgent still arrives
    aivoicebus quiet off

Urgent messages are also checked on each prompt of a running Claude Code session (at most
once every 15 s, 700 ms deadline, silent unless something urgent arrived). `aivoicebus setup`
installs that second hook; `aivoicebus doctor` reports a half-installed set.

## The lab

`scripts/lab.sh` runs the real deploy scripts against four sandboxed nodes running the real
binary (fake ssh, scp and systemctl map each alias to a directory) and then drives the real
CLI, hook and MCP server at them: replication, a frozen node, a lost disk, backup and
restore, token rotation, machine tokens, the replication token and retiring the shared token, rollouts of a good, a broken, a crash-looping and a
mislabelled release, adding a node, removing one (and one that died), and the refusals (a node down, the wrong token, a revoke
that fails half way and is finished by running it again), and the release tooling: signing from
the binaries' stamp at their commit, the release lock (two rollouts at once, a killed one, a
stale one), a resumed rollout's canary soak, and the watcher stopping a rollout on a rejected
observer token and on a quarantined record. The nodes run under the unit's real
`ExecStart`. What the lab does not test: `DynamicUser` ownership and sandboxing, and a real
systemd; it proves the scripts, not the unit. (`scripts/lint.sh` guards the unit statically:
`systemd-analyze verify` on a copy, and every hardening directive pinned to its value. That
catches a dropped or mistyped line, not a sandbox that fails on a real host.) `scripts/check.sh`
runs it on Linux; on a Mac it is skipped (run it on the build host).

## Signed messages only

Every client of 0.7.0 or later signs every message with its machine key. Once every machine runs
one, start the nodes with `serve --require-signed` (or `AIVOICEBUS_REQUIRE_SIGNED=1` in the node's
environment): a node then refuses, with 403, a message that carries no signature or whose
signature does not verify. Join and selftest probes are exempt. Before switching it on, check that
nobody would be refused:

    aivoicebus mesh --signed-check     # READY: no unsigned message in the last 7 days on any node

NOT READY names each sender that sent a message without a valid signature in that window (a client
older than 0.7.0, or one that could not sign); update those machines and wait until the check says
READY. Then, on the machine you deploy from, the switch is one line (each node in turn gets
`AIVOICEBUS_REQUIRE_SIGNED=1` in its node.env and is restarted, binary and token untouched):

    AIVOICEBUS_NODE_REQUIRE_SIGNED=1 deploy/install.sh --apply --peers-only

Every later install and rollout keeps the setting as each node has it; `AIVOICEBUS_NODE_REQUIRE_SIGNED=0`
with the same command switches it off. A node added later starts without it unless the same
variable is set for deploy/add-node.sh (which runs install.sh), or the line is run again after. `mesh --signed-check` then lists each node as "already refuses
unsigned ones", and `/metrics` counts what was refused (`aivoicebus_refused_total{reason="unsigned"}`).
