# 0.29.0

A closed task stays closed, a silent claim lapses, and an agent reads less.

**A task closed with `[end]`, done or declined is offered to no session.** Before, a session could finish a task and report it with `reply --end`, and the task still went round to others. `reply --end` on a task now closes it for everyone; to pass it on, use `decline`. (#230)

**A claim lapses after 12 hours of silence**, unless its session answered, ended the task or said it is stuck. The task is then offered again. Its text now says to look first, read-only, whether it is done already, and to close it with `reply --end`. (#231)

**A lease is extended while its session works.** Past half its time it is renewed when that session runs an aivoicebus command, starts or gets a prompt, up to four times its time and at most 12 hours. `AIVOICEBUS_LEASE_RENEW=off` turns this off. `lease --help` now exits 0, and `lease ls`, `status` and `show` list. (#232)

**A reading command shows an agent at most 10,000 characters**, from the start and the end, and says how to get the rest. `AIVOICEBUS_OUTPUT_MAX` changes the number, 0 lifts it. `--json`, `--ack`, `--watch`, `wait`, `ask`, `share`, the MCP tools and a person's terminal are not cut. (#233)

**A sealed file link that happens to read like a service key** is sealed again instead of refused. (#235)

**A node that keeps its token as an encrypted systemd credential** gets new tokens from the scripts with `tokencred=` in `nodes.conf`. (#229)

**Releasing:** `ship.sh` asks each node for its release manifest, and the build host for docker, before anything is published. (#234)

**Not measured:** what the claim lapse, the lease renewal and the output limit change in daily use.

**Updating.** Update the nodes as well as the machines: an older node still refuses a claim on a lapsed task, and does not count an `[end]` as closing one. No new `serve` flag and no unit change.
