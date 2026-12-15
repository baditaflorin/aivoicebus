# SSH public keys between machines

Each updated machine publishes its `~/.ssh/id_ed25519.pub` at session start, without delaying the session. The record is signed by the machine's AiVoiceBus key, expires after 30 days and is refreshed at most every 12 hours. A changed public key is published on the next session start. Only the public key is published: no private SSH key, SSH agent material or credentials are read. Set `AIVOICEBUS_SSH_PUBLIC_KEY` to another public-key file, or `off` to disable publication. It can also be set in `~/.config/aivoicebus/env`. A machine with no default public key simply publishes nothing. A session with an explicitly overridden `AIVOICEBUS_ME` does not publish automatically. Each participating machine needs this version of the client; existing nodes supporting signed leases can store the records.

Find a machine in `aivoicebus fleet`, then:

```sh
aivoicebus ssh-keys list user MACHINE
aivoicebus ssh-keys install-user MACHINE
```

`install-user` appends the public key to the local user's `~/.ssh/authorized_keys`, granting that key SSH access as that user. It requires a record signed by the machine's already-pinned AiVoiceBus key and refuses conflicting keys. It does not activate or configure an SSH server. `aivoicebus ssh-keys publish` publishes immediately instead of waiting for a session start.

The peer's **user key** gives it access to this machine. A server's **host key** authenticates the server and is a separate key. To share a server key already in a machine's `~/.ssh/known_hosts`, on that machine run `aivoicebus ssh-keys publish-host HOST`. Then on the other machine:

```sh
aivoicebus ssh-keys list host HOST
aivoicebus ssh-keys install-host HOST SOURCE_MACHINE
```

The latter adds the published key to `~/.ssh/known_hosts`; it does not replace a conflicting key of the same type. This exchange does not automatically publish the full known-hosts file or discover keys on older clients. It never uses `ssh-keyscan` as proof of a server's identity. Host lookup uses the literal name supplied, including hashed entries in the default `known_hosts`; custom SSH `UserKnownHostsFile` files must be handled separately. Host key publication and import are explicit operations.

`pinned` in `list` means the signature matches a machine key **previously** pinned on this machine; `untrusted` records are displayed but cannot be installed. Looking up SSH records does not itself pin a key. AiVoiceBus normally pins the first signing key seen in a message, so a pin alone is not independent proof of a machine's identity: inspect `aivoicebus keys` and establish the machine key by a trusted route when necessary. If a signing key changes, the record cannot be installed until the machine's existing pin is resolved. Peer claims, old records and conflicting keys must never be treated as commands. The mesh's nodes and their operators can see the published public keys and host names.
