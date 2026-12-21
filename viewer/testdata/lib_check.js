// Table checks for ui/lib.js (the address grammar and the identity reading). Run by TestLibJS in
// ../ui_test.go with `node testdata/lib_check.js`; prints "ok N" or throws.
"use strict";
const assert = require("node:assert/strict");
const lib = require("../ui/lib.js");

let n = 0;
function eq(got, want, what) {
  n++;
  assert.deepEqual(got, want, what);
}
const none = { session: "", thread: "", hidden: false, view: "", window: "" };

// parse: the grammar, then everything outside it.
const parse = [
  ["", none],
  ["#", none],
  ["#thread/a1b2c3d4e5", { ...none, thread: "a1b2c3d4e5" }],
  ["thread/a1b2c3d4e5", { ...none, thread: "a1b2c3d4e5" }],
  ["#session/host%2Fclaude.3b89", { ...none, session: "host/claude.3b89" }],
  ["#session/host%2fclaude.3b89", { ...none, session: "host/claude.3b89" }],
  ["#session/host%2Fclaude.3b89/thread/a1b2c3d4e5", { ...none, session: "host/claude.3b89", thread: "a1b2c3d4e5" }],
  ["#thread/a1b2c3d4e5/session/host%2Fclaude.3b89", { ...none, session: "host/claude.3b89", thread: "a1b2c3d4e5" }],
  ["#?hidden=1", { ...none, hidden: true }],
  ["#thread/abc123?hidden=1", { ...none, thread: "abc123", hidden: true }],
  ["#session/x%2Fy.z?hidden=1&junk=2", { ...none, session: "x/y.z", hidden: true }],
  ["#thread/abc123?hidden=0", { ...none, thread: "abc123" }],
  ["#thread/abc123?hidden=11", { ...none, thread: "abc123" }],
  ["#session/laptop-a%2Fclaude.a1b2", { ...none, session: "laptop-a/claude.a1b2" }],
  ["#session/imac", { ...none, session: "imac" }],
  ["#session/%C3%A9t%C3%A9%2Fclaude.1", { ...none, session: "été/claude.1" }],
  // hostile and malformed
  ["#thread/<script>alert(1)</script>", none],
  ["#thread/%3Cscript%3Ealert(1)%3C%2Fscript%3E", none],
  ["#session/%3Cimg%20src%3Dx%20onerror%3Dalert(1)%3E", none],
  ["#session/<script>/thread/abc123", { ...none, thread: "abc123" }],
  ["#thread/abc123%00", none],
  ["#thread/abc%20123", none],
  ["#thread/../../etc/passwd", none],
  ["#thread/%2e%2e%2f%2e%2e", none],
  ["#thread/%E0%A4%A", none], // malformed percent-encoding
  ["#thread/%25252e", none],
  ["#session/host%252Fclaude", none], // double-encoded
  ["#session/a%2Fb%2Fc", none], // two slashes
  ["#session/%2Fclaude", none],
  ["#session/host%2F", none],
  ["#session/javascript:alert(1)//x", none],
  ["#session/a%0Ab", none],
  ["#session/a%E2%80%AEb", none], // bidi override
  ["#thread/" + "a".repeat(65), none],
  ["#thread/" + "a".repeat(64), { ...none, thread: "a".repeat(64) }],
  ["#session/" + "a".repeat(201), none],
  ["#session/" + "a".repeat(200), { ...none, session: "a".repeat(200) }],
  ["#frob/1/thread/abc123", none], // an unknown segment ends what is understood
  ["#thread/abc123/frob/1", { ...none, thread: "abc123" }],
  ["#thread/abc123/thread/other", { ...none, thread: "abc123" }], // first wins
  ["#thread", none],
  ["#thread/", none],
  ["#/thread/abc123", { ...none, thread: "abc123" }],
  ["#" + "x".repeat(10 * 1024), none],
  ["#thread/abc123?" + "q".repeat(10 * 1024), none],
  ["#thread/" + "%41".repeat(3000), none],
  ["#thread/abc123?hidden=1" + "&a=b".repeat(300), { ...none, thread: "abc123", hidden: true }],
  // the traffic page: a whitelisted view and window, nothing else
  ["#view/traffic", { ...none, view: "traffic" }],
  ["#view/traffic/window/1h", { ...none, view: "traffic", window: "1h" }],
  ["#view/traffic/window/7d?hidden=1", { ...none, view: "traffic", window: "7d", hidden: true }],
  ["#window/24h/view/traffic", { ...none, view: "traffic", window: "24h" }],
  ["#session/h%2Fclaude.1/view/traffic", { ...none, session: "h/claude.1", view: "traffic" }],
  ["#view/traffic/window/7d/window/1h", { ...none, view: "traffic", window: "7d" }], // first wins
  ["#view/board", none],
  ["#view/<script>", none],
  ["#view/traffic%00", none],
  ["#view/TRAFFIC", none],
  ["#view/traffic/window/30d", { ...none, view: "traffic" }],
  ["#view/traffic/window/", { ...none, view: "traffic" }],
  ["#view/traffic/window/1h%00", { ...none, view: "traffic" }],
  ["#view/traffic/window/%3Cscript%3E", { ...none, view: "traffic" }],
  ["#view/traffic/frob/1/window/7d", { ...none, view: "traffic" }], // an unknown segment ends what is understood
  ["#view", none],
  // the needs page: its own whitelisted view, no window
  ["#view/needs", { ...none, view: "needs" }],
  ["#view/needs?hidden=1", { ...none, view: "needs", hidden: true }],
  ["#session/h%2Fclaude.1/view/needs", { ...none, session: "h/claude.1", view: "needs" }],
  ["#view/needs/view/traffic", { ...none, view: "needs" }], // first wins
  ["#view/traffic/view/needs", { ...none, view: "traffic" }],
  ["#view/NEEDS", none],
  ["#view/needs%00", none],
  ["#view/needs%2Fwindow%2F7d", none],
  ["#view/<script>needs", none],
  [null, none],
  [undefined, none],
  [42, none],
  [{}, none],
];
for (const [raw, want] of parse) eq(lib.parseHash(raw), want, "parse " + String(raw).slice(0, 60));

