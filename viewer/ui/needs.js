// The Needs page: everything that waits for a person, on every machine, oldest first. One request
// (api/needs) gives the list; the server builds it with the code `aivoicebus needs` runs (package needs),
// so the page and the command cannot disagree about what is settled. The page shows each item's age,
// machine, sender, kind and a short safe subject, and the command the person would type, as text. It
// has no button that answers, approves, denies or settles anything, and no way to run a command: those
// are typed in the person's own terminal, on the machine the item waits on. Like viewer.js it builds its
// DOM with createElement and textContent only: names and subjects come from agents and are never made
// into markup.
"use strict";

(function (root) {
  const REFETCH_MS = 60 * 1000; // a lifetime ends on the node's clock, so ask again at least once a minute

  /** The words for the kinds the server names (an unknown kind is shown as it is, as text).
   * @type {Record<string, string>} */
  const KIND_LABEL = {
    approval: "approval", token: "token hand", question: "question", stuck: "stuck agent",
    task: "task", escalated: "untaken task", proposal: "proposal", message: "message", held: "held from agents",
  };

  /** @type {{navigate: (patch: object, push: boolean) => Promise<any>}|null} */
  let host = null;

  const ns = {
    /** @type {any} */ data: null,
    rev: -2, at: 0, drawn: "",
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

  /** How long ago, in the words the command prints: 45s, 12m, 2h14m, 3d4h.
   * @param {number} sec */
  function age(sec) {
    sec = Math.max(0, Math.floor(Number(sec) || 0));
    if (sec < 60) return sec + "s";
    const m = Math.floor(sec / 60);
    if (m < 60) return m + "m";
    const hr = Math.floor(m / 60);
    if (hr < 24) return hr + "h" + String(m % 60).padStart(2, "0") + "m";
    return Math.floor(hr / 24) + "d" + (hr % 24) + "h";
  }

  /** What the list says about itself, in one line. @param {any} d */
  function summaryLine(d) {
    return d.count ? String(d.summary || "") : "Nothing waits for a person on any machine.";
  }

  /**
   * One command, as text: the verb and the whole line, where it is typed. Nothing here runs it.
   * @param {any} c @param {string} machine
   */
  function command(c, machine) {
    const row = h("li", "need-cmd");
    row.appendChild(h("span", "need-do", String(c.do) + ":"));
    const code = h("code", "cmd", String(c.run));
    row.appendChild(code);
    row.appendChild(h("span", "muted small", " on " + machine));
    return row;
  }

  /** @param {any} it */
  function item(it) {
    const li = h("li", "need");
    const head = h("div", "need-head");
    const a = h("span", "need-age", age(it.age_seconds));
    a.dataset.age = String(Math.max(0, Math.floor(Number(it.age_seconds) || 0)));
    a.dataset.at = String(Date.now());
    a.title = "how long it has waited";
    head.appendChild(a);
    head.appendChild(h("span", "chip need-kind", KIND_LABEL[it.kind] || String(it.kind)));
    head.appendChild(h("span", "need-machine", "on " + String(it.machine)));
    if (it.from) head.appendChild(h("span", "muted", "from " + String(it.from)));
    if (it.held) head.appendChild(h("span", "chip", "held from agents"));
    if (it.prio === "urgent") head.appendChild(h("span", "chip need-urgent", "urgent"));
    li.appendChild(head);
    li.appendChild(h("div", "need-subject", String(it.subject)));
    if (Array.isArray(it.choices) && it.choices.length) li.appendChild(h("div", "muted small", "choices: " + it.choices.map(String).join(", ")));
    const thread = String(it.thread || it.id || "");
    const meta = h("div", "need-meta muted small");
    meta.appendChild(document.createTextNode("thread " + thread + " "));
    if (it.kind !== "held" && /^[A-Za-z0-9_-]{1,64}$/.test(thread)) {
      const open = /** @type {HTMLButtonElement} */ (h("button", "link", "read it here"));
      open.type = "button";
      open.addEventListener("click", () => host && host.navigate({ view: "", thread }, true));
      meta.appendChild(open);
    }
    li.appendChild(meta);
    const cmds = h("ul", "need-cmds");
    cmds.setAttribute("aria-label", "commands to type in a terminal on " + String(it.machine));
    for (const c of it.commands || []) cmds.appendChild(command(c, String(it.machine)));
    li.appendChild(cmds);
    return li;
  }

  /** What identifies the list as drawn: a change in it redraws; a change of age only updates the labels,
   * so a command the person is selecting is not rebuilt under them. @param {any} d */
  function signature(d) {
    return JSON.stringify([d.count, d.clipped || 0, (d.items || []).map((/** @type {any} */ it) => [it.id, it.kind, it.machine, it.subject, it.held])]);
  }

  function render() {
    const d = ns.data;
    if (!d) return;
    $("needs-summary").textContent = summaryLine(d);
    $("n-needs").textContent = String(d.count || 0);
    const sig = signature(d);
    if (sig === ns.drawn) {
      tickAges();
      return;
    }
    ns.drawn = sig;
    const list = $("needs-list");
    empty(list);
    for (const it of d.items || []) list.appendChild(item(it));
    $("needs-empty").hidden = !!d.count;
    const more = $("needs-more");
    more.hidden = !d.clipped;
    more.textContent = d.clipped ? d.clipped + " more are not listed: only the oldest " + (d.items || []).length + " are." : "";
    const ms = $("needs-machines");
    ms.textContent = (d.machines || []).length ? "Looked at: " + d.machines.map(String).join(", ") + "." : "";
  }

  /** The ages move on between requests: update the labels in place. */
  function tickAges() {
    for (const e of /** @type {NodeListOf<HTMLElement>} */ ($("needs-list").querySelectorAll(".need-age"))) {
      const base = Number(e.dataset.age), at = Number(e.dataset.at);
      if (Number.isFinite(base) && Number.isFinite(at)) e.textContent = age(base + (Date.now() - at) / 1000);
    }
  }

  /**
   * Asks for the list when the board moved or a minute passed, and draws it.
   * @param {number} rev the board's revision
   * @param {{force?: boolean}} [o]
   */
  async function refresh(rev, o) {
    const force = !!(o && o.force);
    const due = force || !ns.data || rev !== ns.rev || Date.now() - ns.at > REFETCH_MS;
    if (due) {
      const r = await fetch("api/needs", { credentials: "same-origin", cache: "no-store" });
      if (!r.ok) throw new Error("api/needs: " + r.status);
      ns.data = await r.json();
      ns.rev = rev;
      ns.at = Date.now();
    }
    render();
  }

  /** @param {{navigate: (patch: object, push: boolean) => Promise<any>}} api */
  function init(api) {
    host = api;
  }

  root.AVNeeds = { init, refresh, age, signature };
})(globalThis);
