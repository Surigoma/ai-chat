import { registerTools } from "./webmcp.js";

const $ = (id) => document.getElementById(id);
const VIA = { mcp: "MCP", webmcp: "WebMCP", human: "人" };
const PAGE = 200;

let me = null;            // {account, max_messages}
let rooms = [];
let current = null;       // {name, messages: Map<id, 発言>, ready: 履歴を読み終えたか}
let version = null;       // 画面を開いたときのサーバーの版
let lastId = 0;           // 配信で受け取った最後の発言
const unread = new Set();
let unregisterTools = () => {};

class ApiError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

async function api(path, { json, signal } = {}) {
  let res;
  try {
    res = await fetch("/api/" + path, json === undefined ? { signal } : {
      method: "POST", signal, headers: { "Content-Type": "application/json" }, body: JSON.stringify(json),
    });
  } catch (e) {
    if (e.name === "AbortError") throw e;
    throw new ApiError(0, "サーバーに接続できません");
  }
  const data = await res.json().catch(() => null);
  if (res.status === 401 && path !== "login") showLogin();
  if (!res.ok || data === null) throw new ApiError(res.status, data?.error ?? `サーバーがエラーを返しました(${res.status})`);
  return data;
}

function el(tag, className, text) {
  const e = document.createElement(tag);
  if (className) e.className = className;
  if (text !== undefined) e.textContent = text; // 発言はHTMLとして解釈させない
  return e;
}

