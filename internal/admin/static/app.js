// xvserv-admin page. Every value coming from the server is inserted as text
// (textContent), never as HTML.
"use strict";

const RACES = ["Human (m)", "Human (f)", "Saiyan (m)", "Saiyan (f)", "Namekian", "Frieza race", "Majin (m)", "Majin (f)"];
const REFRESH_MS = 5000;

const $ = (id) => document.getElementById(id);
let limits = { title: 64, message: 1000 };
let timer = null;

// The session token is kept for this tab only and sent in a header: unlike
// a cookie, the browser never sends it anywhere by itself.
const TOKEN_KEY = "xvadmin";
let token = null;
try { token = sessionStorage.getItem(TOKEN_KEY); } catch (_) { /* no storage: log in again after a reload */ }

function setToken(t) {
  token = t;
  try {
    if (t) sessionStorage.setItem(TOKEN_KEY, t);
    else sessionStorage.removeItem(TOKEN_KEY);
  } catch (_) { /* kept in memory only */ }
}

function el(tag, props, ...children) {
  const e = document.createElement(tag);
  if (props) {
    for (const [k, v] of Object.entries(props)) {
      if (k === "class") e.className = v;
      else if (k === "text") e.textContent = v;
      else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
      else e.setAttribute(k, v);
    }
  }
  for (const c of children) if (c != null) e.append(c);
  return e;
}

async function api(method, path, body) {
  const opts = { method, headers: {}, credentials: "omit" };
  if (token) opts.headers["Authorization"] = "Bearer " + token;
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const r = await fetch(path, opts);
  let data = null;
  try { data = await r.json(); } catch (_) { /* empty answer */ }
  if (r.status === 401 && path !== "/api/login") {
    setToken(null);
    showLogin();
    throw new Error("log-in needed");
  }
  if (!r.ok) throw new Error((data && data.error) || r.statusText);
  return data;
}

function fmtDate(ms) {
  return new Date(ms).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

function setStatus(node, msg, ok) {
  node.textContent = msg;
  node.className = "status " + (ok ? "ok" : "err");
}

// --- log-in ---

function showLogin() {
  clearInterval(timer);
  timer = null;
  $("app").hidden = true;
  $("login").hidden = false;
  $("password").focus();
}

function showApp() {
  $("login").hidden = true;
  $("app").hidden = false;
  refresh();
  clearInterval(timer);
  timer = setInterval(refresh, REFRESH_MS);
}

$("login-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  $("login-error").textContent = "";
  try {
    const r = await api("POST", "/api/login", { password: $("password").value });
    setToken(r.token);
    $("password").value = "";
    showApp();
  } catch (e) {
    $("login-error").textContent = e.message;
  }
});

$("logout").addEventListener("click", async () => {
  try { await api("POST", "/api/logout", {}); } catch (_) { /* already out */ }
  setToken(null);
  showLogin();
});

// --- state ---

async function refresh() {
  let st;
  try {
    st = await api("GET", "/api/state");
  } catch (e) {
    $("updated").textContent = "Update failed: " + e.message;
    return;
  }
  limits = st.limits;
  renderStats(st);
  renderHalls(st.halls);
  renderPatrol(st.patrol);
  renderNews(st.news);
  renderGifts(st.gifts, st.items, st.accounts);
  updateCounters();
  $("updated").textContent = "Updated " + new Date().toLocaleTimeString();
}

function renderStats(st) {
  const sum = (f) => st.halls.reduce((n, h) => n + f(h), 0);
  $("s-players").textContent = sum((h) => h.players.length);
  $("s-parties").textContent = sum((h) => h.parties);
  $("s-rooms").textContent = sum((h) => h.rooms);
  $("s-patrol").textContent = st.patrol.length;
  $("s-accounts").textContent = st.accounts.length;
}

function codeChip(code) {
  return el("span", { class: "code", text: code || "unknown" });
}

function renderHalls(halls) {
  const root = $("halls");
  root.replaceChildren();
  for (const h of halls) {
    const n = h.players.length;
    const fill = el("div");
    fill.style.width = h.max ? Math.min(100, (100 * n) / h.max) + "%" : "0";
    const card = el("article", { class: "hall" + (n ? "" : " empty") },
      el("div", { class: "hall-head" },
        el("strong", { text: "Hall " + h.aid }),
        el("span", { text: h.max ? `${n} / ${h.max}` : String(n) })),
      el("div", { class: "bar", role: "img", "aria-label": `${n} of ${h.max} places taken` }, fill),
      el("div", { class: "hall-meta", text: `${h.parties} part${h.parties === 1 ? "y" : "ies"} · ${h.rooms} room${h.rooms === 1 ? "" : "s"}` }));
    if (n) {
      const ul = el("ul", { class: "players" });
      for (const p of h.players) ul.append(el("li", null, el("span", { text: p.name }), codeChip(p.code)));
      card.append(ul);
    }
    root.append(card);
  }
}

function renderPatrol(list) {
  const tb = $("patrol");
  tb.replaceChildren();
  if (!list.length) {
    tb.append(el("tr", null, el("td", { class: "empty", colspan: "10", text: "No avatar is lent at the moment." })));
    return;
  }
  for (const a of list) {
    const num = (v) => el("td", { class: "num", text: String(v) });
    tb.append(el("tr", null,
      el("td", { text: a.name }),
      el("td", null, codeChip(a.code)),
      el("td", { text: RACES[a.race] || "?" }),
      num(a.level || "?"),
      el("td", { text: a.since ? fmtDate(a.since) : "nothing to collect" }),
      num(a.battles), num(a.wins), num(a.quests), num(a.successes), num(a.thanks)));
  }
}

