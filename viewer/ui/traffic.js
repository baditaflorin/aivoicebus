// The traffic page: how the machines talk to each other. One request (api/traffic) gives the page a matrix
// per window and the week's messages as events (addressing, kind, priority and times, never text); the
// matrix switch, the machine filter, the timeline and the replay all work on that, in the page, with no
// further request. Like viewer.js it builds its DOM with createElement and textContent only: names and
// addresses come from agents and are never made into markup. The counting and ordering are plain
// functions in lib.js (checked under Node against what the Go side produced).
"use strict";

(function (root) {
  const lib = root.AVLib;
  const DEFAULT_WINDOW = "24h";
  const REFETCH_MS = 60 * 1000; // the windows move with the clock, so ask again at least once a minute
  const SPEEDS = [1, 2, 5, 10]; // replay steps per second
  const KIND_ORDER = ["task", "question", "answer", "claim", "progress", "end", "note"];

  /** @type {{state: () => any, navigate: (patch: object, push: boolean) => Promise<any>}|null} */
  let host = null;

  const ts = {
    /** @type {any} */ data: null,
    rev: -2, at: 0, hidden: false,
    window: "", // the window last shown, so a visit to the board and back keeps it
    measure: "count", /** @type {string[]} */ machines: [], kind: "", /** @type {{from: string, to: string|null}|null} */ pair: null,
    /** @type {any} */ replay: null, drawn: "", /** @type {any} */ barFor: undefined,
  };

  /**
   * @param {string} tag @param {string} [cls] @param {string} [text]
   * @returns {HTMLElement}
   */
  function h(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  }
  /** @param {string} id */
  function $(id) {
    const e = document.getElementById(id);
    if (!e) throw new Error("missing #" + id);
    return e;
  }
  /** @param {Element} e */
  function empty(e) {
    while (e.firstChild) e.removeChild(e.firstChild);
  }

  /** Time of day today, the date as well on another day: short, in the viewer's own zone.
   * @param {string|number} t */
  function tlTime(t) {
    const d = new Date(t);
    const clockPart = d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
    return d.toDateString() === new Date().toDateString() ? clockPart : d.toLocaleDateString(undefined, { month: "short", day: "numeric" }) + " " + clockPart;
  }
  /** @param {string|number} t */
  function dayLabel(t) {
    return new Date(t).toLocaleDateString(undefined, { weekday: "short", month: "short", day: "numeric" });
  }

  /** The window the page shows, from the server's list.
   * @returns {any} */
  function currentWindow() {
    const key = (host && host.state().window) || ts.window || DEFAULT_WINDOW;
    const ws = ts.data.windows;
    const win = ws.find((/** @type {any} */ w) => w.key === key) || ws.find((/** @type {any} */ w) => w.key === DEFAULT_WINDOW) || ws[0];
    ts.window = win.key;
    return win;
  }
  function windowEvents() {
    return lib.eventsSince(ts.data.events, currentWindow().since);
  }
  function visibleEvents() {
    return lib.filterEvents(windowEvents(), { machines: ts.machines, kind: ts.kind, pair: ts.pair });
  }
  function filtering() {
    return ts.machines.length > 0 || !!ts.kind || !!ts.pair;
  }

  // ---- the request ----

  /**
   * Fetches the traffic when it is due (news on the board, another hidden switch, a minute gone) and draws.
   * A replay in progress asks for nothing: it steps through the data it started with, and the next poll after
   * it ends finds the revision changed and asks.
   * @param {number} rev the board's revision as the status last said
   * @param {{force?: boolean, redraw?: boolean}} [o] force: ask again whatever the revision; redraw: the page's own
   *   state changed (a window, the hidden switch, a visit), so draw even when nothing new came
   */
  async function refresh(rev, o) {
    if (ts.replay) return;
    const force = !!(o && o.force);
    const showHidden = !!(host && host.state().showHidden);
    const due = force || !ts.data || rev !== ts.rev || showHidden !== ts.hidden || Date.now() - ts.at > REFETCH_MS;
    if (due) {
      const r = await fetch("api/traffic" + (showHidden ? "?hidden=1" : ""), { credentials: "same-origin", cache: "no-store" });
      if (!r.ok) throw new Error("api/traffic: " + r.status);
      const data = await r.json();
      ts.rev = rev;
      ts.at = Date.now();
      ts.hidden = showHidden;
      ts.data = data;
    }
    if (due || force || (o && o.redraw)) render();
  }

  // ---- drawing ----

  function render() {
    if (!ts.data) return;
    const st = host ? host.state() : {};
    const win = currentWindow();
    renderControls(win, st);
    renderMatrix(win);
    renderFilters();
    renderReplayBar();
    renderTimeline(win);
  }

  /** @param {any} win @param {any} st */
  function renderControls(win, st) {
    const sw = $("window-switch");
    empty(sw);
    for (const w of ts.data.windows) sw.appendChild(radio("window", w.key, w.label, w.key === win.key, () => {
      stopReplay();
      host && host.navigate({ window: w.key }, false);
    }, false));
    const ms = $("measure-switch");
    empty(ms);
    const locked = !!ts.replay;
    for (const [v, label] of [["count", "messages"], ["latency", "time to first read"]]) {
      ms.appendChild(radio("measure", v, label, (locked ? "count" : ts.measure) === v, () => {
        ts.measure = v;
        render();
      }, locked));
    }
    const hid = $("traffic-hidden");
    empty(hid);
    const b = /** @type {HTMLButtonElement} */ (h("button", "link", st.showHidden ? "hide probes and tests" : "show probes and tests"));
    b.type = "button";
    b.addEventListener("click", () => host && host.navigate({ hidden: !st.showHidden }, false));
    hid.appendChild(b);
  }

  /**
   * One option of a segmented switch: a real radio button, so the keyboard and screen readers get it for free.
   * @param {string} name @param {string} value @param {string} label @param {boolean} checked @param {() => void} onPick @param {boolean} disabled
   */
  function radio(name, value, label, checked, onPick, disabled) {
    const l = h("label", "seg-opt");
    const i = /** @type {HTMLInputElement} */ (h("input"));
    i.type = "radio";
    i.name = name;
    i.value = value;
    i.checked = checked;
    i.disabled = disabled;
    i.addEventListener("change", () => i.checked && onPick());
    l.appendChild(i);
    l.appendChild(h("span", "", label));
    return l;
  }

  /** The matrix to draw: the server's for the window, or the replay's running count.
   * @param {any} win */
  function matrixModel(win) {
    if (ts.replay) {
      const t = lib.tally(ts.replay.steps, ts.replay.k);
      return { messages: t.messages, cell: (/** @type {string} */ f, /** @type {string} */ to) => t.cells[f + "\u0000" + to], sender: (/** @type {string} */ x) => t.senders[x] };
    }
    const cells = {};
    for (const c of win.cells) /** @type {any} */ (cells)[c.from + "\u0000" + c.to] = c;
    const senders = {};
    for (const s of win.senders) /** @type {any} */ (senders)[s.host] = s;
    return { messages: win.messages, cell: (/** @type {string} */ f, /** @type {string} */ to) => /** @type {any} */ (cells)[f + "\u0000" + to], sender: (/** @type {string} */ x) => /** @type {any} */ (senders)[x] };
  }

  /** @param {any} win */
  function renderMatrix(win) {
    const hosts = /** @type {string[]} */ (ts.data.hosts);
    const model = matrixModel(win);
    const latency = ts.measure === "latency" && !ts.replay;
    const table = $("matrix");
    empty(table);
    $("n-matrix").textContent = ts.replay
      ? "Replay: counted up to step " + ts.replay.k + " of " + ts.replay.steps.length + (filtering() ? " (only the messages the filters let through)" : "")
      : model.messages + (model.messages === 1 ? " message" : " messages") + " in the " + win.label;
    const what = latency ? "Median time from sending to the first read" : "Messages";
    const cap = h("caption", "sr-only", what + ", by sending machine (rows) and receiving machine (columns), " + (ts.replay ? "as replayed so far" : win.label) + ".");
    table.appendChild(cap);
    if (!hosts.length) {
      $("matrix-empty").hidden = false;
      return;
    }
    $("matrix-empty").hidden = true;
    let max = 1;
    for (const f of hosts) for (const t of hosts) {
      const c = model.cell(f, t);
      if (c && c.n > max) max = c.n;
    }
    const head = h("tr");
    const corner = h("th", "corner");
    corner.scope = "col";
    corner.appendChild(h("span", "", "sent by ↓"));
    corner.appendChild(h("span", "", " to →"));
    head.appendChild(corner);
    for (const t of hosts) {
      const th = h("th", "host", t);
      th.scope = "col";
      head.appendChild(th);
    }
    for (const label of ["messages sent", "broadcasts nobody has read"]) {
      const th = h("th", "tot", label);
      th.scope = "col";
      head.appendChild(th);
    }
    const thead = h("thead");
    thead.appendChild(head);
    table.appendChild(thead);
    const body = h("tbody");
    /** @type {Object<string, number>} */
    const received = {};
    for (const f of hosts) {
      const tr = h("tr");
      const rh = h("th", "host", f);
      rh.scope = "row";
      tr.appendChild(rh);
      for (const t of hosts) {
        const td = h("td", f === t ? "cell-td self" : "cell-td");
        const c = model.cell(f, t);
        if (c && c.n > 0) {
          received[t] = (received[t] || 0) + c.n;
          const on = !!ts.pair && ts.pair.from === f && ts.pair.to === t;
          const b = /** @type {HTMLButtonElement} */ (h("button", "cell" + (on ? " on" : ""), latency ? (c.median_read_ms !== undefined ? lib.formatDuration(c.median_read_ms) : "none read") : String(c.n)));
          b.type = "button";
          b.style.setProperty("--heat", (c.n / max).toFixed(2));
          const words = f + " to " + t + (f === t ? " (the same machine)" : "") + ": " + lib.describeCell(c);
          b.title = words + ". Click to list these messages.";
          b.setAttribute("aria-label", words);
          b.setAttribute("aria-pressed", String(on));
          b.addEventListener("click", () => setPair(on ? null : { from: f, to: t }));
          td.appendChild(b);
        } else {
          td.appendChild(h("span", "zero", "·"));
          td.appendChild(h("span", "sr-only", "0"));
        }
        tr.appendChild(td);
      }
      const s = model.sender(f);
      tr.appendChild(h("td", "tot", s ? String(s.sent) : "0"));
      const un = h("td", "tot");
      if (s && s.unread) {
        const on = !!ts.pair && ts.pair.from === f && ts.pair.to === null;
        const b = /** @type {HTMLButtonElement} */ (h("button", "cell unread" + (on ? " on" : ""), String(s.unread)));
        b.type = "button";
        b.title = f + " sent " + s.unread + (s.unread === 1 ? " broadcast" : " broadcasts") + " that no session has read yet. Click to list them.";
        b.setAttribute("aria-label", b.title);
        b.setAttribute("aria-pressed", String(on));
        b.addEventListener("click", () => setPair(on ? null : { from: f, to: null }));
        un.appendChild(b);
      } else {
        un.appendChild(h("span", "zero", "·"));
        un.appendChild(h("span", "sr-only", "0"));
      }
      tr.appendChild(un);
      body.appendChild(tr);
    }
    table.appendChild(body);
    if (!latency) {
      const foot = h("tfoot");
      const tr = h("tr");
      const th = h("th", "host", "reached");
      th.scope = "row";
      tr.appendChild(th);
      for (const t of hosts) tr.appendChild(h("td", "tot", String(received[t] || 0)));
      tr.appendChild(h("td", "tot"));
      tr.appendChild(h("td", "tot"));
      foot.appendChild(tr);
      table.appendChild(foot);
    }
  }

  /** @param {{from: string, to: string|null}|null} p */
  function setPair(p) {
    stopReplay();
    ts.pair = p;
    render();
  }

  function renderFilters() {
    const chips = $("machine-chips");
    empty(chips);
    for (const m of /** @type {string[]} */ (ts.data.hosts)) {
      const on = ts.machines.includes(m);
      const b = /** @type {HTMLButtonElement} */ (h("button", "chip-btn" + (on ? " on" : ""), m));
      b.type = "button";
      b.setAttribute("aria-pressed", String(on));
      b.addEventListener("click", () => {
        stopReplay();
        ts.machines = on ? ts.machines.filter((x) => x !== m) : ts.machines.concat([m]);
        render();
      });
      chips.appendChild(b);
    }
    // the kinds present in the window, with how many
    /** @type {Object<string, number>} */
    const kinds = {};
    for (const e of windowEvents()) kinds[e.kind || "note"] = (kinds[e.kind || "note"] || 0) + 1;
    const sel = /** @type {HTMLSelectElement} */ ($("kind-filter"));
    empty(sel);
    const names = Object.keys(kinds).sort((a, b) => (KIND_ORDER.indexOf(a) + 1 || 99) - (KIND_ORDER.indexOf(b) + 1 || 99) || (a < b ? -1 : 1));
    if (ts.kind && !names.includes(ts.kind)) ts.kind = "";
    const all = h("option", "", "all kinds");
    /** @type {HTMLOptionElement} */ (all).value = "";
    sel.appendChild(all);
    for (const k of names) {
      const o = /** @type {HTMLOptionElement} */ (h("option", "", k + " (" + kinds[k] + ")"));
      o.value = k;
      sel.appendChild(o);
    }
    sel.value = ts.kind;
    const pair = $("pair-filter");
    empty(pair);
    pair.hidden = !ts.pair;
    if (ts.pair) {
      pair.appendChild(h("span", "chip on", ts.pair.to === null ? ts.pair.from + ": broadcasts nobody has read" : ts.pair.from + " → " + ts.pair.to));
    }
    /** @type {HTMLElement} */ ($("clear-filters")).hidden = !filtering();
  }

  // ---- the timeline ----

  /** @param {number} i @param {number} n */
  const pct = (i, n) => ((i + 0.5) / n) * 100;

  /** One line of text that names an arrow: the kind first, then what is unusual about it. Never colour alone.
   * @param {any} ev @param {boolean} withdrawStep @param {boolean} showWithdrawn */
  function labelFor(ev, withdrawStep, showWithdrawn) {
    if (withdrawStep) return "✕ withdrawn";
    const bits = [ev.kind || "note"];
    if (ev.prio === "urgent") bits.push("urgent");
    else if (ev.prio === "fyi") bits.push("fyi");
    if (ev.copies > 1) bits.push("×" + ev.copies);
    if (ev.audience) bits.push("to " + ev.to + (ev.unread ? ", unread" : ""));
    if (showWithdrawn && ev.withdrawn) bits.push("✕ withdrawn");
    return bits.join(" · ");
  }

  /**
   * One row of the timeline: when, and the arrow between the machines' lanes. The arrow is decoration
   * (aria-hidden); the sentence that says the same is in the row for a screen reader.
   * @param {{ev: any, type: string}} item @param {string[]} hosts @param {boolean} showWithdrawn
   */
  function row(item, hosts, showWithdrawn) {
    const ev = item.ev;
    const withdrawStep = item.type === "withdraw";
    const n = hosts.length;
    const lanes = lib.eventLanes(ev, hosts);
    const li = h("li", "tl-row prio-" + (ev.prio || "ask") + (withdrawStep ? " is-withdraw" : "") + (showWithdrawn && ev.withdrawn ? " withdrawn" : ""));
    const when = withdrawStep ? ev.withdrawn : ev.at;
    li.dataset.day = dayLabel(when);
    const b = /** @type {HTMLButtonElement} */ (h("button", "tl-open"));
    b.type = "button";
    b.title = "Open this conversation";
    b.addEventListener("click", () => host && host.navigate({ view: "", thread: ev.thread }, true));
    const time = /** @type {HTMLTimeElement} */ (h("time", "tl-time", tlTime(when)));
    const stamp = new Date(when);
    if (!isNaN(stamp.getTime())) time.dateTime = stamp.toISOString();
    b.appendChild(time);
    b.appendChild(h("span", "sr-only", lib.describeEvent(ev, withdrawStep)));
    const area = h("span", "lanes");
    area.setAttribute("aria-hidden", "true");
    if (ev.audience && n > 1) {
      const band = h("span", "band");
      band.style.left = pct(0, n) + "%";
      band.style.width = pct(n - 1, n) - pct(0, n) + "%";
      area.appendChild(band);
    }
    if (lanes.from >= 0) {
      if (lanes.max > lanes.min) {
        const line = h("span", "line");
        line.style.left = pct(lanes.min, n) + "%";
        line.style.width = pct(lanes.max, n) - pct(lanes.min, n) + "%";
        area.appendChild(line);
      }
      const dot = h("span", "dot", withdrawStep ? "✕" : "●");
      dot.style.left = pct(lanes.from, n) + "%";
      area.appendChild(dot);
      for (const j of lanes.to) {
        const head = h("span", "head", j > lanes.from ? "▶" : j < lanes.from ? "◀" : "↻");
        head.style.left = pct(j, n) + "%";
        area.appendChild(head);
      }
      const label = h("span", "tl-label k-" + (ev.kind || "note"), labelFor(ev, withdrawStep, showWithdrawn));
      label.style.left = pct(lanes.min, n) + "%";
      label.style.maxWidth = "calc(100% - " + pct(lanes.min, n) + "%)";
      area.appendChild(label);
    }
    b.appendChild(area);
    li.appendChild(b);
    return li;
  }

  /** @param {any} win */
  function renderTimeline(win) {
    if (ts.replay && ts.replay.rows.length) return; // already drawn for this replay: stepping only shows and hides rows
    const hosts = /** @type {string[]} */ (ts.data.hosts);
    const wrap = $("timeline-wrap");
    const list = $("timeline");
    const head = $("tl-hosts");
    const events = visibleEvents();
    const all = windowEvents();
    const key = [win.key, ts.machines.join(","), ts.kind, ts.pair ? ts.pair.from + ">" + ts.pair.to : "", ts.replay ? "replay" : ""].join("|");
    const atBottom = wrap.scrollHeight - wrap.scrollTop - wrap.clientHeight < 24;
    const keep = wrap.scrollTop;
    empty(head);
    empty(list);
    $("tl-inner").style.setProperty("--n", String(Math.max(hosts.length, 1)));
    for (const m of hosts) head.appendChild(h("span", "tl-host", m));
    $("n-timeline").textContent = filtering() ? events.length + " of " + all.length + " messages" : all.length + (all.length === 1 ? " message" : " messages");
    const note = $("omitted-note");
    note.hidden = !ts.data.omitted;
    note.textContent = ts.data.omitted ? "The week holds more messages than this page keeps: the " + ts.data.omitted + " oldest are not listed or replayed. The counts above include them." : "";
    $("timeline-empty").hidden = events.length > 0;
    $("timeline-empty").textContent = all.length ? "No message in the " + win.label + " matches these filters." : "No message in the " + win.label + ".";
    if (ts.replay) {
      const r = ts.replay;
      r.rows = [];
      r.sendRow = new Map();
      let day = "";
      r.steps.forEach((/** @type {any} */ s, /** @type {number} */ i) => {
        const li = row(s, hosts, false);
        if (s.type === "send") r.sendRow.set(s.ev, li);
        day = markDay(li, day);
        li.hidden = i >= r.k;
        li.classList.toggle("current", i === r.k - 1);
        list.appendChild(li);
        r.rows.push(li);
      });
      for (let i = 0; i < r.k; i++) if (r.steps[i].type === "withdraw") r.sendRow.get(r.steps[i].ev)?.classList.add("withdrawn");
      oneTabStop(list);
      wrap.scrollTop = wrap.scrollHeight;
      return;
    }
    let day = "";
    for (const ev of events) {
      const li = row({ ev, type: "send" }, hosts, true);
      day = markDay(li, day);
      list.appendChild(li);
    }
    oneTabStop(list);
    // A new window or filter starts at the newest message; a refresh of the same view keeps where the reader is.
    if (key !== ts.drawn || atBottom) wrap.scrollTop = wrap.scrollHeight;
    else wrap.scrollTop = keep;
    ts.drawn = key;
  }

  /** A week of messages is thousands of buttons: the list is one tab stop, and the arrow keys move within it.
   * @param {HTMLElement} list */
  function oneTabStop(list) {
    list.querySelectorAll(".tl-open").forEach((b, i) => {
      /** @type {HTMLElement} */ (b).tabIndex = i === 0 ? 0 : -1;
    });
  }

  /** @param {KeyboardEvent} ev */
  function timelineKey(ev) {
    const t = ev.target;
    if (!(t instanceof HTMLElement) || !t.classList.contains("tl-open")) return;
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(ev.key)) return;
    const rows = /** @type {HTMLElement[]} */ ([...document.querySelectorAll("#timeline li:not([hidden]) .tl-open")]);
    const i = rows.indexOf(t);
    const to = ev.key === "Home" ? 0 : ev.key === "End" ? rows.length - 1 : i + (ev.key === "ArrowDown" ? 1 : -1);
    ev.preventDefault();
    const next = rows[Math.max(0, Math.min(rows.length - 1, to))];
    rows.forEach((r) => { r.tabIndex = -1; });
    next.tabIndex = 0;
    next.focus();
  }

  /** Puts a day heading above a row when its day differs from the one before. Returns the row's day.
   * @param {HTMLElement} li @param {string} prev */
  function markDay(li, prev) {
    const d = li.dataset.day || "";
    if (d !== prev) li.insertBefore(h("div", "tl-day", d), li.firstChild);
    return d;
  }

  // ---- the replay ----

  function startReplay() {
    const steps = lib.replaySteps(visibleEvents());
    if (!steps.length) {
      $("replay-caption").textContent = "Nothing to replay in this window with these filters.";
      return;
    }
    ts.replay = { steps, k: 0, speed: 2, timer: 0, playing: false, rows: [], sendRow: new Map(), ui: null };
    render();
  }

  function stopReplay() {
    const r = ts.replay;
    if (!r) return;
    clearInterval(r.timer);
    ts.replay = null;
    ts.rev = -2; // whatever came while it ran is found by the next poll
  }

  /** @param {number} k */
  function setStep(k) {
    const r = ts.replay;
    if (!r) return;
    k = Math.max(0, Math.min(r.steps.length, k));
    const old = r.k;
    r.k = k;
    for (let i = Math.min(old, k); i < Math.max(old, k); i++) {
      r.rows[i].hidden = i >= k;
      if (r.steps[i].type === "withdraw") {
        const send = r.sendRow.get(r.steps[i].ev);
        if (send) send.classList.toggle("withdrawn", i < k);
      }
    }
    if (old > 0 && r.rows[old - 1]) r.rows[old - 1].classList.remove("current");
    if (k > 0) r.rows[k - 1].classList.add("current");
    $("timeline-wrap").scrollTop = $("timeline-wrap").scrollHeight;
    renderMatrix(currentWindow());
    if (k >= r.steps.length && r.playing) pause();
    else renderReplayBar();
  }

  function pause() {
    const r = ts.replay;
    if (!r) return;
    clearInterval(r.timer);
    r.playing = false;
    updateReplayBar();
  }

  function play() {
    const r = ts.replay;
    if (!r) return;
    if (r.k >= r.steps.length) setStep(0);
    r.playing = true;
    clearInterval(r.timer);
    r.timer = setInterval(() => setStep(r.k + 1), 1000 / r.speed);
    updateReplayBar();
  }

  /** The replay's controls are built once for a replay (or for none) and then only updated, so a
   * slider being dragged is not replaced under the pointer. */
  function renderReplayBar() {
    const bar = $("replay");
    const r = ts.replay;
    if (ts.barFor !== r || !bar.firstChild) {
      ts.barFor = r;
      buildReplayBar(bar, r);
    }
    updateReplayBar();
  }

  /** @param {HTMLElement} bar @param {any} r */
  function buildReplayBar(bar, r) {
    empty(bar);
    /** @param {string} glyph @param {string} text @param {() => void} fn */
    const btn = (glyph, text, fn) => {
      const b = /** @type {HTMLButtonElement} */ (h("button", "tool"));
      b.type = "button";
      const g = h("span", "", glyph);
      g.setAttribute("aria-hidden", "true");
      const t = h("span", "", " " + text);
      b.appendChild(g);
      b.appendChild(t);
      b.addEventListener("click", fn);
      return { b, g, t };
    };
    if (!r) {
      bar.appendChild(btn("▶", "Replay this window", startReplay).b);
      bar.appendChild(h("span", "muted small", "Steps through the messages shown below, oldest first, on the data this page already holds."));
      return;
    }
    const n = r.steps.length;
    const ui = (r.ui = { start: btn("⏮", "Start", () => { pause(); setStep(0); }), back: btn("◀", "Back", () => { pause(); setStep(r.k - 1); }),
      play: btn("▶", "Play", () => (r.playing ? pause() : play())), next: btn("▶", "Next", () => { pause(); setStep(r.k + 1); }),
      end: btn("⏭", "End", () => { pause(); setStep(n); }), speed: /** @type {HTMLSelectElement} */ (h("select")), scrub: /** @type {HTMLInputElement} */ (h("input", "scrub")) });
    for (const x of [ui.start, ui.back, ui.play, ui.next, ui.end]) bar.appendChild(x.b);
    ui.speed.setAttribute("aria-label", "Replay speed");
    for (const sp of SPEEDS) {
      const o = /** @type {HTMLOptionElement} */ (h("option", "", sp + (sp === 1 ? " step a second" : " steps a second")));
      o.value = String(sp);
      ui.speed.appendChild(o);
    }
    ui.speed.value = String(r.speed);
    ui.speed.addEventListener("change", () => {
      r.speed = Number(ui.speed.value);
      if (r.playing) play();
    });
    bar.appendChild(ui.speed);
    ui.scrub.type = "range";
    ui.scrub.min = "0";
    ui.scrub.max = String(n);
    ui.scrub.setAttribute("aria-label", "Replay position");
    ui.scrub.addEventListener("input", () => { pause(); setStep(Number(ui.scrub.value)); });
    bar.appendChild(ui.scrub);
    bar.appendChild(btn("✕", "Exit replay", () => {
      stopReplay();
      render();
      const cap = $("replay-caption");
      cap.textContent = "Replay closed.";
      setTimeout(() => { if (!ts.replay && cap.textContent === "Replay closed.") cap.textContent = ""; }, 4000);
    }).b);
  }

  function updateReplayBar() {
    const r = ts.replay;
    if (!r || !r.ui) return;
    const n = r.steps.length;
    const ui = r.ui;
    ui.start.b.disabled = ui.back.b.disabled = r.k === 0;
    ui.next.b.disabled = ui.end.b.disabled = r.k >= n;
    ui.play.g.textContent = r.playing ? "⏸" : "▶";
    ui.play.t.textContent = r.playing ? " Pause" : " Play";
    ui.scrub.value = String(r.k);
    const cap = $("replay-caption");
    if (r.k === 0) cap.textContent = "Step 0 of " + n + ". Nothing is sent yet.";
    else {
      const s = r.steps[r.k - 1];
      cap.textContent = "Step " + r.k + " of " + n + " · " + tlTime(s.at) + " · " + lib.describeEvent(s.ev, s.type === "withdraw");
    }
    ui.scrub.setAttribute("aria-valuetext", cap.textContent || "");
  }

  // ---- wiring ----

  /** @param {{state: () => any, navigate: (patch: object, push: boolean) => Promise<any>}} h0 */
  function init(h0) {
    host = h0;
    $("timeline").addEventListener("keydown", (ev) => timelineKey(/** @type {KeyboardEvent} */ (ev)));
    $("kind-filter").addEventListener("change", (ev) => {
      stopReplay();
      ts.kind = /** @type {HTMLSelectElement} */ (ev.target).value;
      render();
    });
    $("clear-filters").addEventListener("click", () => {
      stopReplay();
      ts.machines = [];
      ts.kind = "";
      ts.pair = null;
      render();
    });
  }

  /** Leaving the page ends a replay and its timer. */
  function leave() {
    stopReplay();
  }

  root.AVTraffic = { init, refresh, leave, window: () => ts.window };
})(globalThis);
