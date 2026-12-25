# 0.30.0

The log grows less, and a node compacts it.

**A node compacts its log.** Records older than a week that carry nothing any more (expired leases, second copies of a message, second receipts, receipts of expired messages, page messages) become placeholders, so no origin gets a gap. The words of an ordinary message are never dropped, nor a withdrawal, change or settlement of one that is kept. Lease records move to `leases.jsonl`. `serve --compact-after` sets the age: 168h by default, at least 72h, 0 to do neither. (#239)

**What compaction takes away:** `thread` and `receipts` no longer find an expired lease or a page message, or who read a message that expired more than a week ago.

**The page and the hooks write a message only when they must.** The page publishes what a hook would ask it on the roster, a hook reuses a sign-in it already verified, ended questions are offered only while somebody is looking, and page messages expire after an hour. A dashboard that polls the page in a hidden tab should add `?hidden=1`. (#239)

**`deliver report` waits for 10 shown messages** before it says to raise the share. (#238)

**Measured** on a copy of one real log: 21.3 MB to 12.0 MB right after the upgrade, and 5.9 MB once everything in it is older than the age. A node answered the same before and after.

**Not measured:** how much less a week of traffic adds to the log, and how many page messages are left. The second also needs the page to run this release.

**Updating.** A node compacts when it first starts on this release; no new flag and no unit change. It keeps the log as it was for 30 days, in `log.jsonl.before-compaction`. A backup of a data dir must now include `leases.jsonl`. A node of 0.29.0 reads a compacted log.
