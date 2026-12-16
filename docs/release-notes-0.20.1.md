# 0.20.1

Machines can publish their SSH public keys as signed, expiring records at session start. Peers can inspect those records and install a key from a previously pinned machine. A machine can also publish a server key already in its `known_hosts`; a peer can inspect and install it. Existing conflicting host keys are never replaced.

Public-key publication reads `~/.ssh/id_ed25519.pub` by default; `AIVOICEBUS_SSH_PUBLIC_KEY` selects another public file or `off` disables it. Server host keys are published explicitly. No private SSH keys are published. See [SSH key exchange](ssh-keys.md).

The full check also waits for a replicated amendment on the node being examined and makes timeout and hook-status tests tolerate the bounded I/O behavior they exercise.
