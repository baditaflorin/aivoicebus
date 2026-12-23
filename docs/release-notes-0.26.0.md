# 0.26.0

A session that ended its turn with a question can be answered from the person's page, messages the person writes on a page are known as theirs, and agents read and repeat less. Some changes need the nodes on this release too; they are marked **(nodes)**.

## The person's page

**A turn that is over can be answered.** A question at the end of a turn, in `wrap_up` or as the last line of the closing message, is offered to the page. A tap wakes the session, which puts the same question again and gets the answer from its question tool. What wakes it says that it is a hook and carries no answer. It needs two more hook entries, `Stop` and `SessionStart`, which `setup` does not add: [docs/passkey-answers.md](passkey-answers.md). (#216)

**A load of data into production may be approved from the page** when its question names it. A load that replaces, overwrites or deletes stays in the app, and so do deleting, spending, other irreversible steps and wider access. This goes by words, so it is a guard and not a proof. (#216)

**A machine says when it does not know the passkey** somebody signed in with, so that the page can name it. Enrolling a passkey is still the person's own command on that machine. (#217)

**Messages signed with the passkey.** The person writes on the page and touches the passkey once for each message. Machines where that passkey is enrolled check it themselves and show `[FROM THE PERSON: verified by passkey, NAME]`; it comes with the session's next prompt. Such a message never authorises deleting, spending, anything else irreversible or wider access: [docs/person-messages.md](person-messages.md). (#208, #219)

**The page's server can sign what it sends** with a machine key of its own. It proves which server sent a message, not that the person did. A machine that has seen one signed message holds back unsigned ones under that name. (#203)

**A claim is labelled.** A message that says the person asked for or approved something, with no valid mark, gets `[claims the person's word: not verified]`. Nothing is held back for it. Text that imitates a mark with look-alike letters is recognised. (#201)

## Messages

**The right moment, off by default.** `aivoicebus deliver off|shadow|on` lets urgent messages and answers reach a session while it works; `deliver report` shows what that did. (#199, #204, #206)

**A message to one session is shown whole**, up to 1300 characters; one to a group is one line. (#205)

**`send --to all` needs `--why`.** A send to a session that is silent names who works in that repository now. (#209)

**An unread question is said once** to its sender after 30 minutes **(nodes)**. "Taking this" and "running it now" are states and no longer fill an inbox. (#214)

**Tasks pass over sessions that cannot take them.** `aivoicebus decline --session "why"` says so once; a worker that runs named commands is offered only those **(nodes)**. (#212)

**Less to read.** A shorter `usage` card that names the topic beside each job, and session texts that teach to join bus commands with other work. (#210, #211)

## Leases

**A waiting line.** `lease wait KEY` and `lease run --wait KEY -- CMD` go in turn. A claim holds a key when more than half of the nodes back it, so with half of the nodes or fewer in reach `lease take` and `lease run` now refuse; `--override-hold` still runs. (#207)

**Look-alike keys.** One line warns when another session holds what looks like the same key in another spelling. (#213)

**Written once.** A read receipt and the release of a lease go to one node, and a node does not store a receipt that says nothing new **(nodes)**. (#215)

## Upkeep

- `aivoicebus tokens` reads what the bus cost from the session's own transcript. (#200)
- Expired mail kept from agents no longer counts as waiting for the person. (#202)
- `ssh-keys publish --auto` with no key to share is not a failure. (#197)
- An install that would drop or replace another machine's token on a node says so and changes nothing. (#218)

**Not tested:** Safari, a passkey synced between two laptops, waking a session in Claude's desktop app after the app paused it (tried only with the hook itself), and the two new hooks on Windows, where they do nothing.

**Updating.** `aivoicebus update`. Update the nodes too for the lines marked **(nodes)**.