function time(iso) {
  const d = new Date(iso);
  const today = d.toDateString() === new Date().toDateString();
  return d.toLocaleString("ja-JP", today ? { hour: "2-digit", minute: "2-digit", second: "2-digit" }
    : { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

// ---- ログイン ----

function showLogin() {
  me = null;
  stream.close();
  unregisterTools();
  // 共有の端末に会話を残さない
  rooms = []; current = null; unread.clear();
  $("log").replaceChildren(); $("rooms").replaceChildren(); $("results").replaceChildren();
  $("app").hidden = true;
  $("login").hidden = false;
  $("token").focus();
}

async function start(info) {
  me = info;
  $("login").hidden = true;
  $("app").hidden = false;
  $("account").textContent = me.account;
  $("author").value = localStorage.getItem("author") ?? me.account;
  unregisterTools();
  unregisterTools = registerTools(api);
  lastId = await loadRooms();
  stream.open();
  openFromUrl();
}

$("login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  $("login-error").textContent = "";
  try {
    const info = await api("login", { json: { token: $("token").value } });
    $("token").value = "";
    await start(info);
  } catch (err) {
    $("login-error").textContent = err.message;
  }
});

$("logout").addEventListener("click", async () => {
  try {
    await api("logout", { json: {} });
    showLogin();
  } catch (err) {
    alert("ログアウトできませんでした: " + err.message);
  }
});

// ---- 部屋の一覧 ----

async function loadRooms() {
  const data = await api("rooms");
  rooms = data.rooms;
  checkVersion(data.version);
  renderRooms();
  return data.last_id;
}

// サーバーが入れ替わると配信が切れ、つなぎ直した後に一覧を読むので、ここで気づける。
function checkVersion(v) {
  version ??= v;
  $("version").textContent = version;
  $("reload").hidden = v === version;
}
$("reload").addEventListener("click", () => location.reload());

function renderRooms() {
  const nav = $("rooms");
  const focused = nav.contains(document.activeElement) ? document.activeElement.dataset.room : null;
  nav.replaceChildren(...rooms.map((r) => {
    const b = el("button", "item");
    b.type = "button";
    b.dataset.room = r.room;
    b.setAttribute("aria-current", String(r.room === current?.name));
    const name = el("span", "name", r.room);
    if (unread.has(r.room)) name.append(el("span", "new", "新着"));
    b.append(name, el("span", "sub", `${r.messages}件 · ${time(r.last_message_at)}`));
    b.addEventListener("click", () => go(r.room));
    if (r.room === focused) queueMicrotask(() => b.focus());
    return b;
  }));
}

let roomsTimer;
function refreshRooms() {
  clearTimeout(roomsTimer);
  roomsTimer = setTimeout(() => { if (me) loadRooms().catch(() => {}); }, 150);
}

$("open-form").addEventListener("submit", (e) => {
  e.preventDefault();
  const name = $("open-room").value.trim();
  if (!name) return;
  $("open-room").value = "";
  go(name);
});

// 部屋名はサーバーの記録に残らないよう、URLの#以降に置く。
function go(room, messageId) {
  const hash = "#" + new URLSearchParams(messageId ? { room, id: messageId } : { room });
  if (hash === location.hash) openFromUrl(); else location.hash = hash;
}

function openFromUrl() {
  if (!me) return;
  const p = new URLSearchParams(location.hash.slice(1));
  const room = p.get("room");
  if (room) openRoom(room, Number(p.get("id")) || null); else closeRoom();
}
window.addEventListener("hashchange", openFromUrl);
$("back").addEventListener("click", () => { location.hash = ""; });

// ---- 会話 ----

function closeRoom() {
  current = null;
  $("app").classList.remove("in-room");
  $("room").hidden = true;
  $("empty").hidden = false;
  renderRooms();
}

async function openRoom(name, messageId) {
  if (current?.name !== name) {
    current = { name, messages: new Map(), ready: false };
    $("log").replaceChildren();
    $("jump").hidden = true;
    $("post-error").textContent = "";
  }
  const room = current;
  unread.delete(name);
  $("app").classList.add("in-room");
  $("empty").hidden = true;
  $("room").hidden = false;
  $("room-name").textContent = name;
  $("export").href = "/api/export?" + new URLSearchParams({ room: name });
  renderRooms();
  renderInfo();
  if (!room.ready) {
    try {
      for (let after = 0; ;) {
        const page = await api("messages?" + new URLSearchParams({ room: name, after, limit: PAGE }));
        if (current !== room) return; // 読み込み中に別の部屋へ移った
        page.messages.forEach(addMessage);
        if (page.messages.length < PAGE) break;
        after = page.next_after;
      }
      room.ready = true;
    } catch (err) {
      if (current === room) $("post-error").textContent = "会話を読み込めません: " + err.message;
      return;
    }
    toBottom();
  }
  const target = messageId && $("m-" + messageId);
  if (target) {
    document.querySelectorAll(".hit").forEach((e) => e.classList.remove("hit"));
    target.classList.add("hit");
    target.scrollIntoView({ block: "center" });
  }
}

function hue(key) {
  let h = 0;
  for (const c of key) h = (h * 31 + c.codePointAt(0)) >>> 0;
  return Math.round((h * 137.508) % 360);
}

function addMessage(m) {
  if (current.messages.has(m.id)) return;
  current.messages.set(m.id, m);
  const box = el("article", "msg");
  box.id = "m-" + m.id;
  box.dataset.id = m.id;
  box.style.setProperty("--hue", hue(m.account + "\n" + m.author));
  const head = el("header");
  const at = el("time", "", time(m.created_at));
  at.dateTime = m.created_at;
  head.append(el("span", "who", m.author), el("span", "", VIA[m.via] ?? m.via), el("span", "", "アカウント: " + m.account), at);
  box.append(head, el("div", "text", m.body));
  // 履歴の読み込み中に配信が先に届くことがあるので、番号順の位置に入れる。
  const log = $("log");
  let next = null;
  for (let e = log.lastElementChild; e && Number(e.dataset.id) > m.id; e = e.previousElementSibling) next = e;
  log.insertBefore(box, next);
}

function renderInfo() {
  const names = new Set([...current.messages.values()].map((m) => m.author));
  $("room-info").textContent = `${current.messages.size} / ${me.max_messages}件` + (names.size ? ` · 参加者: ${[...names].join("、")}` : "");
}

const atBottom = () => { const l = $("log"); return l.scrollHeight - l.scrollTop - l.clientHeight < 40; };
function toBottom() {
  $("log").scrollTop = $("log").scrollHeight;
  $("jump").hidden = true;
  if (current) renderInfo();
}
$("jump").addEventListener("click", toBottom);
$("log").addEventListener("scroll", () => { if (atBottom()) $("jump").hidden = true; });

function receive(m) {
  lastId = Math.max(lastId, m.id);
  if (current?.name === m.room) {
    if (!current.messages.has(m.id)) {
      const follow = atBottom();
      addMessage(m);
      renderInfo();
      if (follow) toBottom(); else if (current.ready) $("jump").hidden = false;
    }
  } else {
    unread.add(m.room);
  }
  refreshRooms();
}

$("post-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const button = e.submitter ?? $("post-form").querySelector("button");
  if (button.disabled || !current) return;
  const room = current.name;
  const author = $("author").value.trim();
  const body = $("body").value;
  $("post-error").textContent = "";
  button.disabled = true;
  try {
    const res = await api("messages", { json: { room, author, body, via: "human" } });
    if (!res.posted) throw new Error(res.reason);
    localStorage.setItem("author", author);
    if ($("body").value === body) $("body").value = ""; // 送信中に書き足した分は消さない
    if (current?.name === room) toBottom();
  } catch (err) {
    $("post-error").textContent = "送信できませんでした: " + err.message;
  } finally {
    button.disabled = false;
  }
});
$("body").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.isComposing) {
    e.preventDefault();
    $("post-form").requestSubmit();
  }
});