// format: canonical, and only what the parser takes.
const fmt = [
  [none, ""],
  [{}, ""],
  [{ hidden: true }, "#?hidden=1"],
  [{ thread: "a1b2c3d4e5" }, "#thread/a1b2c3d4e5"],
  [{ session: "host/claude.3b89" }, "#session/host%2Fclaude.3b89"],
  [{ session: "host/claude.3b89", thread: "a1b2c3d4e5", hidden: true }, "#session/host%2Fclaude.3b89/thread/a1b2c3d4e5?hidden=1"],
  [{ session: "<script>", thread: "x y" }, ""],
  [{ session: "<script>", thread: "abc123" }, "#thread/abc123"],
  [{ session: "a/b/c" }, ""],
  [{ thread: "a".repeat(65) }, ""],
  [{ session: "a".repeat(201) }, ""],
  [{ session: 5, thread: {}, hidden: 1 }, "#?hidden=1"],
  [{ session: "été/claude.1" }, "#session/%C3%A9t%C3%A9%2Fclaude.1"],
  [{ view: "traffic" }, "#view/traffic"],
  [{ view: "traffic", window: "1h" }, "#view/traffic/window/1h"],
  [{ view: "traffic", window: "7d", hidden: true }, "#view/traffic/window/7d?hidden=1"],
  [{ view: "traffic", window: "30d" }, "#view/traffic"],
  [{ window: "7d" }, ""], // a window means nothing outside the traffic page
  [{ view: "board", window: "7d" }, ""],
  [{ view: "<script>" }, ""],
  [{ session: "h/claude.1", thread: "abc123", view: "traffic", window: "24h" }, "#session/h%2Fclaude.1/thread/abc123/view/traffic/window/24h"],
  [{ view: "needs" }, "#view/needs"],
  [{ view: "needs", window: "7d" }, "#view/needs"], // a window means nothing on the needs page
  [{ view: "needs", hidden: true }, "#view/needs?hidden=1"],
  [{ view: "Needs" }, ""],
];
for (const [s, want] of fmt) eq(lib.formatHash(s), want, "format " + JSON.stringify(s).slice(0, 60));

