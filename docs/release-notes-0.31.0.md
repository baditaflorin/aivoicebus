# 0.31.0

**At its next update every machine gets the three Claude Code question hooks**, with or without a passkey. Without one they send no question, only a notice (machine name and a random id), at most once an hour, that the machine has none. A project with `.aivoicebus-off` stays silent. (#242)

## Answering from one place

- While questions are kept for the page, the page says where a kept question waits and which word kept it. A kept question's text and header then leave the machine for the page's relay, a password question included. (#241)
- A destructive question can be answered from the page or from another Mac, one fingerprint for each answer. **Off by default**, turned on for each machine and each passkey or key: `person passkey allow-destructive NAME`, `person allow-destructive NAME`. Passwords, secrets, keys, access, permissions, sign-in, sudo, root, admin, firewall and guards stay at their computer. (#243)
- Know the limits before turning it on: on the page the fingerprint dialog shows no words, the list of risky words does not catch every phrasing, and a program running as you can turn the setting on. See `docs/passkey-destructive-answers.md`.
- A question with a part the page cannot show is answered in the app only.
- `aivoicebus person passkey enrol-on HOST...` enrols this Mac's passkey on other machines over ssh. (#244)

## Not forgetting

- `aivoicebus say --rule NAME --to all --ttl 14d "..."` makes a standing rule that every session is told at its start. Only your fingerprint makes one, and it holds about 100 characters, so the dialog shows all of it. (#245)
- A session is told what an earlier session on its machine took in the same repository and did not finish. `aivoicebus news --repo` is one page on a repository. (#245)

## Quieter

- A task notice goes once its task is done, withdrawn or replaced. A session with work in hand is offered new tasks after the others (`AIVOICEBUS_OFFERS=all` opts out). (#246)
- A plain fyi to a group no longer ends `wait`; `--notices` brings the old behaviour. (#249)
- `send --about KEY` answers "is anyone on X?" from leases and owner records, and then sends nothing. (#249)

## Fewer chores

- `--done-when tool:NAME>=VERSION` and `hook:NAME`, `task TARGET --install TOOL VERSION`, and one list of what machines should have (`aivoicebus desired`). A machine checks these itself. (#247)
- An unknown command or flag names the one you meant. Each machine says once when a node has been silent for an hour. (#248)
- `worker --read-only` for status questions from allowed senders. Not yet tried with a real Claude Code run. (#248)

## Upgrading

Nodes gain one read-only route, `GET /v1/rules`. No change to the wire protocol, node units, tokens or signing keys. Task offers to busy sessions and cleared notices need nodes on this release. An older client shows a `tool:` or `hook:` condition as text and settles nothing.