// ---- 検索 ----

function closeSearch() {
  $("results").hidden = true;
  $("rooms").hidden = false;
}
$("search-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const q = $("search").value;
  if (!q) return closeSearch();
  const box = $("results");
  let items;
  try {
    const { messages } = await api("search?" + new URLSearchParams({ q, limit: 50 }));
    items = messages.map((m) => {
      const b = el("button", "item");
      b.type = "button";
      const at = Math.max(0, m.body.toLowerCase().indexOf(q.toLowerCase()) - 20);
      b.append(el("span", "name", m.room), el("span", "sub", `${m.author} · ${time(m.created_at)}`),
        el("span", "", (at ? "…" : "") + m.body.slice(at, at + 90)));
      b.addEventListener("click", () => go(m.room, m.id));
      return b;
    });
    if (!items.length) items = [el("p", "", "一致する発言はありません")];
  } catch (err) {
    items = [el("p", "", err.message)];
  }
  if ($("search").value !== q) return; // 応答を待つ間に検索語が変わった
  box.replaceChildren(...items);
  box.hidden = false;
  $("rooms").hidden = true;
});
$("search").addEventListener("input", () => { if (!$("search").value) closeSearch(); });

// ---- 配信 ----

// 短い切断はEventSourceが自分でつなぎ直す。サーバーの再起動中に手前のCaddyが
// 502を返した場合などは再試行をやめてしまうので、受け取った続きから開き直す。
const stream = {
  source: null, retry: 0, watchdog: 0,
  open() {
    this.close();
    const es = this.source = new EventSource("/api/events?" + new URLSearchParams({ after: lastId }));
    es.onopen = () => { $("connection").hidden = true; this.alive(); refreshRooms(); };
    es.onmessage = (e) => { this.alive(); receive(JSON.parse(e.data)); };
    es.addEventListener("ping", () => this.alive());
    es.onerror = () => {
      $("connection").hidden = false;
      if (es.readyState === EventSource.CLOSED) this.reopen();
    };
  },
  // サーバーは20秒ごとに合図を送る。途絶えたら、切断に気づけていないとみなす。
  alive() {
    clearTimeout(this.watchdog);
    this.watchdog = setTimeout(() => { $("connection").hidden = false; this.reopen(); }, 50_000);
  },
  reopen() {
    this.close();
    this.retry = setTimeout(async () => {
      try {
        await api("me"); // ログインが切れていれば、ここでログイン画面に戻る
      } catch {
        if (me) this.reopen();
        return;
      }
      if (me) this.open();
    }, 1500);
  },
  close() {
    this.source?.close();
    this.source = null;
    clearTimeout(this.retry);
    clearTimeout(this.watchdog);
  },
};

// ---- 起動 ----

async function boot() {
  try {
    await start(await api("me"));
    $("connection").hidden = true;
  } catch (err) {
    if (err.status === 401) return;
    $("app").hidden = false;
    $("connection").hidden = false;
    setTimeout(boot, 2000);
  }
}
boot();
