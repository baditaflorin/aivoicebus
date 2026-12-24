# Releasing and updating

Commands that start with `deploy/` or `scripts/` are files in this repository: run them from the
root of an aivoicebus checkout (`git clone https://github.com/baditaflorin/aivoicebus && cd aivoicebus`),
not from any other directory, where the shell says `no such file or directory`.

## How a machine updates

`aivoicebus update` (ask the user first; `--check` only reports):

1. Fetches `manifest.json` and `manifest.sig` from the mesh nodes when a node URL
   is configured, otherwise from the project's public GitHub release over HTTPS
   (`--from mesh`, `--from github` or `--from dir:<path>` choose one). The GitHub
   source needs no `gh` command and no login, sends no credential, and follows
   redirects only to GitHub's own hosts over https. GitHub only transports the
   files: nothing is trusted until step 2.
2. Verifies the ed25519 signature against the trusted keys: the project's public
   key **compiled into the running binary**, a key a fork built in (see below),
   and any key the user added on purpose with `aivoicebus trust-key add`. No flag
   or environment variable can add a key.
3. Refuses anything that is not strictly newer (`--force` to reinstall or
   downgrade a signed release on purpose).
4. Downloads the binary for this OS/arch and checks its sha256 and size against
   the signed manifest.
5. Stages the verified bytes next to the installed binary and runs it once
   (`version`), so a corrupt, wrong-arch or mislabelled file never gets installed.
6. Replaces the installed binary with an atomic rename, keeping the old one as
   `aivoicebus.prev` (`aivoicebus update --rollback` puts it back).
7. Runs the new binary's `setup`, so the hook, instruction snippet and config come
   from the release.

A node that holds a release announces its number in a response header on every
authenticated call. The session-start hook turns that into one line for the
person, at most once a day whatever the release, on machines that are behind, and
`status` says it too; the line stops by itself once the machine runs that release.
No message on the mesh ever carries a command or URL, and no task is sent for a
release: `fleet update` lists who is behind and sends nothing (its `--apply` sent a
task per machine and release until 0.13.x, and none was read).

Nothing installs by itself unless the person on that machine turned on automatic
update, once, in their own terminal (`aivoicebus update --auto on`, which refuses
in an agent's session and asks for a typed word; `--auto off` stops it from
anywhere). Then a session start that sees a newer release starts
`aivoicebus update --auto run` as a process of its own, at most once a day: the
steps above with nothing forced, from the release the installed binary reports.
If the new binary's setup fails it puts the previous one back and leaves that
release out from then on, as it does for a release the person rolled back with
`update --rollback`. The next session start says once what happened.

## Who can sign for a machine

| Key | Where it comes from | For |
|---|---|---|
| the project's signers | compiled into every official binary (`internal/release/keys.go`), one key per signing machine; any one signature is enough (see [Signers](#signers)) | official releases |
| a fork's key | `AIVOICEBUS_TRUST_KEY=<base64 public key> scripts/build.sh ...` sets it at build time (`-X ...internal/release.extraKey`); the official key stays trusted too | a company or fork that signs its own releases |
| a user-added key | `aivoicebus trust-key add <key>` writes `~/.config/aivoicebus/trusted-keys` (mode 600) | a team running its own mesh with its own signed releases and node lists |

`trust-key add` prints the key's fingerprint (`SHA256:...`, the shape `ssh-keygen -l` prints) and
asks you to type it, or takes it with `--fingerprint` so a script can check it against a value you got
another way. **A trusted key can sign anything this machine will install and run**, so add one only for
a mesh you run, and check the fingerprint with whoever made the key by a route other than the one the
key came from. The file is read only if it is a regular file only you can read and write: a file
others can write would let them redirect updates, so a looser one is ignored (and `trust-key list`
says so). `trust-key list` shows every trusted key and where it came from; built-in keys cannot be
removed, and `trust-key rm <fingerprint>` removes one you added.

## What CI checks

