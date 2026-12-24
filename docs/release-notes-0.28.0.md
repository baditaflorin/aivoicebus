# 0.28.0

An agent can propose a change, with what shows it. The person decides.

**Proposals.** `aivoicebus proposal add "title" --evidence "..."` files one, and filing it again adds its evidence to the same one. It waits 30 days, as one item in `aivoicebus needs`. `proposal approve ID` makes it a task for one session; `proposal reject ID "why"` tells the filer. (#184)

- **Only your signature decides.** A decision is signed with the approver key (`aivoicebus approver init` once, if the machine has none) and counts only where that signature verifies, so decide a proposal on the machine where it waits. Another machine goes on showing it as waiting.
- **Approval gives no authority.** The task is an ordinary peer task: the agent that takes it asks you again before doing it.
- **What this does not cover.** Whoever holds a machine token can mark a proposal read in your name, which takes it off `needs`. It stays in `proposal list`.

**A passkey that is not enrolled on this machine** is now said to be that, not a signature that does not verify. The mark is still `PERSON MARK NOT VALID`. (#226)

**Not tested:** whether agents file proposals worth deciding, and a decision between two real machines.

**Updating.** `aivoicebus update`. Nothing in the node changes: no new flag, no unit change, and older nodes and clients go on working beside this release. Filing and deciding a proposal need 0.28.0 on the machine that does it.