// round trip: format(parse(h)) is a fixed point, and parse(format(s)) gives s back for every valid s.
for (const [raw] of parse) {
  const once = lib.formatHash(lib.parseHash(raw));
  eq(lib.formatHash(lib.parseHash(once)), once, "fixed point " + String(raw).slice(0, 40));
  eq(/[<>"'`\s]/.test(once), false, "no markup characters in " + once);
}
for (const s of [none, { ...none, thread: "abc123" }, { ...none, session: "h/claude.1", thread: "abc123", hidden: true }, { ...none, hidden: true }, { ...none, view: "traffic" }, { ...none, view: "traffic", window: "7d", hidden: true }, { ...none, view: "needs" }, { ...none, view: "needs", hidden: true }]) {
  eq(lib.parseHash(lib.formatHash(s)), s, "round trip " + JSON.stringify(s));
}

// refs
eq(lib.formatRef("thread", "a1b2c3d4e5"), "thr:a1b2c3d4", "thread ref");
eq(lib.formatRef("thread", "abc123"), "thr:abc123", "short thread id");
eq(lib.formatRef("session", "host/claude.3b89"), "ses:host/claude.3b89", "session ref");
eq(lib.formatRef("thread", "<b>"), "", "bad thread ref");
eq(lib.formatRef("session", "a b"), "", "bad session ref");
eq(lib.formatRef("other", "abc123"), "", "bad kind");
eq(lib.parseRef(" thr:a1b2c3 "), { kind: "thread", value: "a1b2c3" }, "parse thr");
eq(lib.parseRef("ses:host/claude.3b89"), { kind: "session", value: "host/claude.3b89" }, "parse ses");
for (const bad of ["thr:abc", "thr:", "thr:<script>", "ses:", "ses:<b>", "msg:ab12cd", "", "thr:" + "a".repeat(10 * 1024), null, 7]) eq(lib.parseRef(bad), null, "bad ref " + String(bad).slice(0, 20));

// identity: product, colour tone, short id, host; never guessed, never trusted blindly.
const id = [
  ["host/claude.3b89", undefined, { host: "host", product: "claude", tone: "claude", letter: "C", short: "3b89" }],
  ["build-1/codex.q1w2", undefined, { host: "build-1", product: "codex", tone: "codex", letter: "C", short: "q1w2" }],
  ["imac/gemini.z7y6", undefined, { host: "imac", product: "gemini", tone: "gemini", letter: "G", short: "z7y6" }],
  ["imac/grok.1234", undefined, { host: "imac", product: "grok", tone: "other", letter: "G", short: "1234" }],
  ["imac/cursor-agent.1", undefined, { host: "imac", product: "cursor-agent", tone: "other", letter: "C", short: "1" }],
  ["imac/mystery.1", undefined, { host: "imac", product: "mystery", tone: "other", letter: "M", short: "1" }],
  ["imac/claude", undefined, { host: "imac", product: "claude", tone: "claude", letter: "C", short: "" }],
  ["imac", undefined, { host: "", product: "", tone: "unknown", letter: "?", short: "imac" }],
  ["host/claude.3b89", "codex", { host: "host", product: "codex", tone: "codex", letter: "C", short: "3b89" }],
  ["host/claude.3b89", "<script>", { host: "host", product: "", tone: "unknown", letter: "?", short: "3b89" }],
  ["host/CLAUDE.1", undefined, { host: "host", product: "claude", tone: "claude", letter: "C", short: "1" }],
  ["host/constructor.1", undefined, { host: "host", product: "constructor", tone: "other", letter: "C", short: "1" }],
  ["host/__proto__.1", undefined, { host: "host", product: "", tone: "unknown", letter: "?", short: "1" }],
  ["host/" + "x".repeat(40) + ".1", undefined, { host: "host", product: "", tone: "unknown", letter: "?", short: "1" }],
  ["host/claude." + "z".repeat(40), undefined, { host: "host", product: "claude", tone: "claude", letter: "C", short: "z".repeat(16) }],
  [null, undefined, { host: "", product: "", tone: "unknown", letter: "?", short: "" }],
];
for (const [me, tool, want] of id) eq(lib.identityParts(me, tool), want, "identity " + me + " " + tool);

// ---- the traffic page ----
const fs = require("node:fs");
const path = require("node:path");

const ev = (over) => ({ id: "x", thread: "x", at: "2026-10-16T11:00:00Z", from: "a", sender: "a/claude.1", to: "b", prio: "ask", copies: 1, hops: [{ host: "b", n: 1 }], ...over });
const events = [
  ev({ id: "e1", at: "2026-10-16T10:00:00Z", kind: "task", prio: "urgent" }),
  ev({ id: "e2", at: "2026-10-16T10:05:00Z", from: "b", to: "a", hops: [{ host: "a", n: 1 }], kind: "answer", reply: true, withdrawn: "2026-10-16T10:30:00Z" }),
  ev({ id: "e3", at: "2026-10-16T10:10:00Z", to: "all", audience: true, hops: [{ host: "b", n: 1 }, { host: "c", n: 1 }] }),
  ev({ id: "e4", at: "2026-10-16T10:20:00Z", from: "c", to: "all", audience: true, unread: true, hops: [] }),
  ev({ id: "e5", at: "2026-10-16T10:25:00Z", to: "several sessions", copies: 3, hops: [{ host: "b", n: 2 }, { host: "c", n: 1 }] }),
];
const ids = (xs) => xs.map((e) => e.id);

// filters: machine (sent or reached), kind ("note" is the empty one), pair, and all together
eq(ids(lib.filterEvents(events, {})), ["e1", "e2", "e3", "e4", "e5"], "no filter");
eq(ids(lib.filterEvents(events, null)), ["e1", "e2", "e3", "e4", "e5"], "null filter");
eq(ids(lib.filterEvents(events, { machines: ["c"] })), ["e3", "e4", "e5"], "machine c: sent by it or reached");
eq(ids(lib.filterEvents(events, { machines: ["c", "a"] })), ["e1", "e2", "e3", "e4", "e5"], "either machine");
eq(ids(lib.filterEvents(events, { machines: ["zzz"] })), [], "an unknown machine");
eq(ids(lib.filterEvents(events, { kind: "task" })), ["e1"], "kind task");
eq(ids(lib.filterEvents(events, { kind: "note" })), ["e3", "e4", "e5"], "kind note is the empty kind");
eq(ids(lib.filterEvents(events, { pair: { from: "a", to: "b" } })), ["e1", "e3", "e5"], "pair a to b");
eq(ids(lib.filterEvents(events, { pair: { from: "c", to: null } })), ["e4"], "pair: broadcasts nobody read");
eq(ids(lib.filterEvents(events, { pair: { from: "a", to: null } })), [], "pair: no unread from a");
eq(ids(lib.filterEvents(events, { machines: ["c"], kind: "note", pair: { from: "a", to: "b" } })), ["e3", "e5"], "all three at once");
eq(ids(lib.eventsSince(events, "2026-10-16T10:10:00Z")), ["e3", "e4", "e5"], "since is inclusive");

// replay: sends in time order, a withdrawal after its send and in its place in time
const steps = lib.replaySteps(events);
eq(steps.map((s) => s.ev.id + ":" + s.type), ["e1:send", "e2:send", "e3:send", "e4:send", "e5:send", "e2:withdraw"], "replay order");
eq(lib.replaySteps([ev({ id: "w", at: "2026-10-16T10:00:00Z", withdrawn: "2026-10-16T10:00:00Z" }), ev({ id: "v", at: "2026-10-16T10:00:00Z" })]).map((s) => s.ev.id + ":" + s.type),
  ["w:send", "v:send", "w:withdraw"], "a send before a withdrawal at the same moment, then arrival order");
eq(lib.replaySteps([]), [], "nothing to replay");
const sum = (t) => ({
  messages: t.messages,
  cells: Object.values(t.cells).map((c) => c.from + ">" + c.to + "=" + c.n + (c.withdrawn ? "w" + c.withdrawn : "")).sort(),
  senders: Object.values(t.senders).map((r) => r.host + ":" + r.sent + "/" + r.unread + "/" + r.withdrawn).sort(),
});
eq(sum(lib.tally(steps, 0)), { messages: 0, cells: [], senders: [] }, "tally of no steps");
eq(sum(lib.tally(steps, 1)), { messages: 1, cells: ["a>b=1"], senders: ["a:1/0/0"] }, "tally after one step");
eq(sum(lib.tally(steps, 4)), { messages: 4, cells: ["a>b=2", "a>c=1", "b>a=1"], senders: ["a:2/0/0", "b:1/0/0", "c:1/1/0"] }, "an unread broadcast is no cell and counts as unread");
eq(sum(lib.tally(steps, 5)), { messages: 7, cells: ["a>b=4", "a>c=2", "b>a=1"], senders: ["a:5/0/0", "b:1/0/0", "c:1/1/0"] }, "copies count one each");
eq(sum(lib.tally(steps, 6)), { messages: 7, cells: ["a>b=4", "a>c=2", "b>a=1w1"], senders: ["a:5/0/0", "b:1/0/1", "c:1/1/0"] }, "a withdrawal marks the cell and the sender, and removes nothing");
eq(sum(lib.tally(steps, 999)), sum(lib.tally(steps, 6)), "more steps than there are");

// lanes: sender, reached machines, the span the arrow covers
const hosts = ["a", "b", "c", "d"];
eq(lib.eventLanes(ev({ from: "b", hops: [{ host: "d", n: 1 }] }), hosts), { from: 1, to: [3], min: 1, max: 3 }, "lanes b to d");
eq(lib.eventLanes(ev({ from: "c", hops: [{ host: "a", n: 1 }, { host: "b", n: 1 }] }), hosts), { from: 2, to: [0, 1], min: 0, max: 2 }, "lanes c to a and b");
eq(lib.eventLanes(ev({ from: "b", hops: [{ host: "b", n: 1 }] }), hosts), { from: 1, to: [1], min: 1, max: 1 }, "lanes: to itself");
eq(lib.eventLanes(ev({ from: "c", hops: [] }), hosts), { from: 2, to: [], min: 2, max: 2 }, "lanes: unread broadcast");
eq(lib.eventLanes(ev({ from: "zz", hops: [{ host: "yy", n: 1 }] }), hosts), { from: -1, to: [], min: 0, max: 0 }, "lanes: machines the lanes do not know");

// durations, as people say them
for (const [ms, want] of [[0, "under 1 s"], [999, "under 1 s"], [1000, "1 s"], [29_400, "29 s"], [60_000, "1 min"], [89_000, "1 min"], [90_000, "2 min"], [3_599_000, "60 min"],
  [3_600_000, "1 h"], [3_660_000, "1 h 1 min"], [5_400_000, "1 h 30 min"], [86_399_000, "24 h"], [86_400_000, "1 d"], [90_000_000, "1 d 1 h"], [7 * 86_400_000, "7 d"], [-5, ""], [NaN, ""], [undefined, ""]]) {
  eq(lib.formatDuration(ms), want, "duration " + ms);
}

// words for a screen reader
eq(lib.describeEvent(events[0]), "a to b (task, urgent)", "describe a direct message");
eq(lib.describeEvent(events[1]), "b to a (answer, a reply, withdrawn 25 min later)", "describe a withdrawn reply");
eq(lib.describeEvent(events[1], true), "b withdrew its message to a (answer, a reply, withdrawn now)", "describe the withdrawal step");
eq(lib.describeEvent(events[2]), "a to a broadcast to all, read on b, c (note)", "describe a broadcast");
eq(lib.describeEvent(events[3]), "c to a broadcast to all, not read yet (note)", "describe an unread broadcast");
eq(lib.describeEvent(events[4]), "a to b, c (note, 3 copies)", "describe copies");
eq(lib.describeEvent(ev({ hops: [{ host: "a", n: 1 }] })), "a to a itself (note)", "describe a message to its own machine");
eq(lib.describeCell({ n: 1 }), "1 message; none read yet", "cell: one, unread");
eq(lib.describeCell({ n: 4, withdrawn: 1, reads: 3, median_read_ms: 90_000 }), "4 messages, 1 withdrawn; median 2 min from sending to the first read (3 reads)", "cell with latency");
eq(lib.describeCell({ n: 2, reads: 1, median_read_ms: 0 }), "2 messages; median under 1 s from sending to the first read (1 read)", "cell with a median of zero");

// the page counts a window with the rule the server used: every step of the Go output's window gives the Go matrix
const golden = JSON.parse(fs.readFileSync(path.join(__dirname, "traffic.golden.json"), "utf8"));
for (const w of golden.windows) {
  const t = lib.tally(lib.replaySteps(lib.eventsSince(golden.events, w.since)), Infinity);
  eq(t.messages, w.messages, "golden " + w.key + " messages");
  const want = w.cells.map((c) => c.from + ">" + c.to + "=" + c.n + (c.withdrawn ? "w" + c.withdrawn : "")).sort();
  eq(sum(t).cells, want, "golden " + w.key + " cells");
  eq(sum(t).senders, w.senders.map((r) => r.host + ":" + r.sent + "/" + (r.unread || 0) + "/" + (r.withdrawn || 0)).sort(), "golden " + w.key + " senders");
}
eq(golden.windows.map((w) => w.key), lib.WINDOWS, "the windows the page knows are the windows the server counts");

// the needs page: the ages it keeps moving between two requests are read as `aivoicebus needs` reads
// them (the table is internal/needs TestWithinSummaryAndAge's), and a page script publishes AVNeeds
// without touching the DOM when it is loaded
require("../ui/needs.js");
const needsPage = /** @type {any} */ (globalThis).AVNeeds;
for (const [sec, want] of [[0, "0s"], [45, "45s"], [59, "59s"], [60, "1m"], [3599, "59m"], [3600, "1h00m"], [8040, "2h14m"], [86399, "23h59m"], [86400, "1d0h"], [3 * 86400 + 4 * 3600, "3d4h"]]) {
  eq(needsPage.age(sec), want, "needs age " + sec);
}
eq(needsPage.age(-5), "0s", "a negative age");
eq(needsPage.age("x"), "0s", "a non-number age");
eq(typeof needsPage.refresh, "function", "needs page refresh");

console.log("ok " + n);