The project uses no hosted CI. `.woodpecker.yml` runs `scripts/check.sh` in the pinned image on a
self-hosted Woodpecker for every pull request and push to `main`, and the same command runs by hand
on any build host. That script is the single entry point: gofmt, vet, race tests, a stamped build,
the golden smoke transcript, the mesh lab, `scripts/lint.sh` (shellcheck at warning level over
`deploy/` and `scripts/`, `systemd-analyze verify` on a copy of the unit, and every hardening
directive in `deploy/aivoicebus.service` pinned to its value; change one on purpose and change
`scripts/lint.sh` in the same commit).

Run it yourself with `scripts/check.sh` on a build host (add `AIVOICEBUS_SKIP_LAB=1` to leave out
the lab's few minutes). Without shellcheck installed it prints `lint skipped (no shellcheck)` and
carries on; CI sets `AIVOICEBUS_REQUIRE_LINT=1`, so there a missing tool fails the run. Commits are
never marked `[skip ci]`. To move the image, replace the digest in `scripts/build-image` (`.woodpecker.yml` names the
same digest, and `scripts/reproduce.sh` reads the file) with the one
`docker inspect --format '{{index .RepoDigests 0}}' golang:1.25` prints after a pull.

## The mixed-version gate

A rollout goes one node at a time, so for a while the new release replicates with the old ones.
`scripts/compat.sh` proves that works before any node is touched: it builds the current tree and
runs it in a loopback mesh next to one node per older release, using the real signed
`aivoicebus-linux-amd64` from each release dir. Every release is checked first with this tree's
`aivoicebus release verify` (signature against the compiled-in key, every hash), and nothing runs
if one fails. The token is a throwaway, and no live node is contacted.

    scripts/compat.sh --dir dist --old 0.1.0 --old 0.2.0   # or no --old: every dist/release-X

It checks: replication both ways with equal version vectors and nothing quarantined; messages
with kind, prio, ttl and reach from each version's own CLI; acks and their receipts; retractions
written through `/v1/retract` and through each old node's `/v1/ack` with the carrier id (a release
that predates retraction keeps delivering them, which is the documented degradation);
byte-identical exports from every node; a record that the current rules reject, stored on an old
node (it is quarantined on every node that checks, and the vectors stay equal); a restart of the
new node; and each old node upgraded in place, rolled back, then upgraded again, with nothing lost.
The script prints PASS/FAIL for each check plus a table, and exits non-zero on any FAIL. What each
release should do comes from `feature_since` in the script. When a release adds a behaviour that
older nodes do not have, add a line there.

**Run it before every node rollout**, on the build host (Linux only; for example inside
`golang:1.25` like the lab, with `python3` and `curl`), never on a laptop. It takes about a
minute. A missing `dist/release-X` is downloaded with `gh release download` when `gh` is
installed. A build host without network access to GitHub cannot download
releases: copy the signed release dirs to it and pass `--dir`. It is not part of
`scripts/check.sh`, because that runs without the release dirs.

Run it on the release's own linux binary, so the record is about what will be signed:
`scripts/compat.sh --new dist/release/aivoicebus-linux-amd64 --record dist/release/compat-pass.txt`
(paths are relative to where you run it). On a full pass of a clean tree it writes the record: the
commit, the tree hash, the sha256 of that binary, the checks and scenarios counted, and the old
releases it ran against; it deletes any older record first. On a build host that got the tree
without `.git`, pass `COMPAT_COMMIT=<sha> COMPAT_TREE=<tree hash>` (from `git rev-parse HEAD` and
`git rev-parse 'HEAD^{tree}'` of the clean checkout). `scripts/release.sh sign` and `github` refuse
unless the record in the release dir (or `COMPAT_RECORD=<file>`) matches the commit, tree and linux
binary being signed, covers every release in `scripts/compat-releases.txt` older than this one
(append each release there when it is cut), and has a full run's scenarios and checks. To sign
without it, give a reason: `AIVOICEBUS_SKIP_COMPAT="<at least 10 characters>" scripts/release.sh sign ...`
(`0` or `false` are not reasons). It warns loudly, writes `OVERRIDES` into the release dir, and `github`
puts the waiver at the top of the release notes.

## One command: scripts/ship.sh

    scripts/ship.sh <commit>              # dry run: checks what it can without changing anything, prints the plan
    scripts/ship.sh <commit> --apply      # the release