function renderNews(news) {
  const ul = $("news");
  ul.replaceChildren();
  if (!news.length) {
    ul.append(el("li", { class: "empty", text: "No announcement." }));
    return;
  }
  for (const n of news) {
    const body = el("div", { class: "body" },
      el("div", { class: "title", text: n.title }),
      el("div", { class: "text", text: n.message }));
    let side;
    if (n.id) {
      body.append(el("div", { class: "meta", text: "Published " + fmtDate(n.at) }));
      side = el("button", {
        class: "danger small", text: "Delete", type: "button",
        onclick: () => deleteNews(n.id, n.title),
      });
    } else {
      const when = [n.begin && "from " + n.begin, n.end && "until " + n.end].filter(Boolean).join(" ");
      if (when) body.append(el("div", { class: "meta", text: when }));
      side = el("span", { class: "tag", text: "xvserver.json", title: "Set in the configuration file: edit it there" });
    }
    ul.append(el("li", null, body, side));
  }
}

function renderGifts(gifts, items, accounts) {
  const ul = $("gifts");
  ul.replaceChildren();
  if (!gifts.length) ul.append(el("li", { class: "empty", text: "No system gift waiting." }));
  for (const g of gifts) {
    ul.append(el("li", null,
      el("div", { class: "body" },
        el("div", { class: "title", text: `Type ${g.type} · item ${g.item} · ×${g.count}` }),
        el("div", { class: "meta", text: `Sent ${fmtDate(g.sent_at)} · waiting in ${g.waiting} box${g.waiting === 1 ? "" : "es"}` })),
      el("button", {
        class: "danger small", text: "Withdraw", type: "button",
        onclick: () => cancelGift(g.id),
      })));
  }

  const chips = $("items");
  chips.replaceChildren();
  $("items-row").hidden = !items.length;
  for (const it of items) {
    chips.append(el("button", {
      type: "button", text: `${it.type}:${it.item}`, title: `Type ${it.type}, item ${it.item}`,
      onclick: () => { $("gift-type").value = it.type; $("gift-item").value = it.item; },
    }));
  }

  const dl = $("accounts");
  dl.replaceChildren();
  for (const a of accounts) dl.append(el("option", { value: a.code, label: a.names.join(", ") }));
}

// --- announcements ---

function updateCounters() {
  $("news-title-count").textContent = `${[...$("news-title").value].length} / ${limits.title}`;
  $("news-message-count").textContent = `${[...$("news-message").value].length} / ${limits.message}`;
}
$("news-title").addEventListener("input", updateCounters);
$("news-message").addEventListener("input", updateCounters);

$("news-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const btn = ev.submitter;
  btn.disabled = true;
  try {
    await api("POST", "/api/news", { title: $("news-title").value, message: $("news-message").value });
    $("news-title").value = "";
    $("news-message").value = "";
    setStatus($("news-status"), "Published.", true);
    refresh();
  } catch (e) {
    setStatus($("news-status"), e.message, false);
  } finally {
    btn.disabled = false;
  }
});

async function deleteNews(id, title) {
  if (!confirm(`Delete the announcement "${title}"?`)) return;
  try {
    await api("POST", "/api/news/delete", { id });
    setStatus($("news-status"), "Deleted.", true);
    refresh();
  } catch (e) {
    setStatus($("news-status"), e.message, false);
  }
}

// --- system gifts ---

for (const r of document.querySelectorAll('input[name="to"]')) {
  r.addEventListener("change", () => {
    const one = document.querySelector('input[name="to"]:checked').value === "one";
    $("gift-account-row").hidden = !one;
    $("gift-account").required = one;
  });
}

$("gift-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const one = document.querySelector('input[name="to"]:checked').value === "one";
  const to = one ? $("gift-account").value.trim() : "all";
  const type = Number($("gift-type").value), item = Number($("gift-item").value), count = Number($("gift-count").value);
  const who = one ? "account " + to : "every account";
  if (!confirm(`Send type ${type}, item ${item}, ×${count} to ${who}?`)) return;
  const btn = ev.submitter;
  btn.disabled = true;
  try {
    const r = await api("POST", "/api/gifts", { to, type, item, count });
    setStatus($("gift-status"), `Sent to ${r.accounts} account${r.accounts === 1 ? "" : "s"}.`, true);
    refresh();
  } catch (e) {
    setStatus($("gift-status"), e.message, false);
  } finally {
    btn.disabled = false;
  }
});

async function cancelGift(id) {
  if (!confirm("Withdraw this gift from every box it is still waiting in?")) return;
  try {
    const r = await api("POST", "/api/gifts/cancel", { id });
    setStatus($("gift-status"), `Withdrawn from ${r.removed} box${r.removed === 1 ? "" : "es"}.`, true);
    refresh();
  } catch (e) {
    setStatus($("gift-status"), e.message, false);
  }
}

// --- start: open the page if a session is still valid ---

if (token) api("GET", "/api/state").then(showApp, () => showLogin());
else showLogin();
