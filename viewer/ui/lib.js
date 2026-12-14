// Pure helpers of the viewer page: the address (URL hash) grammar, how an identity is read, and what the
// traffic page does with the events it was given (filter, order, count, describe). No DOM here, so a
// test can run this file under Node; viewer.js loads it first and reads AVLib.
//
// The address is a hash, so it never reaches a server log or a Referer header, and it carries only
// ids and an identity, never a message body or a key:
//
//   #thread/<id>                      one conversation open
//   #session/<me>                     conversations of one session (<me> percent-encoded: host%2Fclaude.3b89)
//   #session/<me>/thread/<id>         both
//   #view/traffic                     the machine-by-machine traffic page instead of the board
//   #view/traffic/window/<1h|24h|7d>  and the span its matrix and replay cover
//   #view/needs                       what waits for a person, on every machine
//   <any of the above>?hidden=1       the probe and test sessions shown
//
// This is the same grammar as the hub's route.ts (#messages/thread/<id>, #messages/session/<me>), minus
// its "messages/" prefix and plus the combined form, because this page can hold both at once. Anything
// outside the whitelist is dropped, never repaired, and the writer only ever emits what the parser takes.
"use strict";

(function (root) {
  const MAX_HASH = 2048; // a longer address is not ours: it is ignored whole
  const MAX_THREAD = 64; // the server's own limit for a message or thread id
  const MAX_ME = 200; // msg.MaxIdentity
  const REF_MIN = 6; // shortest id prefix a ref may carry
  const REF_LEN = 8; // what the page writes

  const WINDOWS = ["1h", "24h", "7d"]; // the spans the server counts the matrix over (viewer.TrafficWindows)
  const THREAD_RE = /^[A-Za-z0-9_-]{1,64}$/;
  // host/agent.suffix, or a bare name: letters, digits and . _ ~ @ : + - only, at most one slash.
  const ME_RE = /^[\p{L}\p{N}._~@:+-]+(?:\/[\p{L}\p{N}._~@:+-]+)?$/u;

  /** @param {unknown} s */
  function validThread(s) {
    return typeof s === "string" && s.length <= MAX_THREAD && THREAD_RE.test(s);
  }

  /** @param {unknown} s */
  function validMe(s) {
    return typeof s === "string" && s.length <= MAX_ME && ME_RE.test(s);
  }

  /** @param {string} s @returns {string|null} */
  function decode(s) {
    try {
      return decodeURIComponent(s);
    } catch (e) {
      return null;
    }
  }

  /**
   * @param {unknown} raw location.hash, with or without the leading #
   * @returns {{session: string, thread: string, hidden: boolean, view: string, window: string}}
   */
  function parseHash(raw) {
    const out = { session: "", thread: "", hidden: false, view: "", window: "" };
    if (typeof raw !== "string" || raw.length > MAX_HASH) return out;
    const h = raw.charAt(0) === "#" ? raw.slice(1) : raw;
    const q = h.indexOf("?");
    const path = q < 0 ? h : h.slice(0, q);
    const query = q < 0 ? "" : h.slice(q + 1);
    for (const kv of query.split("&")) {
      if (kv === "hidden=1") out.hidden = true;
    }
    const segs = path.replace(/^\/+/, "").split("/");
    for (let i = 0; i + 1 < segs.length; i += 2) {
      const key = segs[i];
      const val = decode(segs[i + 1]);
      if (key === "thread" && !out.thread && validThread(val)) out.thread = /** @type {string} */ (val);
      else if (key === "session" && !out.session && validMe(val)) out.session = /** @type {string} */ (val);
      else if (key === "view" && !out.view && (val === "traffic" || val === "needs")) out.view = /** @type {string} */ (val);
      else if (key === "window" && !out.window && WINDOWS.includes(/** @type {string} */ (val))) out.window = /** @type {string} */ (val);
      else if (key !== "thread" && key !== "session" && key !== "view" && key !== "window") break; // an unknown segment ends what we understand
    }
    return out;
  }

  /**
   * The canonical hash for a state: "" for the empty one, else "#..." Values that fail the whitelist are left out.
   * @param {{session?: string, thread?: string, hidden?: boolean, view?: string, window?: string}} s
   */
  function formatHash(s) {
    const parts = [];
    if (validMe(s.session)) parts.push("session", encodeURIComponent(/** @type {string} */ (s.session)));
    if (validThread(s.thread)) parts.push("thread", /** @type {string} */ (s.thread));
    if (s.view === "traffic") {
      parts.push("view", "traffic");
      if (WINDOWS.includes(/** @type {string} */ (s.window))) parts.push("window", /** @type {string} */ (s.window));
    } else if (s.view === "needs") {
      parts.push("view", "needs");
    }
    const query = s.hidden ? "?hidden=1" : "";
    const path = parts.join("/");
    return path || query ? "#" + path + query : "";
  }

  /**
   * A short ref to paste in a chat or the hub's command palette: thr:<id prefix>, ses:<identity>.
   * @param {"thread"|"session"} kind
   * @param {string} value
   */
  function formatRef(kind, value) {
    if (kind === "thread" && validThread(value)) return "thr:" + value.slice(0, REF_LEN);
    if (kind === "session" && validMe(value)) return "ses:" + value;
    return "";
  }

  /**
   * @param {unknown} text
   * @returns {{kind: "thread"|"session", value: string}|null}
   */
  function parseRef(text) {
    if (typeof text !== "string" || text.length > MAX_ME + 8) return null;
    const t = text.trim();
    if (t.startsWith("thr:")) {
      const v = t.slice(4);
      return v.length >= REF_MIN && validThread(v) ? { kind: "thread", value: v } : null;
    }
    if (t.startsWith("ses:")) {
      const v = t.slice(4);
      return validMe(v) ? { kind: "session", value: v } : null;
    }
    return null;
  }

  // The products the council named; each gets a letter and one of four colours (CSS p-*). Never hue alone:
  // the badge also spells the name. Anything else is shown as "other", an absent one as "?".
  const PRODUCTS = {
    claude: "claude", codex: "codex", gemini: "gemini",
    grok: "other", "cursor-agent": "other", opencode: "other", aider: "other", goose: "other",
  };

  /**
   * Reads host/claude.3b89: host "host", product "claude", short id "3b89". Self-declared, so only a
   * name that looks like a product is believed; the rest stays unknown rather than guessed.
   * @param {string} me
   * @param {string} [tool] the roster's tool label, when there is one
   * @returns {{host: string, product: string, tone: string, letter: string, short: string}}
   */
  function identityParts(me, tool) {
    const s = typeof me === "string" ? me : "";
    const slash = s.indexOf("/");
    const host = slash < 0 ? "" : s.slice(0, slash);
    const agent = slash < 0 ? s : s.slice(slash + 1);
    const dot = agent.indexOf(".");
    const named = slash < 0 ? "" : dot < 0 ? agent : agent.slice(0, dot);
    let product = String(tool || named).toLowerCase();
    if (!/^[a-z][a-z0-9-]{0,31}$/.test(product)) product = "";
    const short = slash < 0 ? agent : dot < 0 ? "" : agent.slice(dot + 1);
    const tone = product ? (Object.prototype.hasOwnProperty.call(PRODUCTS, product) ? PRODUCTS[product] : "other") : "unknown";
    const letter = product ? product.charAt(0).toUpperCase() : "?";
    return { host, product, tone, letter, short: short.slice(0, 16) };
  }


  // ---- the traffic page: what it does with the events /api/traffic gave it ----
  //
  // An event is one message (or the copies of one message sent to several sessions) as an arrow:
  // {at, from, sender, to, kind, prio, reply, copies, hops: [{host, n, read_ms}], audience, unread, withdrawn}.
  // It carries addressing, kind, priority and times, never text. The counting rule is the server's
  // (viewer/traffic.go); tally() repeats it step by step for the replay, and a check against the Go
  // output (testdata/traffic.golden.json) keeps the two the same.

  /**
   * The events from a moment on.
   * @param {any[]} events
   * @param {string} sinceISO
   */
  function eventsSince(events, sinceISO) {
    const t = Date.parse(sinceISO);
    return events.filter((e) => Date.parse(e.at) >= t);
  }

  /**
   * Which events a filter lets through. machines: any of them sent it or was reached by it; kind: its
   * kind ("note" for a plain message); pair: sent by pair.from and reached pair.to, or with pair.to null
   * a broadcast nobody has read.
   * @param {any[]} events
   * @param {{machines?: string[], kind?: string, pair?: {from: string, to: string|null}|null}} f
   */
  function filterEvents(events, f) {
    const machines = (f && f.machines) || [];
    const kind = (f && f.kind) || "";
    const pair = (f && f.pair) || null;
    return events.filter((e) => {
      if (machines.length && !machines.includes(e.from) && !e.hops.some((h) => machines.includes(h.host))) return false;
      if (kind && (e.kind || "note") !== kind) return false;
      if (pair) {
        if (e.from !== pair.from) return false;
        if (pair.to === null ? !e.unread : !e.hops.some((h) => h.host === pair.to)) return false;
      }
      return true;
    });
  }

  /**
   * The steps a replay walks through, in time order: each event is sent, and one that was withdrawn is
   * withdrawn again later. A send goes before the withdrawal of the same message.
   * @param {any[]} events
   * @returns {{ev: any, type: "send"|"withdraw", at: number}[]}
   */
  function replaySteps(events) {
    /** @type {{ev: any, type: "send"|"withdraw", at: number, i: number}[]} */
    const steps = [];
    for (const ev of events) {
      steps.push({ ev, type: "send", at: Date.parse(ev.at), i: steps.length });
      if (ev.withdrawn) steps.push({ ev, type: "withdraw", at: Date.parse(ev.withdrawn), i: steps.length });
    }
    steps.sort((a, b) => a.at - b.at || (a.type === b.type ? 0 : a.type === "send" ? -1 : 1) || a.i - b.i);
    return steps.map(({ ev, type, at }) => ({ ev, type, at }));
  }

  /**
   * The matrix counted from the first k steps: a message once for each machine it reached (a copy per
   * copy), a broadcast nobody read as unread, and a withdrawal against the machines the message reached.
   * The same rule as the server's, so counting every step of a window gives the server's matrix.
   * @param {{ev: any, type: string}[]} steps
   * @param {number} k
   * @returns {{messages: number, cells: Object<string, {from: string, to: string, n: number, withdrawn: number}>, senders: Object<string, {host: string, sent: number, unread: number, withdrawn: number}>}}
   */
  function tally(steps, k) {
    const out = { messages: 0, cells: /** @type {any} */ ({}), senders: /** @type {any} */ ({}) };
    const cellKey = (/** @type {string} */ f, /** @type {string} */ t) => f + "\u0000" + t;
    const row = (/** @type {string} */ h) => out.senders[h] || (out.senders[h] = { host: h, sent: 0, unread: 0, withdrawn: 0 });
    const cell = (/** @type {string} */ f, /** @type {string} */ t) => out.cells[cellKey(f, t)] || (out.cells[cellKey(f, t)] = { from: f, to: t, n: 0, withdrawn: 0 });
    for (let i = 0; i < Math.min(k, steps.length); i++) {
      const { ev, type } = steps[i];
      if (type === "send") {
        out.messages += ev.copies;
        row(ev.from).sent += ev.copies;
        if (ev.unread) row(ev.from).unread += ev.copies;
        for (const h of ev.hops) cell(ev.from, h.host).n += h.n;
      } else {
        row(ev.from).withdrawn += 1;
        for (const h of ev.hops) cell(ev.from, h.host).withdrawn += h.n;
      }
    }
    return out;
  }

  /**
   * Where an event sits among the lanes (one per machine): the sender's lane, the lanes it reached, and
   * the span the arrow covers. A machine the lanes do not know is left out.
   * @param {any} ev
   * @param {string[]} hosts
   * @returns {{from: number, to: number[], min: number, max: number}}
   */
  function eventLanes(ev, hosts) {
    const from = hosts.indexOf(ev.from);
    const to = ev.hops.map((/** @type {any} */ h) => hosts.indexOf(h.host)).filter((/** @type {number} */ i) => i >= 0);
    const all = to.concat(from >= 0 ? [from] : []);
    return { from, to, min: all.length ? Math.min(...all) : 0, max: all.length ? Math.max(...all) : 0 };
  }

  /**
   * A duration as a person says it. Rounds, never pretends to more than two units.
   * @param {number} ms
   */
  function formatDuration(ms) {
    if (!(ms >= 0)) return "";
    if (ms < 1000) return "under 1 s";
    if (ms < 60e3) return Math.round(ms / 1000) + " s";
    if (ms < 3600e3) return Math.round(ms / 60e3) + " min";
    if (ms < 86400e3) {
      let h = Math.floor(ms / 3600e3);
      let m = Math.round((ms - h * 3600e3) / 60e3);
      if (m === 60) { h += 1; m = 0; }
      return h + " h" + (m ? " " + m + " min" : "");
    }
    let d = Math.floor(ms / 86400e3);
    let h = Math.round((ms - d * 86400e3) / 3600e3);
    if (h === 24) { d += 1; h = 0; }
    return d + " d" + (h ? " " + h + " h" : "");
  }

  /**
   * One event in words, for a screen reader and for a tooltip: no colour, no position.
   * @param {any} ev
   * @param {boolean} [withdrawnStep] say it was withdrawn rather than sent
   */
  function describeEvent(ev, withdrawnStep) {
    const names = ev.hops.map((/** @type {any} */ h) => (h.host === ev.from ? ev.from + " itself" : h.host));
    let where;
    if (ev.audience) {
      where = "a broadcast to " + ev.to + (names.length ? ", read on " + names.join(", ") : ", not read yet");
    } else {
      where = names.join(", ") || ev.to;
    }
    const bits = [ev.kind || "note"];
    if (ev.prio && ev.prio !== "ask") bits.push(ev.prio);
    if (ev.reply) bits.push("a reply");
    if (ev.copies > 1) bits.push(ev.copies + " copies");
    if (ev.withdrawn) bits.push(withdrawnStep ? "withdrawn now" : "withdrawn " + formatDuration(Date.parse(ev.withdrawn) - Date.parse(ev.at)) + " later");
    return (withdrawnStep ? ev.from + " withdrew its message to " : ev.from + " to ") + where + " (" + bits.join(", ") + ")";
  }

  /**
   * What one matrix cell says, as a sentence for its tooltip.
   * @param {{n: number, withdrawn?: number, reads?: number, median_read_ms?: number}} c
   */
  function describeCell(c) {
    let s = c.n + (c.n === 1 ? " message" : " messages");
    if (c.withdrawn) s += ", " + c.withdrawn + " withdrawn";
    if (c.reads && c.median_read_ms !== undefined) {
      s += "; median " + formatDuration(c.median_read_ms) + " from sending to the first read (" + c.reads + (c.reads === 1 ? " read" : " reads") + ")";
    } else {
      s += "; none read yet";
    }
    return s;
  }

  const api = {
    parseHash, formatHash, formatRef, parseRef, identityParts, validMe, validThread, MAX_HASH,
    WINDOWS, eventsSince, filterEvents, replaySteps, tally, eventLanes, formatDuration, describeEvent, describeCell,
  };
  if (typeof module === "object" && module && module.exports) module.exports = api;
  else root.AVLib = api;
})(typeof globalThis !== "undefined" ? globalThis : this);
