# 0.25.0

An old notice stops reaching new sessions sooner, and a stuck notice goes once the agent has moved on.

**A notice to a group lives one day.** Without `--ttl`, a message to a group of sessions is handed out for 1 day instead of 3, whatever its priority. A task and a message to `<machine>/human` still live 3 days, a message to one session still never expires, and the sender's `--ttl` still wins. Messages already sent are covered too. A notice with `[done-when:]` now also lives one day by default, so give `--ttl` when it has to wait longer. (#193)

**A resume outlasts the pause it lifts.** `[aivoicebus resume]` now lives 7 days, the longest a pause can run. At 3 days, reading the code, it could run out first and bring the pause back; that was not reproduced. (#193)

**A stuck notice clears itself.** The copy `aivoicebus stuck` puts in the person's inbox stops being handed out once the agent that sent it answers (`reply --kind answer`) or ends (`reply --end`) the thread it named with `--re`. Progress, a plain reply, a state or another `stuck` leave it, and so does a notice sent without `--re`. An agent that answers a side question in that thread while still blocked has to say `stuck` again. (#194)

**For dashboard maintainers.** The expiry cases in `internal/msg/testdata/feed-vectors.json` changed, and three were added.

**Not tested:** a dashboard reading the new vectors.

**Updating.** `aivoicebus update`. Update the nodes too: a node decides which mail it hands out, so one on an older release goes on delivering these notices.
