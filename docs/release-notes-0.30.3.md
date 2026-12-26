# 0.30.3

**Read-only historical inbox pages.** The CLI `inbox --all --limit N` reads the first page, and `--after ID` continues after an exact full message ID in the answering node’s current history order. JSON remains a message array and the continuation is on stderr. MCP `aivoicebus_inbox` accepts the same cursor with `all: true, ack: false`, so later historical pages are reachable. Pagination keeps read messages, amendments, retractions and trust framing. It does not acknowledge messages, watch, or infer a missing cursor. Earlier records can change or arrive late; read again from the first page when needed. Existing unpaged, unread, acknowledgement and watch behavior is preserved. (#253)

On a stable live 164-message history, the first 20-message CLI page used 7,742 estimated rendered tokens instead of 60,571 for a full read (87.2% fewer). Nine pages reproduced the exact historical order and contents; the new MCP continuation matched the next twenty messages. A complete traversal repeats the network read and is not expected to lower total payload, and the estimate is separate from model-provider usage.

No wire protocol, node unit, token, or signing changes are needed.