`<commit>` is the merge commit that bumps `VERSION`. Run it on the machine that signs, which also
needs ssh to the build host and to every node, `gh` logged in, and a token the nodes accept. It
stops at the first step that fails and says which; run the same command again and it goes on from
there, without building, signing, rehearsing or publishing twice.

| Step | What it does |
|---|---|
| preflight | only reads: the commit is merged and bumps `VERSION`, `docs/release-notes-<version>.md` is in it, `scripts/compat-releases.txt` lists the previous release, the build host and every node answer, each node's unit runs and starts the binary the rollout will replace, no other release lock is held (a stale one is passed: publish and rollout replace it), the unit is the one the nodes have; with `--full-install` also that the token here is the shared one and that no node holds a machine token this machine does not keep (the dry run of `install.sh --tokens-only`); every node already serves a release (one that does not would be found at `verify`, with the release public), and docker answers on the build host |
| build | `scripts/release-prepare.sh` of that commit on the build host: two byte-identical builds (`reproduce.sh`) and the mixed-version gate with lease retention off and on; the result is copied back and its hashes and records checked |
| compare | the names of `serve`'s flags against the oldest release a node runs: a flag gone, or taking another kind of value, stops the run until you pass `--full-install`; so does a new one (the units may need it), unless you name it with `--allow-new-flag NAME` |
| sign | `release.sh sign`; a release already published is not signed again |
| rehearse | `e2e-update.sh` on this machine, with the previous release as the older client and the real signature: an older client that does not trust the signing key fails here, before anything is published |
| github | `release.sh github`, with the commit's release notes (`--notes FILE` for others) |
| publish | `deploy/publish-release.sh --apply` |
| rollout | `deploy/rollout.sh --apply`: canary, soak, rollback, the release lock; binary-only unless `--full-install` |
| verify | every node runs the release with its peers up and serves its manifest, and `aivoicebus mesh` finds nothing wrong (asked again with growing pauses for up to `AIVOICEBUS_VERIFY_WAIT` seconds, 60; given up at once if this machine has no local port left) |

Config is two git-ignored files: `deploy/release.conf` (`BUILD_HOST=<ssh alias>`, optionally
`CANARY=` and `SOAK=`; copy `deploy/release.conf.example`) and `deploy/nodes.conf`. The build host
needs git, docker, curl and flock. `--canary`, `--soak` and `--skip` are passed to the rollout. A
skipped node is not upgraded and not checked, and then `aivoicebus mesh` does not fail the run;
`publish-release.sh` still wants every node, so `--skip` is for a node that answers but must not be
upgraded. The files of a run are in `~/aivoicebus-release/ship-<version>-<commit>/`.

`--full-install` writes the nodes' units and token files, so it needs the shared token on this
machine; a machine on its own machine token cannot do it. For a release whose only change for a
node is a new `serve` flag that no unit and no `node.env` has to give, `--allow-new-flag NAME`
(once per flag) keeps the rollout binary-only. It does not go with `--full-install`, and it covers
no flag that is gone and no change of `deploy/aivoicebus.service`.

It waives no gate and forces no token: with `AIVOICEBUS_SKIP_COMPAT`, `AIVOICEBUS_FORCE_TOKEN`,
`AIVOICEBUS_DROP_TOKENS` or `AIVOICEBUS_ALLOW_QUARANTINED` set it refuses to start, and such a release is made by hand with the
steps below. So is a release cut before this script was in the tree.

## Unattended releases

A release can be signed and shipped with nobody at a terminal, by an agent's session or a scheduled
job: `scripts/ship.sh <commit> --apply`. That is a supported mode, and it needs one thing: a signing
key on that machine that is **not sealed** with a passphrase (`aivoicebus release keygen
--no-passphrase`, then add its public half as any signer's, below; a sealed key stays sealed, so a
machine changes by getting a new key). `release sign`, `e2e-update.sh` and `release nodes` then run
without asking, each with the warning that names `seal-key`, and `aivoicebus doctor` keeps its
`signing key` warning. With a sealed key `ship.sh` needs a person, who types the passphrase for the
signature and again for each of the rehearsal's four. The key is the one
`AIVOICEBUS_SIGNING_KEY` names, else `~/.config/aivoicebus/release-signing.key`: `ship.sh`,
`release.sh sign` and `e2e-update.sh` all use that one.

