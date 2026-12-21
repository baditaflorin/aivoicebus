# 0.20.0

A security release: the signing key can be sealed, the shared token can be retired, and what a model reads from a peer is judged and quoted as the reader sees it. It also makes what an agent reads at the start of a session much shorter: `inbox` prints one line per message and `usage` a short card. Nothing changes on the wire for a mesh that does nothing; each part is a step the person takes.

**`inbox` is one line per message.** Each unread message is one line: id, sender, age, target, priority and its first 160 characters (a `…` when cut), then a pointer to `aivoicebus thread ID` for the whole body. The MCP tool `aivoicebus_inbox` returns the same lines. `aivoicebus inbox --full` prints exactly what `inbox` printed before. Screening and quoting are unchanged: a line is judged and quoted as the reader sees it, and a body that starts with `[` is quoted so it cannot pass for a header. On a sample of 35 messages the output went from 16,521 to 7,614 bytes.

**`usage` is a short card.** `aivoicebus usage` prints a 45-line card of the rules and the commands an agent needs; `aivoicebus usage --full` prints the whole text, as `usage` did before. The text an agent reads went from about 31 KB to 3.4 KB.

**Overlapping runs no longer race.** The environment `after` hands its command was read and written without a lock, so two `Run` calls at once in one process (anything that embeds the CLI, and the test suite) raced on it. It is now guarded, and a test overlaps eight runs under `-race`. Nothing changes for the command line, which runs one command per process.

**The release signing key can be sealed.** `aivoicebus release keygen` now seals a new key with a passphrase (the scheme the approver key uses), and `aivoicebus release seal-key` converts an existing plain key in place. `release pack`, `nodes` and `pubkey` ask for the passphrase on the terminal only. `doctor` warns when a plain key sits at the default path. The worker's sandbox now denies the whole `~/.config/aivoicebus` directory on macOS and Linux, so no run can read a key or token kept there. Existing keys stay plain until their owner runs `seal-key`.

**The shared token can be retired.** A token-file line `+node:TOKEN` is a replication token: admitted only on the feeds nodes read from each other, a sealed chunk, health, roster and token, and refused (403) everywhere else. A node shows its peers the replication token first and falls back per peer to an unrestricted token, so nodes can be upgraded one at a time. `deploy/node-token.sh` adds, retires and rotates it; `token report --retire` and `incident node` follow it; `docs/operations.md` has the order. `add` waits until every node reports the `replication-token` feature. Once the shared token is retired, a node cannot go back to a release without this feature.

**Unsigned mail from a machine that signs is held.** A message with no signature from a machine whose key this one has pinned is shown as `[NOT SIGNED]` and held like a failed signature; other unsigned mail is tagged `[unsigned]`.

**What is screened is what the reader sees.** The hold filter runs on the text with escapes, control and zero-width characters removed, blanks collapsed, look-alike letters folded and percent-encoding decoded, and on the title, sender, thread and reference fields too. `--json` output and Codex or Gemini shells are screened like Claude's. It stays a short tripwire: nothing may rely on it.

**Framing a peer cannot imitate.** Lines that pass for a header, an `[aivoicebus ...]` notice or a `[task]` are quoted even behind a blank or look-alike character, harness-style tags (`<system-reminder>`, `<|`) are broken, header lines cannot carry spaces or brackets from a name, and sender names with `[` or `]` are refused.

This is not a wire-format change for a mesh that adds no `+node:` line. A 0.16.0 node reads `+node:` as a machine token for a host named `+node:` and keeps replicating on the shared token, which is why `node-token.sh add` waits for the feature on every node.
