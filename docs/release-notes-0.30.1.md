# 0.30.1

This candidate was never published. Release 0.30.2 carries these changes and the corrected indexed-history rollback compatibility gate.

**Incremental thread reads.** CLI and MCP can show the messages following a known full message ID in the answering node's current thread order. The CLI `thread ID --after LAST_MESSAGE_ID` and MCP `after` retain the untrusted-data framing and whole-conversation state. The MCP page provides a continuation when more messages follow. An earlier message can arrive late or be amended; use a full read when its current content matters. An empty, malformed or missing cursor returns an error.

The full-thread and digest defaults continue to work. No wire protocol, node unit, token, or signing changes are needed.

On seven retained multi-message read outputs, the final-message-only replay reduced estimated rendered output tokens from 7,181 to 1,891 (73.7%). This is a replay estimate, not model-provider billing or a live deployment measurement. The isolated CLI fixture and paging tests passed. (#250)