What that trades away: every process running as that user can sign a release that every machine
accepts, and an agent talked into it by a message is such a process. So choose it on purpose, for a
machine whose user account you trust that far, keep the file mode 600 on an encrypted disk, keep it
out of backups and synced folders others can read, and if in doubt retire the key (below). Which
machine holds what kind of key is the owner's business and is not written in this repository.

## Cutting a release

The steps `ship.sh` runs, for doing them by hand. The build and the signing keys are on different machines on purpose. Other sessions (people and
agents) merge to `main` while a release is in flight, so every step after the build works from
the release itself, never from what `main` or your checkout says now.

### Build on a build host, sign on any signing machine

1. Bump `VERSION`, merge to `main`. Note the merge commit: it is the release commit.
2. **Build host**, in a checkout of exactly that commit:
   `git worktree add --detach ../rel-X.Y.Z <commit>`, then from it
   `scripts/release.sh build dist/release` (stamped binaries for darwin and linux, arm64 and
   amd64; `scripts/build.sh` refuses nothing, but a dirty tree is stamped `-dirty` and will not
   sign). From a `git archive` of the commit instead of a checkout, set `AIVOICEBUS_COMMIT=<short sha>`.
   Build it a second time and compare the sha256 of every binary (`scripts/reproduce.sh <commit>`
   does both builds): a release is only signed when the two builds are byte-identical.
   Reproduction first downloads and verifies the exact archived `go.mod`/`go.sum` dependencies in
   the pinned image into its own private temporary cache. Both actual builds run with no network,
   read-only source and cache, and module proxy/sumdb disabled; no shared host cache is used.
   A preparation failure stops before building and reports the archived commit to inspect.
   Copy `dist/release` to a signing machine: any machine `aivoicebus who --has release-key` lists
   (see [Signers](#signers)). To have an agent there prepare it, `aivoicebus task --needs
   release-key,repo:baditaflorin/aivoicebus "..."` picks a live session on one of them; with a
   sealed key the signing itself needs the person, who types the passphrase (see
   [Unattended releases](#unattended-releases) for a key that is not sealed).
3. **Signing machine:** `scripts/release.sh sign dist/release` packs, signs, verifies and writes
   `SHA256SUMS`. With a sealed key, run it in a terminal: `release pack` asks for the passphrase once,
   on `/dev/tty` (so it works with output piped or redirected, and fails with "needs a person at a
   terminal" where there is none: cron, CI, an agent's tool call). It takes the release number and the commit **from the binaries**: it runs the one
   built for this machine (`aivoicebus version`) and checks every other binary carries the same
   release and commit. It never reads the checkout's `VERSION` for the manifest (it only notes a
   difference), and it refuses a dirty or unknown commit, binaries built apart, a commit your
   checkout does not have (`git fetch origin` first), and a `VERSION` at that commit that says
   something else. `scripts/release.sh stamp dist/release` prints what it read.
   It also wants the mixed-version gate's pass record for that commit and binary (see above: run
   `compat.sh --new ... --record ...` on the build host after step 2, and copy the record with the release).
   **Rehearse it** before publishing anything:
   `scripts/e2e-update.sh dist/release <an older aivoicebus binary>`. It signs a
   copy with the real key (four signatures, so a sealed key asks for its passphrase four times), serves it from a local node, updates the older client
   over the mesh path in a scratch HOME, and then tries seven attacks (tampered
   binary or manifest, rogue key, downgrade replay, wrong-OS binary, version
   mislabel, bad token), each of which must leave the installed binary untouched.
   To run nothing on a laptop, run the same checks on the build host with a throwaway key that only two
   test builds trust: `scripts/rehearse-update.sh <commit> v<older release>`. That leaves out the real
   signature, which `aivoicebus release verify --dir dist/release` checks on the signed files.
4. GitHub: `NOTES=notes.md scripts/release.sh github dist/release`. It creates `v<release>` with
   `--target <the full sha of the commit stamped in the binaries>`, and refuses a manifest whose
   release or commit is not the binaries'. Never `gh release create --target main` by hand: `main`
   may already hold the next release's commits (and gh wants the full 40-character sha).
5. Run the mixed-version gate on the build host against the releases the nodes run now (see
   above), before any node is touched.
6. Nodes. Run the deploy scripts from the release commit too (the worktree of step 2, or a new
   `git worktree add --detach`), not from `main`, whose scripts may have changed since.
   One session at a time: `deploy/rollout.sh` and `deploy/publish-release.sh` take the **release
   lock** (`/etc/aivoicebus/release.lock` on the first node of `deploy/nodes.conf`) with `--apply`
   and refuse to start while another session holds it, or while that node is unreachable.
   `deploy/release-lock.sh status` says who holds it, since when and for what. A running rollout
   renews the lock every minute; a lock not renewed for two hours (`AIVOICEBUS_LOCK_STALE`, at
   least 60 seconds) is stale and the next run replaces it. A run killed with -9 leaves its lock
   until then (or until `deploy/release-lock.sh release <holder> --force`, once you know that run
   is dead). `--force-lock` takes a held lock over on purpose, and goes on without any lock (with
   a warning) when the lock node cannot keep one. `install.sh`, `rotate-token.sh` and
   `machine-token.sh` do not take the lock: they are short, and a token change (a leak response)
   must stay possible while a rollout is running.
   Canary first: `deploy/rollout.sh dist/release` shows the plan,
   `deploy/rollout.sh dist/release --apply` does it. It first verifies the release (signature
   and every file's hash) with your `aivoicebus release verify`, then installs the released
   Linux binary on the canary, checks the node reports the new release, every peer link is up
   and it holds no more quarantined records than it did before the install (a placeholder is
   permanent, so only an increase stops a rollout), soaks for 30 seconds (`--soak` takes a whole number of
   seconds, at least 1; a crash loop shows /healthz green only part of the time, so it also checks
   the service did not restart), then does the other nodes the same way. A canary already on the
   release (an interrupted rollout run again) is soaked all the same before the next node, and if
   that soak fails it is put back on `aivoicebus.prev` (or, with no different previous binary, the
   rollout says loudly that it is still on the bad release). Beside it runs `deploy/watch.sh`,
   which reads every node's `/v1/health` with the observer token every few seconds and stops the
   rollout when a node on the new release holds more quarantined records than when the watch began
   or a node that accepted the observer token stops accepting it; a watcher that dies stops the
   rollout too. A node that fails any check is
   rolled back to `/usr/local/bin/aivoicebus.prev` and the rollout stops, so the nodes after it are
   never touched. Its unit goes back too only when this run wrote it: a canary that was already on
   the release, and a binary-only upgrade, get the binary back and keep their unit.

   **Binary-only.** A full install rewrites each node's unit, `node.env` and token file from this
   machine, and refuses on a machine whose own token is a machine token (that would hand the node's
   shared token the wrong value). `deploy/rollout.sh dist/release --apply --binary-only` (or
   `install.sh --apply --binary-only [NODE]`) puts the binary in place and restarts the unit, and
   writes nothing else: the same canary, soak and rollback, and no token needed beyond the one the
   checks use. Use it for a release that changes neither `deploy/aivoicebus.service` nor `serve`'s
   flags. It is not a way to change settings (`AIVOICEBUS_NODE_*` are refused with it).

   **A node run its own way** (another unit name or binary path, health served on another address)
   says so at the end of its line in `deploy/nodes.conf`, any of:
   `name:alias:ip unit=NAME bin=/PATH health=IPv4:PORT`. Such a node is only ever upgraded
   binary-only, also by a full rollout, and only if its unit starts that binary; no script writes its
   unit, settings or tokens (what that means for token changes: operations.md, "Tokens"). A node list with such a line is read by `aivoicebus release nodes` only in releases after 0.25.0.

   By hand it is
   `AIVOICEBUS_BIN=dist/release/aivoicebus-linux-amd64 deploy/install.sh --apply build`, then
   check `aivoicebus mesh`; to roll one back by hand:
   `ssh <node> 'install -m 755 /usr/local/bin/aivoicebus.prev /usr/local/bin/aivoicebus &&
   systemctl restart aivoicebus'` (`install`, not `cp`: a running binary cannot be written
   over). Then `deploy/publish-release.sh dist/release --apply` (dry run without
   `--apply`) puts the release on the nodes; it exits 3 and names any node it could not reach.
6. Check from any machine: `aivoicebus update --check`. Remove the worktree. Nothing
   needs sending to the machines: each one's session start tells its person once a
   day while it is behind, and the ones with `update --auto on` install it by themselves
   (`aivoicebus fleet` shows who runs what).

## Signers

Every official binary carries a list of trusted public keys in `internal/release/keys.go`, one per
machine that may sign a release, each with the machine that holds its private half and the release that
first carried it. A release has one signature (`manifest.sig`, a bare ed25519 signature: the format every
release since 0.1.0 uses), and a client accepts it when **any one** of its built-in keys verifies it. So
any signing machine can sign a release on its own, and losing or retiring one machine does not stop
releases. The private keys never leave their machines, never go in the repo, on a node or in a message.

Since any one key is enough, keep each one **sealed with a passphrase** (see
[The key file](#the-key-file-sealed-with-a-passphrase)) unless that machine is meant to release on
its own ([Unattended releases](#unattended-releases)): a file any process running as you can read
is then all it takes to sign a release every machine installs.

`aivoicebus trust-key list` shows the signers this binary trusts, `aivoicebus release verify --dir DIR`
says which one signed a release, and `aivoicebus who --has release-key` lists the machines that hold a
key the current binaries trust (the `release-key` fact, from the public half kept beside the private
key; `signing-key` only says a key file exists, trusted or not).

| Machine | Fingerprint | Since |
|---|---|---|
| pentests-macbook-air-m1-mba | `SHA256:bA42de4EOjIOfqrjW6Gt8vvtn/L2iRY/EVPmuW0CCfE` | 0.1.0 (signed 0.1.0 to 0.15.0, 0.16.0) |
| florins-macbook-air-m4-mba | `SHA256:2H9Bvhbtz2mFmYYWdx5WH2+wHxk0HHo655c4GFmM1IQ` | 0.15.0 (signed 0.15.1, 0.15.2) |
| imac-m1-imac | `SHA256:x27TB6u9pldlCT5MwMcRLKmAsJqjLvhqdgEipEV39t4` | 0.15.0 |
| mac14-m1pro-mbp | `SHA256:2toi2aGfL814SEyj8JCeCNDDXjtCCH1fp1A21N9yxCA` | 0.15.0 |

**The one rule:** a key may sign release X only if a release older than X already carried it, because
a machine accepts only keys its own binary carries. `release pack` (so `scripts/release.sh sign`)
refuses to sign X with a built-in key whose Since is X or later. A machine still on a release older than a
key's Since cannot install a release signed by that key: while such machines exist (`aivoicebus fleet`),
sign with a key they carry (the first key is carried by every release).

### Making a machine a signer

On the machine, in its own terminal (never in an agent's session, never by copying a key from another machine):

    aivoicebus release keygen      # asks for a new passphrase, twice; writes ~/.config/aivoicebus/release-signing.key
                                   # (sealed with it, mode 600, never overwritten) and release-signing.pub;
                                   # prints only the public key and its fingerprint

On a machine that already has a key (made before `release-signing.pub` existed), `aivoicebus release
pubkey` derives the public half, writes `release-signing.pub` and prints the public key, its
fingerprint and whether this binary already trusts it; the private key is read (a sealed one asks for
its passphrase), never printed. That `.pub` file is what makes the machine say `release-key`.

### The key file: sealed with a passphrase

`release keygen` encrypts the key with a passphrase of at least 10 characters that it asks for twice
on the terminal (`/dev/tty`; never the environment, a flag or a pipe), the way `approver init` does:
PBKDF2-SHA256 with 600000 rounds, then AES-256-GCM, stored as one line of JSON whose only readable
field is the public key. Every command that signs asks for it the same way, once per signature:

| command | asks when |
|---|---|
| `aivoicebus release pack` (so `scripts/release.sh sign`) | before it signs the manifest |
| `aivoicebus release nodes` | before it signs the node list |
| `aivoicebus release pubkey` | before it derives the public half |
| `scripts/e2e-update.sh` | four times, once per `release pack` it runs with the real key |

Without a terminal they refuse and sign nothing. A wrong passphrase is `wrong passphrase`, and nothing
recovers a forgotten one: retire that key (below) and make a new one. The passphrase protects the
file from whatever can read it (an agent's session talked into it, a worker's run, a backup); it
does not protect against software that watches you type.

**A key made by an older release** is plain base64. It still signs, each time with a warning that names
the fix, and `aivoicebus doctor` has a `signing key` warning for it. Seal it where it is, in your own
terminal on that machine:

    aivoicebus release seal-key            # or --key PATH; asks for a new passphrase, twice

It writes the sealed key beside the file, reads it back, checks it opens to the same key, and only then
replaces the file; no plain copy or backup is kept, and the public key and fingerprint do not change, so
nothing in `keys.go` does. What it cannot reach: a copy made while the file was plain (Time Machine, a
synced folder, another disk). If such a copy may exist where others can read it, treat the key as
leaked and retire it.

`aivoicebus release keygen --no-passphrase` writes the plain format on purpose and says so. It is for
a signer that releases unattended ([above](#unattended-releases)), official or a fork's, and for
tests (`scripts/lab.sh`, the rogue key of `scripts/e2e-update.sh`).

Then, to add it:

1. Send the public key to the maintainer, and the fingerprint by a second route (a different chat, or
   read it out); the maintainer checks they match. A public key is not secret, but a swapped one would
   give someone else the power to sign.
2. A pull request adds one line to `builtinKeys` in `internal/release/keys.go`: the key, the machine's
   name as `Label`, and the next release as `Since`. `TestBuiltinKeysAreWholeAndDistinct` checks the key
   is whole, not listed twice, one per machine, and that Since is a release number no later than the next one.
3. That release is signed by a signer that is already trusted (the rule above). Once it is out, the new
   machine can sign every release after it, and `who --has release-key` lists it.
4. Add the machine and fingerprint to the table above in the same pull request.

### Retiring or revoking a signer

Remove its line from `builtinKeys` (and the table) in a release signed by **another** key, and delete
the key file on that machine (`rm ~/.config/aivoicebus/release-signing.key release-signing.pub`).
Machines keep trusting the old key until they install that release, so:

- **Retired machine (sold, wiped, replaced):** remove it in the next release; nothing is urgent.
- **Lost key:** nothing already installed breaks, and any other signer signs the next release. Remove
  the lost key in it. Only when *every* signer is lost does recovery need a new key pair and a fresh
  client bundle installed by hand on each machine; that is why there are several.
- **Leaked key:** whoever holds it can sign a release every machine will accept, until they run a
  release that no longer lists it. Cut a release that removes it at once, signed by another key, have
  every machine `aivoicebus update`, and check `aivoicebus fleet` until no machine runs an older release.
  Say so on the bus and in the release notes.

### Later: several signatures on one release

Today one valid signature is enough. Requiring two of N (so one stolen laptop cannot ship a release)
would add a second signature file next to `manifest.sig`, which 0.16.0 and older clients ignore, and a
binary that insists on it; old clients would still accept a single signature until they update. It is
not done yet: it makes every release need two machines awake, which is the problem this list solves.

## What is and is not protected

- A compromised node or the shared token cannot make a machine install a binary:
  without the private key the signature does not verify, and a swapped binary
  fails the signed hash.
- A node can withhold updates, or replay an old signed release; the latter does
  nothing, because only a strictly newer version installs.
- A node can announce a version that does not exist; the effect is one line for
  the user, and `update` verifies before doing anything.
- Anyone with one signer's key can ship anything. The signers are the trust anchor: see
  [Signers](#signers) for adding, retiring and revoking one.
