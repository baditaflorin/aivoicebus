# 0.24.0

A question an agent asks can be answered from a web page, on any computer, and the answer is checked on the machine that asked.

**`aivoicebus question-hook`.** A hook for Claude Code that offers the agent's question to the person's page and gives the answer back to the question tool. It is not installed by `setup`: [docs/passkey-answers.md](passkey-answers.md) has the entry for `settings.json`. Without a sign-in or a hold, and whenever the page or the mesh cannot be reached, the app asks as before. (#190)

**Signed by a passkey.** The person signs in once with a passkey, for at most 20 minutes, and answers without signing each one. Every machine checks the signature itself against the keys the person enrolled there (`aivoicebus person passkey`), so the page's server cannot make up an answer. One touch can also keep questions for the page for 1 to 8 hours; keeping them answers nothing. `aivoicebus person questions take` gives them back to the app at the computer. (#190)

**What such an answer may decide.** It may approve a merge or a deploy that its question names. Questions about deleting data, spending money, other irreversible steps or wider access stay in the app. That goes by words, so it is a guard and not a proof. Whoever takes over the page during a sign-in can answer as the person until it ends. (#190)

**`answers`, a Go package.** The relay a page's server uses to carry questions and signed answers. It holds no key that could answer. It needs a machine token of its own on the mesh. (#190)

**Not tested:** Safari, agents other than Claude Code, a hold of the full 8 hours, and a computer that sleeps during one.

**Updating.** `aivoicebus update`. The nodes need nothing from this release.
