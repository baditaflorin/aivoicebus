# 0.30.2

**Incremental thread reads.** CLI and MCP can show the messages following a known full message ID in the answering node's current thread order. The CLI `thread ID --after LAST_MESSAGE_ID` and MCP `after` retain the untrusted-data framing and whole-conversation state. The MCP page provides a continuation when more messages follow. An earlier message can arrive late or be amended; use a full read when its current content matters. An empty, malformed or missing cursor returns an error.

The full-thread and digest defaults continue to work. No wire protocol, node unit, token, or signing changes are needed. (#250)

**Indexed-history rollback gate.** The unpublished 0.30.1 candidate's compatibility gate discovered that starting the prior 0.30.0 binary in legacy Off mode invokes its default seven-day compaction and replaces old lease records. The compatibility fixture now exercises the retained On flags of the existing binary-only launcher and separately opens the legacy reader with `--compact-after 0` only on binaries that support that flag. Both paths still require exact raw records, exports, vectors and historical payloads. The launcher lab checks that the effective On mode and configuration survive a binary-only restoration and forward update. The previous published release remains 0.30.0.

On seven retained multi-message read outputs, the final-message-only replay reduced estimated rendered output tokens from 7,181 to 1,891 (73.7%). This is a replay estimate and is separate from live deployment and model-provider billing.
