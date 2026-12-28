// index.htmlが付けた版をそのまま渡し、古いwebmcp.jsが使われないようにする。
const { registerTools } = await import("./webmcp.js" + new URL(import.meta.url).search);

const $ = (id) => document.getElementById(id);
const VIA = { mcp: "MCP", webmcp: "WebMCP", human: "人", system: "自動" };
const KIND = { envelope: "封筒", poll: "投票" };
const PAGE = 200;

let me = null;            // {account, max_messages}
let rooms = [];
let current = null;       // {name, messages: Map<id, 発言>, ready: 履歴を読み終えたか}
let version = null;       // 画面を開いたときのサーバーの版
let lastId = 0;           // 配信で受け取った最後の発言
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
  rooms = []; current = null; forgetRead();
  $("log").replaceChildren(); $("rooms").replaceChildren(); $("results").replaceChildren();
  sent.clear();
  setReply(null);
  localStorage.removeItem("careful");
  leftMarks().forEach(([key]) => localStorage.removeItem(key));
  clearImages();
  closeViewer();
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
  if (!me) return data.last_id; // 待つ間にログアウトした。部屋名を端末に残さない
  rooms = data.rooms;
  recallRead(data.last_id);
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
    if (isNew(r)) name.append(el("span", "new", "新着"));
    b.append(name, el("span", "sub", `${r.messages}件 · ${time(r.last_message_at)}`));
    b.addEventListener("click", () => go(r.room));
    if (r.room === focused) queueMicrotask(() => b.focus());
    return b;
  }));
}

// どこまで読んだかを部屋ごとに端末へ残し、画面を閉じていた間に届いた発言にも新着を付ける。
// 記録のない部屋は、この端末で最初に開いたときの最後の発言(base)まで読んだとみなす。初めて
// 開いたときに全部の部屋が新着になるのを防ぎ、その後にできた部屋には新着が付く。
const READ = "read";
let read = null;          // {base, upTo: Map<部屋名, 読んだ最後の発言の番号>}
const readUpTo = (room) => read.upTo.get(room) ?? read.base;

// 自分が画面から書いた発言で終わっている部屋は、ほかの端末で読んだとみなす。
const isOwn = (m) => m.via === "human" && m.account === me.account;
// 開いている部屋の新しい発言は、会話のほうの「新着あり」で知らせる。
const isNew = (r) => r.room !== current?.name && !r.last_own && r.last_id > readUpTo(r.room);

// 端末に残した所を読む。ほかのタブで読み進めた分も合わせ、戻ることはない。
function mergeRead() {
  const saved = store.get(READ);
  if (saved.account !== me.account || !Array.isArray(saved.upTo)) return null;
  if (read) for (const [room, id] of saved.upTo) if (id > readUpTo(room)) read.upTo.set(room, id);
  return saved;
}
function recallRead(last) {
  if (read) return;
  const saved = mergeRead();
  // 番号が戻っていたら、サーバーの記録が作り直されている。
  read = saved && saved.base <= last ? { base: saved.base, upTo: new Map(saved.upTo) } : { base: last, upTo: new Map() };
  for (const room of read.upTo.keys()) if (!rooms.some((r) => r.room === room)) read.upTo.delete(room);
  saveRead();
}
function saveRead() { store.set(READ, { account: me.account, base: read.base, upTo: [...read.upTo] }); }
function forgetRead() {
  read = null;
  localStorage.removeItem(READ);
}

// 開いている部屋を、出ている最後の発言まで読んだことにする。画面が裏にある間と、
// 上のほうを読み返している間に届いた発言は、見るまで読んだことにしない。
function markRead() {
  if (!read || !current?.ready || !pinned || document.hidden) return;
  const id = Number($("log").lastElementChild?.dataset.id);
  if (!(id > readUpTo(current.name))) return;
  mergeRead();
  read.upTo.set(current.name, id);
  saveRead();
}
document.addEventListener("visibilitychange", markRead);
addEventListener("storage", (e) => {
  if (!read || (e.key !== READ && e.key !== null)) return;
  if (e.newValue === null) { // ほかのタブでログアウトした。こちらが書き戻さないよう、すぐに確かめる
    api("me").catch(() => {});
    return;
  }
  mergeRead();
  renderRooms();
});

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
  $("app").classList.add("in-room");
  $("empty").hidden = true;
  $("room").hidden = false;
  $("room-name").textContent = name;
  $("export").href = "/api/export?" + new URLSearchParams({ room: name });
  renderRooms();
  renderInfo();
  renderReply();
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
      // 読み込み中に配信が先に届くと、番号を数えたときに前の封筒がまだないことがある。
      refreshNumbers();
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
  head.append(el("span", "who", m.author), el("span", "", VIA[m.via] ?? m.via));
  if (m.via !== "system") head.append(el("span", "", "アカウント: " + m.account));
  head.append(at, replyButton(m, head));
  box.append(head);
  if (m.reply) box.append(quoted(m));
  if (m.kind === "result") {
    box.classList.add("result");
    box.append(resultCard(m));
  } else {
    if (m.body) box.append(el("div", "text", m.body));
    if (m.images) box.append(pictures(m));
    if (m.kind === "answer") box.classList.add("answer");
    if (m.seal) box.append(el("div", "card"));
  }
  // 履歴の読み込み中に配信が先に届くことがあるので、番号順の位置に入れる。
  const log = $("log");
  let next = null;
  for (let e = log.lastElementChild; e && Number(e.dataset.id) > m.id; e = e.previousElementSibling) next = e;
  log.insertBefore(box, next);
  if (!next) moveReplyStop(box.querySelector(".reply"));
  if (m.seal) renderSeal(m.id);
  if (m.ref) renderSeal(m.ref);
}

// ---- 返信と引用 ----

const MAX_QUOTE = 200;
let replying = null;      // 返信先。{m: 発言, quote: 選んだ文}。部屋を移っても残し、戻ったら続けられる

// 引用できるのは、その発言の本文にある文だけ。読み返せる自分の伏せた回答などを選んでいても使わない。
function selectedQuote(m) {
  const s = getSelection();
  if (!s.rangeCount || s.isCollapsed) return "";
  const range = s.getRangeAt(0);
  for (const text of $("m-" + m.id).querySelectorAll(".text")) {
    if (!range.intersectsNode(text)) continue;
    // 選択が発言の外まで伸びていたら、この発言の中だけにする。
    const part = document.createRange();
    part.selectNodeContents(text);
    if (range.compareBoundaryPoints(Range.START_TO_START, part) > 0) part.setStart(range.startContainer, range.startOffset);
    if (range.compareBoundaryPoints(Range.END_TO_END, part) < 0) part.setEnd(range.endContainer, range.endOffset);
    const quote = [...part.toString().trim()].slice(0, MAX_QUOTE).join("").trim();
    if (quote && m.body.includes(quote)) return quote;
  }
  return "";
}

function replyButton(m, head) {
  const b = el("button", "reply", "返信");
  b.type = "button";
  b.tabIndex = -1;
  b.title = "この発言に返信する。文を選んでから押すと、その文を引用する";
  // 同じ名前のボタンが並ぶので、誰のいつの発言かを読み上げに添える。
  head.id = "h-" + m.id;
  b.setAttribute("aria-describedby", head.id);
  let quote = ""; // 押すと選択が消えるブラウザがあるので、押し始めたときに覚える
  b.addEventListener("pointerdown", () => { quote = selectedQuote(m); });
  b.addEventListener("click", (e) => {
    setReply({ m, quote: (e.detail && quote) || selectedQuote(m) }); // キーボードで押すとdetailは0
    $("body").focus();
  });
  return b;
}

// 発言の数だけTabを押さずに済むよう、Tabで止まる返信ボタンは1つにし、上下の矢印で移る。
function moveReplyStop(button) {
  const old = $("log").querySelector('.reply[tabindex="0"]');
  if (old && old === document.activeElement) return;
  setReplyStop(button);
}
function setReplyStop(button) {
  $("log").querySelectorAll('.reply[tabindex="0"]').forEach((b) => { b.tabIndex = -1; });
  button.tabIndex = 0;
}
$("log").addEventListener("focusin", (e) => { if (e.target.matches(".reply")) setReplyStop(e.target); });
$("log").addEventListener("keydown", (e) => {
  if (!e.target.matches(".reply") || !["ArrowUp", "ArrowDown", "Home", "End"].includes(e.key)) return;
  if (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
  e.preventDefault();
  const all = [...$("log").querySelectorAll(".reply")];
  const at = all.indexOf(e.target);
  const to = { ArrowUp: at - 1, ArrowDown: at + 1, Home: 0, End: all.length - 1 }[e.key];
  if (!all[to]) return;
  all[to].focus({ preventScroll: true });
  all[to].closest(".msg").scrollIntoView({ block: "nearest" });
});

// 返信先を示す行。選ぶと元の発言へ移り、ブラウザの「戻る」でこの発言に戻れる。
function quoted(m) {
  const b = el("button", "quoted");
  b.type = "button";
  b.style.setProperty("--hue", hue(m.reply.account + "\n" + m.reply.author));
  b.append(el("span", "who", m.reply.author), el("span", "", "への返信"), el("span", "words", m.reply.text));
  b.title = "元の発言へ移る";
  b.addEventListener("click", () => {
    history.replaceState(null, "", "#" + new URLSearchParams({ room: m.room, id: m.id }));
    go(m.room, m.reply.id);
    $("m-" + m.reply.id)?.querySelector(".reply").focus({ preventScroll: true });
  });
  return b;
}

function setReply(to) {
  replying = to;
  if (to && composeKind() !== "message") setComposeKind("message"); // 封筒と投票では返信できない
  renderReply();
}

// 今の部屋で書いている発言の返信先。
const replyTarget = () => composeKind() === "message" && replying?.m.room === current?.name ? replying : null;

function renderReply() {
  const to = replyTarget();
  $("reply").hidden = !to;
  if (!to) { $("body").removeAttribute("aria-describedby"); return; }
  const { m, quote } = to;
  const alt = m.images?.map((x) => x.alt).find(Boolean);
  $("reply-who").textContent = m.author + "への返信";
  $("reply-text").textContent = quote || m.body.slice(0, MAX_QUOTE) || (alt ? "画像: " + alt : "画像");
  const open = m.seal && !sealState(m.id).result;
  $("reply-note").textContent = !open ? ""
    : `${KIND[m.kind]}への${m.kind === "poll" ? "投票" : "回答"}にはなりません。書いた内容は、送るとすぐ全員に見えます`;
  $("body").setAttribute("aria-describedby", "reply-to reply-note");
}
$("reply-cancel").addEventListener("click", () => {
  setReply(null);
  $("body").focus();
});

// ---- 画像を見る ----

// 絵は必ず<img>で出す。SVGも<img>の中では、スクリプトも外部の読み込みも動かない。
function pictures(m) {
  const box = el("div", "pics");
  const [maxW, maxH] = m.images.length > 1 ? [240, 200] : [420, 360]; // 何枚もあるときは小さく並べる
  m.images.forEach((info, i) => {
    const scale = Math.min(1, maxW / info.width, maxH / info.height);
    const width = Math.round(info.width * scale), height = Math.round(info.height * scale);
    const svg = info.type === "svg";
    const show = (guarded) => {
      const img = el("img");
      img.width = info.width;
      img.height = info.height;
      // 読み込む前から場所を取り、末尾への追従や読み返しの位置がずれないようにする。
      img.style.width = width + "px";
      img.alt = info.alt || `${m.author}が貼った画像`;
      const url = `/api/images/${m.id}/${i + 1}`;
      const b = el("button", "pic");
      b.type = "button";
      b.title = info.alt || "拡大する";
      b.addEventListener("click", () => { if (img.src) openViewer({ src: img.src, name: img.alt, ...info, heavy: "" }); });
      if (guarded) {
        const blank = el("span", "blank");
        blank.style.width = width + "px";
        blank.style.aspectRatio = `${info.width} / ${info.height}`;
        b.append(blank);
        drawWhenNear(b, {
          room: m.room,
          draw: () => new Promise((done) => {
            img.addEventListener("load", done);
            img.addEventListener("error", done);
            img.src = url;
            blank.replaceWith(img);
          }),
          skip: () => { b.replaceWith(tap()); if (pinned) toBottom(); },
        });
      } else {
        img.loading = "lazy";
        img.src = url;
        b.append(img);
      }
      return b;
    };
    // 重めの絵は、押した人の画面でだけ描く。<img>を作らないので、押すまで読み込みもしない。
    const tap = () => tapToShow(info, width, height, () => show(false));
    box.append(info.heavy || (svg && isCareful(m.room)) ? tap() : show(svg));
  });
  return box;
}

function tapToShow(info, width, height, show) {
  return tapFrame(info, width, height, (b) => {
    const shown = show();
    b.replaceWith(shown);
    shown.focus({ preventScroll: true }); // キーボードの位置を失わせず、読み上げには絵の説明を読ませる
  });
}

function tapFrame(info, width, height, onTap) {
  const b = el("button", "pic tap");
  b.type = "button";
  // 押した後の絵と同じ場所を取る。細長い絵の枠は、文字が読める幅まで広げ、高さは絵に合わせる。
  if (width >= 200) {
    b.style.width = width + "px";
    b.style.aspectRatio = `${info.width} / ${info.height}`;
  } else {
    b.style.minHeight = height + "px";
  }
  if (info.alt) b.append(el("span", "alt", info.alt));
  b.append(el("strong", "", "タップして表示"), el("span", "why", info.heavy ? "描くのに時間がかかるかもしれない絵です" : "この部屋で画面が止まったので、描かずにいます"));
  b.addEventListener("click", () => onTap(b));
  return b;
}

// サーバーの見積もりから漏れた重い絵で画面が止まっても、開き直せば部屋に戻れるようにする。
// SVGは近づいたものから1枚ずつ描き、読み込む前に印を残して、描き終わったら消す。描いて
// いるあいだは、画面が更新されるたびに印も新しくする。画面が止まると印も止まるので、
// 開き直した画面はそれを見て、その部屋のSVGを1日のあいだ「タップして表示」にする。
const DAY = 24 * 60 * 60 * 1000;
const STUCK = 2000; // 画面がこの間更新されなければ、止まったとみなす
const MARK = "drawing:";
const myMark = MARK + Math.random().toString(36).slice(2); // ほかの画面の印と混ぜない
const store = {
  get(key) { try { return JSON.parse(localStorage.getItem(key)) ?? {}; } catch { return {}; } },
  set(key, value) { try { localStorage.setItem(key, JSON.stringify(value)); } catch { /* 残せなくても表示はできる */ } },
};
const pause = (ms) => new Promise((done) => setTimeout(done, ms));
const frame = () => new Promise(requestAnimationFrame);

function isCareful(room) { return Date.now() - (store.get("careful")[room] ?? 0) < DAY; }
function beCareful(room) {
  const recent = Object.entries(store.get("careful")).filter(([, at]) => Date.now() - at < DAY);
  store.set("careful", { ...Object.fromEntries(recent), [room]: Date.now() });
}

function leftMarks() {
  return Object.keys(localStorage).filter((key) => key.startsWith(MARK)).map((key) => [key, localStorage.getItem(key)]);
}
// ほかの画面が描いている途中の印なら、待つあいだに新しくなるか消える。
const checked = (async () => {
  const left = leftMarks();
  if (!left.length) return;
  await pause(STUCK);
  for (const [key, mark] of left) {
    if (localStorage.getItem(key) !== mark) continue;
    const { room, at } = store.get(key);
    if (room && Date.now() - at < DAY) beCareful(room);
    localStorage.removeItem(key);
  }
})();

let drawing = null; // 描いている部屋と、最後に画面が更新された時刻 {room, beat, marked}
function setMark() {
  if (document.hidden) return; // 裏の画面では描かれない
  drawing.marked = Date.now();
  store.set(myMark, { room: drawing.room, at: drawing.marked });
}
function beat() {
  if (drawing) {
    if (Date.now() - drawing.beat > STUCK) beCareful(drawing.room); // 自然に戻っても、次からは押すまで描かない
    drawing.beat = Date.now();
    if (drawing.beat - drawing.marked > STUCK / 4) setMark();
  }
  if (drawingQueue) requestAnimationFrame(beat);
}
// 裏に回った画面は更新されないので、印を消す。止まったまま閉じられたときは残す。
function leave() {
  if (drawing && Date.now() - drawing.beat < STUCK) localStorage.removeItem(myMark);
}
function comeBack() {
  if (!drawing || document.hidden) return;
  drawing.beat = Date.now();
  setMark();
}
addEventListener("pagehide", leave);
addEventListener("pageshow", comeBack);
document.addEventListener("visibilitychange", () => { if (document.hidden) leave(); else comeBack(); });

const waiting = new WeakMap(); // 近づくのを待っている絵
const queue = [];
const near = new IntersectionObserver((entries) => {
  for (const { isIntersecting, target } of entries) {
    if (!isIntersecting) continue;
    near.unobserve(target);
    queue.push([target, waiting.get(target)]);
  }
  drawQueue();
}, { root: $("log"), rootMargin: "300px 0px" });

function drawWhenNear(target, job) {
  waiting.set(target, job);
  near.observe(target);
}

let drawingQueue = false;
async function drawQueue() {
  if (drawingQueue) return;
  drawingQueue = true;
  await checked;
  requestAnimationFrame(beat);
  while (queue.length) {
    const [target, job] = queue.shift();
    if (!target.isConnected) continue; // 別の部屋へ移った
    if (isCareful(job.room)) { job.skip(); continue; }
    drawing = { room: job.room, beat: Date.now(), marked: 0 };
    setMark();
    // 印と枠が出てから読み込む。SVGは、読み込みが終わる前から画面を止めることがある。
    await frame();
    await frame();
    await Promise.race([job.draw(), pause(10000)]);
    for (let i = 0; i < 5; i++) await frame(); // 読み込んだ後に描かれる
    drawing = null;
    localStorage.removeItem(myMark);
  }
  drawingQueue = false;
}

// 大きく見せる。heavyがあれば、中でもう一度押されるまで描かない。noteは送る前の見本に添える説明。
function openViewer({ src, name, width, height, alt, heavy, note }) {
  const big = $("viewer-image");
  big.width = width;
  big.height = height;
  big.alt = name;
  big.hidden = Boolean(heavy);
  const draw = () => { big.src = src; big.hidden = false; };
  if (heavy) {
    const scale = Math.min(1, 280 / width, 210 / height);
    $("viewer-tap").replaceChildren(tapFrame({ width, height, heavy }, Math.round(width * scale), Math.round(height * scale), (b) => {
      draw();
      b.remove();
      $("viewer-close").focus();
    }));
  } else {
    draw();
  }
  $("viewer-alt").textContent = [note, alt].filter(Boolean).join("\n");
  $("viewer").showModal();
}
function closeViewer() {
  if ($("viewer").open) $("viewer").close();
}
$("viewer").addEventListener("close", () => {
  $("viewer-image").removeAttribute("src");
  $("viewer-tap").replaceChildren();
});
$("viewer").addEventListener("click", (e) => { if (!e.target.closest(".tap")) closeViewer(); });

// ---- 封筒と投票 ----

// 回答と結果は別の発言として届くので、届くたびに問いの側の表示を作り直す。
function sealState(id) {
  const answers = [];
  let result = null;
  for (const m of current.messages.values()) {
    if (m.ref !== id) continue;
    if (m.kind === "answer") answers.push(m);
    if (m.kind === "result") result = m;
  }
  return { answers, result };
}

// 部屋の上限に数える発言か。サーバーの countedSQL と同じにする。
const counted = (m) => m.via !== "system" && m.kind !== "answer";

// 封筒や投票が、部屋の中で何番目か。idは全部屋の通し番号なので、表示にはこちらを使う。
function ordinal(m) {
  let n = 0;
  for (const x of current.messages.values()) if (x.kind === m.kind && x.id <= m.id) n++;
  return n;
}

function deadlineText(seal) {
  return "締め切り " + time(seal.deadline);
}

// 枠と回答欄は一度だけ作り、回答が届くたびに作り直すのは状態の行だけにする。
// 書いている途中の回答欄を作り直すと、カーソルが飛び、日本語の変換も途切れるため。
const drafts = new Map(); // 回答欄を作り直すとき(名前を変えたときなど)のための書きかけ
// この画面から送った回答。サーバーへの問い合わせを待たずに、送った直後から読み返せるようにする。
const sent = new Map();
const sentKey = (id, author) => id + "\n" + author;

function linkButton(text, onClick) {
  const b = el("button", "link", text);
  b.type = "button";
  b.addEventListener("click", onClick);
  return b;
}

function renderSeal(id) {
  const m = current?.messages.get(id);
  const card = m?.seal && $("m-" + id)?.querySelector(".card");
  if (!card) return;
  const { seal } = m;
  const poll = m.kind === "poll";
  const unit = poll ? "投票" : "回答";
  if (!card.firstChild) {
    const label = el("div", "label");
    label.append(el("span", "badge", `${KIND[m.kind]}${ordinal(m)}`));
    label.append(el("span", "", seal.needed ? `${seal.needed}人の${unit}がそろうと公開` : "締め切りで公開"));
    label.append(el("span", "", deadlineText(seal)));
    card.append(label);
    if (poll) {
      const ol = el("ol");
      seal.options.forEach((o) => ol.append(el("li", "", o)));
      card.append(ol);
    }
    const error = el("p", "error");
    error.setAttribute("role", "alert");
    card.append(el("div", "status"), el("div", "actions"), error);
  }
  card.querySelector(".badge").textContent = `${KIND[m.kind]}${ordinal(m)}`;
  // 番号は、履歴を読み終えたときなどに変わることがある。
  card.querySelector("textarea")?.setAttribute("aria-label", `封筒${ordinal(m)}への回答`);
  const { answers, result } = sealState(id);
  const names = answers.map((a) => a.author);
  card.querySelector(".status").textContent = `${unit}済み ${answers.length}${seal.needed ? " / " + seal.needed : ""}人` + (names.length ? `: ${names.join("、")}` : "");

  const author = $("author").value.trim();
  const mine = answers.some((a) => a.account === me.account && a.author === author);
  const expired = new Date(seal.deadline) <= new Date();
  const mode = result ? "result" : expired ? "expired" : mine ? "mine\n" + author : "open";
  if (card.dataset.mode === mode) return;
  card.dataset.mode = mode;
  const error = card.querySelector(".error");
  error.textContent = "";
  const parts = [];
  if (result) {
    parts.push(linkButton("公開した結果を見る ↓", () => go(m.room, result.id)));
  } else if (expired) {
    parts.push(el("div", "", "締め切りを過ぎました。まもなく公開します"));
  } else {
    if (mine) {
      parts.push(el("div", "", `${author}として${unit}済みです。中身は公開まで、あなたのアカウントにだけ見えます`));
      parts.push(ownEntry(id, author, m));
    } else if (poll) {
      const row = el("div", "row");
      seal.options.forEach((o, i) => {
        const b = el("button", "", `${i + 1}. ${o}`);
        b.type = "button";
        b.addEventListener("click", () => sealAction(b, error, `seals/${id}/vote`, { author: $("author").value.trim(), choice: i + 1, via: "human" }));
        row.append(b);
      });
      parts.push(row);
    } else {
      const text = el("textarea");
      text.rows = 2;
      text.maxLength = 20000;
      text.placeholder = "回答(公開まで誰にも見えません。後から直せません)";
      text.setAttribute("aria-label", `封筒${ordinal(m)}への回答`);
      text.value = drafts.get(id) ?? "";
      text.addEventListener("input", () => drafts.set(id, text.value));
      const send = el("button", "primary", "伏せて回答する");
      send.type = "button";
      send.addEventListener("click", () => {
        if (!text.value.trim()) { error.textContent = "回答を書いてください"; return; }
        sealAction(send, error, `seals/${id}/answer`, { author: $("author").value.trim(), body: text.value, via: "human" });
      });
      const row = el("div", "row");
      row.append(send);
      parts.push(text, row);
    }
    if (m.account === me.account) {
      const close = el("button", "", "今すぐ締め切って公開する");
      close.type = "button";
      close.addEventListener("click", () => {
        const n = sealState(id).answers.length;
        if (confirm(`${KIND[m.kind]}${ordinal(m)}を締め切り、届いた${n}人分を公開しますか?`)) sealAction(close, error, `seals/${id}/close`, {});
      });
      const row = el("div", "row");
      row.append(close);
      parts.push(row);
    }
  }
  card.querySelector(".actions").replaceChildren(...parts);
}

// ownEntry は、自分の回答を読み返す枠を作る。この画面から送ったものはすぐに出し、
// なければサーバーに問い合わせる。ほかの人の回答はサーバーが返さない。
function ownEntry(id, author, m) {
  const unit = m.kind === "poll" ? "投票" : "回答";
  const box = el("div", "entry");
  const fill = (...parts) => {
    // 枠が伸びても、末尾を見ていた人は末尾に置いたままにする。
    const follow = box.isConnected && pinned;
    box.replaceChildren(el("div", "label", "あなたの" + unit), ...parts);
    if (follow) toBottom();
  };
  const show = (e) => fill(el("div", "text", m.kind === "poll" ? `${e.choice}. ${m.seal.options[e.choice - 1]}` : e.body));
  const load = async () => {
    fill(el("div", "", "読み込んでいます…"));
    try {
      const e = (await api(`seals/${id}`)).mine.find((x) => x.author === author);
      if (!e) throw new Error("見つかりません");
      show(e);
    } catch {
      fill(el("div", "", "読み込めませんでした"), linkButton("読み込み直す", load));
    }
  };
  const e = sent.get(sentKey(id, author));
  if (e) show(e); else load();
  return box;
}

// サーバーの理由はAIにも向けて「選択肢(options)」のように項目名を添えている。画面では外す。
const plain = (message) => message.replace(/\([a-z_]+(\[\d+\])?\)/g, "");

async function sealAction(button, error, path, json) {
  if ("author" in json && !json.author) { error.textContent = "下の欄に自分の名前を入れてください"; return; }
  button.disabled = true;
  error.textContent = "";
  // 回答したことの配信は、送信の応答より先に届くことがある。
  const key = json.author && sentKey(path.split("/")[1], json.author);
  if (key) sent.set(key, json);
  try {
    const res = await api(path, { json });
    if (res.posted === false || res.reason) throw new Error(res.reason);
    drafts.delete(Number(path.split("/")[1]));
    if (json.author) localStorage.setItem("author", json.author);
  } catch (err) {
    button.disabled = false;
    const id = Number(path.split("/")[1]);
    const card = $("m-" + id)?.querySelector(".card");
    // 同じ名前の回答がもう届いているなら、出しているのは断られた方かもしれないので、記録から読み直す。
    const answered = key && card?.dataset.mode?.startsWith("mine");
    if (key) sent.delete(key);
    if (answered) {
      delete card.dataset.mode;
      renderSeal(id);
      if (err.status === 0) return; // 応答が届かなかっただけで、回答は受け付けられている
    }
    error.textContent = "送れませんでした: " + plain(err.message);
  }
}

function resultCard(m) {
  const r = m.result;
  const parent = current.messages.get(m.ref);
  const card = el("div", "card");
  const label = el("div", "label");
  const kind = r.tally ? "投票" : "封筒";
  const badge = el("span", "badge", `${kind}${parent ? ordinal(parent) : ""}の結果`);
  badge.dataset.kind = kind;
  label.append(badge);
  const why = { all: "人数がそろいました", deadline: "締め切りになりました", early: "早めに締め切りました" }[r.reason] ?? r.reason;
  label.append(el("span", "", why));
  label.append(linkButton("問いを見る ↑", () => go(m.room, m.ref)));
  card.append(label);
  if (parent) card.append(el("div", "text", parent.body));
  if (r.tally) {
    const total = r.entries.length || 1;
    const options = parent?.seal?.options ?? r.tally.map((_, i) => `選択肢${i + 1}`);
    options.forEach((o, i) => {
      const who = r.entries.filter((e) => e.choice === i + 1).map((e) => `${e.author}(${e.account})`);
      const row = el("div", "entry");
      row.append(el("div", "", `${i + 1}. ${o}: ${r.tally[i]}票`));
      const bar = el("div", "bar");
      bar.style.width = `${(r.tally[i] / total) * 100}%`;
      row.append(bar);
      if (who.length) row.append(el("div", "label", who.join("、")));
      card.append(row);
    });
  } else if (!r.entries.length) {
    card.append(el("div", "", "回答はありませんでした"));
  } else {
    for (const e of r.entries) {
      const row = el("div", "entry");
      const who = el("div", "label");
      who.append(el("span", "who", e.author), el("span", "", VIA[e.via] ?? e.via), el("span", "", "アカウント: " + e.account));
      row.append(who, el("div", "text", e.body));
      card.append(row);
    }
  }
  return card;
}

function refreshNumbers() {
  for (const m of current.messages.values()) {
    if (m.seal) renderSeal(m.id);
    const parent = m.kind === "result" && current.messages.get(m.ref);
    const badge = parent && $("m-" + m.id)?.querySelector(".badge");
    if (badge) badge.textContent = `${badge.dataset.kind}${ordinal(parent)}の結果`;
  }
}

// 名前を変えると「回答済み」の判定が変わる。
$("author").addEventListener("change", () => {
  if (!current) return;
  for (const m of current.messages.values()) if (m.seal) renderSeal(m.id);
});

function renderInfo() {
  const all = [...current.messages.values()];
  const names = new Set(all.filter((m) => m.via !== "system").map((m) => m.author));
  $("room-info").textContent = `${all.filter(counted).length} / ${me.max_messages}件` + (names.size ? ` · 参加者: ${[...names].join("、")}` : "");
}

// 末尾を見ているか。発言欄が伸びると会話欄は縮み、その後では分からないので、動いたときに覚えておく。
let pinned = true;
let lastTop = 0;
const atBottom = () => { const l = $("log"); return l.scrollHeight - l.scrollTop - l.clientHeight < 40; };
function toBottom() {
  $("log").scrollTop = $("log").scrollHeight;
  pinned = true;
  lastTop = $("log").scrollTop;
  $("jump").hidden = true;
  if (current) renderInfo();
  markRead();
}
$("jump").addEventListener("click", toBottom);
$("log").addEventListener("scroll", () => {
  // 欄の高さが続けて変わると、末尾へ動かした知らせが、次に縮んだ後で届く。それを
  // 人が動かしたと取り違えないよう、上へ動いたときだけ追従をやめる。
  const top = $("log").scrollTop;
  if (atBottom()) pinned = true;
  else if (top < lastTop - 1) pinned = false;
  lastTop = top;
  if (pinned) $("jump").hidden = true;
  markRead();
});
// 画像や投票の欄を開いたり、スマホのキーボードが出たりしても、末尾を見ていた人は末尾に置く。
new ResizeObserver(() => { if (current && pinned) toBottom(); }).observe($("log"));

function receive(m) {
  lastId = Math.max(lastId, m.id);
  if (current?.name === m.room) {
    if (!current.messages.has(m.id)) {
      const follow = pinned;
      addMessage(m);
      renderInfo();
      if (follow) toBottom(); else if (current.ready) $("jump").hidden = false;
    }
  }
  // 一覧の件数と順番はその場で直し、少し後にサーバーの値で確かめる。
  const i = rooms.findIndex((r) => r.room === m.room);
  if (i >= 0 && rooms[i].last_id < m.id) {
    const [r] = rooms.splice(i, 1);
    if (counted(m)) r.messages++;
    r.last_message_at = m.created_at;
    r.last_id = m.id;
    r.last_own = isOwn(m);
    rooms.unshift(r);
    renderRooms();
  }
  refreshRooms();
}

// ---- 画像を添える ----

const MAX_IMAGES = 4;
const MAX_IMAGE_BYTES = 3 << 20;
const MAX_IMAGE_SIDE = 2048;
let images = [];          // 添える画像。{svg か blob, url: 見本のURL, width, height, alt, heavy}
let preparing = 0;        // 縮めている途中の画像の数

const imageError = (message) => { $("post-error").textContent = message; };
const PREPARING = "画像を準備しています。少し待ってから送ってください";
function prepared() {
  preparing--;
  if (!preparing && $("post-error").textContent === PREPARING) imageError("");
}

function renderImages() {
  // 封筒と投票には添えられない。選んだ画像は、発言に戻したときのために残す。
  $("images").hidden = !images.length || composeKind() !== "message";
  $("images").replaceChildren(...images.map((item, i) => {
    const li = el("li");
    // 小さな見本を選ぶと、送る前に大きく確かめられる。重めの絵は小さな見本も描かず、大きく見るときだけ描く。
    const sample = el("button", "sample");
    sample.type = "button";
    if (item.heavy) {
      sample.textContent = "見る";
    } else {
      const img = el("img");
      img.src = item.url;
      img.alt = "";
      sample.append(img);
    }
    sample.setAttribute("aria-label", `画像${i + 1}を大きく見る`);
    sample.title = "送る前に大きく見る";
    sample.addEventListener("click", () => openViewer({
      src: item.url, name: item.alt || `添える画像${i + 1}`, width: item.width, height: item.height, alt: item.alt,
      note: "送る前の見本です" + (item.heavy ? "。見る人には「タップして表示」と出ます" : ""),
    }));
    const alt = el("input");
    alt.maxLength = 300;
    alt.value = item.alt;
    alt.placeholder = "絵の説明(任意)";
    alt.setAttribute("aria-label", `画像${i + 1}の説明`);
    alt.addEventListener("input", () => { item.alt = alt.value; });
    // 発言は消せないので、説明の途中のEnterでは送らない。
    alt.addEventListener("keydown", (e) => { if (e.key === "Enter") e.preventDefault(); });
    const remove = el("button", "", "外す");
    remove.type = "button";
    remove.setAttribute("aria-label", `画像${i + 1}を外す`);
    remove.addEventListener("click", () => dropImages([item]));
    li.append(sample, alt, remove);
    if (item.heavy) {
      const note = el("details", "note");
      note.append(el("summary", "", "見る人には「タップして表示」と出ます"), item.heavy);
      li.append(note);
    }
    return li;
  }));
}

function dropImages(items) {
  items.forEach((item) => URL.revokeObjectURL(item.url));
  images = images.filter((x) => !items.includes(x));
  renderImages();
}
function clearImages() { dropImages(images); }

function checkRoom() {
  if (images.length >= MAX_IMAGES) throw new Error(`画像は1つの発言に${MAX_IMAGES}枚までです`);
}

function addImage(item, preview = item.blob) {
  checkRoom();
  item.url = URL.createObjectURL(preview);
  item.alt = "";
  images.push(item);
  renderImages();
}

// 貼れるSVGかをサーバーに確かめ、貼ったときと同じ見た目を見本に出す。
async function addSVG(svg) {
  checkRoom();
  const checked = await api("images/check", { json: { svg } });
  addImage({ svg, heavy: checked.heavy, width: checked.width, height: checked.height }, svgBlob(checked));
}
const svgBlob = (checked) => new Blob([checked.svg], { type: "image/svg+xml" });

function loadImage(url) {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error("画像として読めません"));
    img.src = url;
  });
}

// 写真や画像を、画面の側で縮めて書き直す。向きは画素に反映され、撮影場所などの
// 情報はこの時点で消えるので、サーバーにも送られない。
async function shrink(file) {
  const url = URL.createObjectURL(file);
  try {
    const img = await loadImage(url);
    const encode = (side, type, quality) => {
      const scale = Math.min(1, side / Math.max(img.naturalWidth, img.naturalHeight));
      const canvas = el("canvas");
      canvas.width = Math.max(1, Math.round(img.naturalWidth * scale));
      canvas.height = Math.max(1, Math.round(img.naturalHeight * scale));
      const g = canvas.getContext("2d");
      if (type === "image/jpeg") { // JPEGは透明を持てず、そのままだと黒くなる
        g.fillStyle = "#fff";
        g.fillRect(0, 0, canvas.width, canvas.height);
      }
      g.drawImage(img, 0, 0, canvas.width, canvas.height);
      return new Promise((resolve) => canvas.toBlob((blob) => resolve({ blob, width: canvas.width, height: canvas.height }), type, quality));
    };
    // 線画や透明を保てるPNGを優先し、大きすぎるときと写真はJPEGにする。
    const tries = [[MAX_IMAGE_SIDE, "image/jpeg", 0.9], [MAX_IMAGE_SIDE, "image/jpeg", 0.75], [1280, "image/jpeg", 0.75]];
    if (file.type !== "image/jpeg") tries.unshift([MAX_IMAGE_SIDE, "image/png"]);
    for (const t of tries) {
      const made = await encode(...t);
      if (made.blob && made.blob.size <= MAX_IMAGE_BYTES) return made;
    }
    throw new Error("画像を縮められません");
  } finally {
    URL.revokeObjectURL(url);
  }
}

async function addFiles(files) {
  imageError("");
  for (const file of files) {
    preparing++;
    try {
      if (file.type === "image/svg+xml") await addSVG(await file.text());
      else addImage(await shrink(file));
    } catch (err) {
      imageError(`${file.name || "画像"}を添えられません: ${err.message}`);
    } finally {
      prepared();
    }
  }
}

$("pick-image").addEventListener("click", () => $("image-file").click());
$("image-file").addEventListener("change", () => {
  const files = [...$("image-file").files];
  $("image-file").value = ""; // 同じ画像を選び直せるようにする
  addFiles(files);
});
function showSVG(open) {
  $("svg-fields").hidden = !open;
  $("write-svg").setAttribute("aria-expanded", String(open));
}
$("write-svg").addEventListener("click", () => {
  showSVG($("svg-fields").hidden);
  if (!$("svg-fields").hidden) $("svg").focus();
});
$("add-svg").addEventListener("click", async () => {
  imageError("");
  const svg = $("svg").value.trim();
  if (!svg) return imageError("SVGのコードを書いてください");
  $("add-svg").disabled = true;
  preparing++;
  try {
    await addSVG(svg);
    if ($("svg").value.trim() === svg) $("svg").value = "";
  } catch (err) {
    imageError("絵を添えられません: " + plain(err.message));
  } finally {
    prepared();
    $("add-svg").disabled = false;
  }
});
// 添えずに、書いた絵を大きく確かめる。欄はそのままなので、直してまた見られる。
$("preview-svg").addEventListener("click", async () => {
  imageError("");
  const svg = $("svg").value.trim();
  if (!svg) return imageError("SVGのコードを書いてください");
  $("preview-svg").disabled = true;
  try {
    const checked = await api("images/check", { json: { svg } });
    if (!me || $("viewer").open) return; // 確かめる間に、ログアウトしたか別の絵を開いた
    const url = URL.createObjectURL(svgBlob(checked));
    openViewer({
      src: url, name: "書いた絵の見本", width: checked.width, height: checked.height, heavy: checked.heavy,
      note: "まだ添えていない絵の見本です" + (checked.heavy ? "。見る人にも、はじめは「タップして表示」と出ます。" + checked.heavy : ""),
    });
    $("viewer").addEventListener("close", () => URL.revokeObjectURL(url), { once: true });
  } catch (err) {
    imageError("プレビューを出せません: " + plain(err.message));
  } finally {
    $("preview-svg").disabled = false;
  }
});
const imageFiles = (data) => composeKind() !== "message" ? [] : [...(data?.files ?? [])].filter((f) => f.type.startsWith("image/"));
$("body").addEventListener("paste", (e) => {
  const files = imageFiles(e.clipboardData);
  // 表計算などは文字と一緒に画像も載せるので、文字があれば文字を貼る。
  if (!files.length || e.clipboardData.types.includes("text/plain")) return;
  e.preventDefault();
  addFiles(files);
});
$("room").addEventListener("dragover", (e) => { if (e.dataTransfer.types.includes("Files")) e.preventDefault(); });
$("room").addEventListener("drop", (e) => {
  if (!e.dataTransfer.types.includes("Files")) return;
  e.preventDefault(); // 外したときに、画面がファイルに置き換わらないようにする
  addFiles(imageFiles(e.dataTransfer));
});

function toBase64(blob) {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(r.result.slice(r.result.indexOf(",") + 1));
    r.onerror = () => reject(new Error("画像を読み込めません"));
    r.readAsDataURL(blob);
  });
}

$("post-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  // Ctrl+Enterではsubmitterがない。種類の列にもボタンがあるので、送信ボタンを名指しする。
  const button = $("post-form").querySelector("button.primary");
  if (button.disabled || !current) return;
  const room = current.name;
  const author = $("author").value.trim();
  const body = $("body").value;
  const kind = composeKind();
  $("post-error").textContent = "";
  const attached = kind === "message" ? images : [];
  const forgotten = kind === "message" && $("svg").value.trim();
  if (forgotten) showSVG(true);
  const problem = preparing ? PREPARING
    : forgotten ? "SVGの欄に、まだ添えていない絵があります。「絵を添える」を押すか、欄を空にしてから送ってください"
    : !body && !attached.length ? (kind === "message" ? "発言を書くか、画像を添えてください" : "問いを書いてください") : "";
  if (problem) { $("post-error").textContent = problem; return; }
  let path = "messages";
  let json = { room, author, body, via: "human" };
  const reply = replyTarget();
  if (reply) { json.reply_to = reply.m.id; json.quote = reply.quote; }
  const needed = Number($("needed").value) || 0;
  const deadline_minutes = Number($("deadline").value);
  if (kind === "envelope") {
    path = "envelopes";
    json = { room, author, question: body, answers: needed, deadline_minutes, via: "human" };
  } else if (kind === "poll") {
    path = "polls";
    const options = $("options").value.split("\n").map((o) => o.trim()).filter(Boolean);
    const dup = options.find((o, i) => options.indexOf(o) !== i);
    const problem = options.length < 2 || options.length > 10 ? `選択肢は1行に1つずつ、2〜10個書いてください(今は${options.length}個)`
      : dup ? `選択肢「${dup}」が重複しています` : "";
    if (problem) { $("post-error").textContent = problem; return; }
    json = { room, author, question: body, options, voters: needed, deadline_minutes, via: "human" };
  }
  button.disabled = true;
  try {
    if (attached.length) {
      json.images = await Promise.all(attached.map(async ({ svg, blob, alt }) => ({ svg, data: blob && await toBase64(blob), alt })));
    }
    const res = await api(path, { json });
    if (!res.posted) throw new Error(res.reason);
    dropImages(attached);
    if (reply && replying === reply) setReply(null);
    localStorage.setItem("author", author);
    if ($("body").value === body) $("body").value = ""; // 送信中に書き足した分は消さない
    if (kind !== "message") {
      // 伏せた問いを続けて開いてしまわないよう、ふつうの発言に戻す。
      $("options").value = "";
      setComposeKind("message");
    }
    if (current?.name === room) toBottom();
  } catch (err) {
    $("post-error").textContent = "送信できませんでした: " + plain(err.message);
  } finally {
    button.disabled = false;
  }
});
const composeKind = () => document.querySelector('input[name="kind"]:checked').value;
function setComposeKind(kind) {
  document.querySelector(`input[name="kind"][value="${kind}"]`).checked = true;
  showComposeKind();
}
function showComposeKind() {
  const kind = composeKind();
  // 隠した欄を無効にしないと、見えない入力のチェックで送信が止まる。
  $("seal-fields").hidden = $("seal-fields").disabled = kind === "message";
  $("options").hidden = $("options").disabled = kind !== "poll";
  $("attach").hidden = kind !== "message";
  renderImages();
  renderReply();
  if (kind !== "message") showSVG(false);
  $("needed").value = ""; // 封筒と投票で人数の意味が違うので、前の値を持ち越さない
  $("needed").required = kind === "envelope";
  $("needed").min = kind === "envelope" ? 2 : 1;
  $("needed").max = kind === "envelope" ? 50 : 100;
  $("needed-label").textContent = kind === "poll" ? "投票する人数(任意)" : "回答する人数";
  $("body").placeholder = kind === "message" ? "発言(Ctrl+Enterで送信)" : `${kind === "poll" ? "投票" : "封筒"}の問い(Ctrl+Enterで送信)`;
}
document.querySelectorAll('input[name="kind"]').forEach((r) => r.addEventListener("change", showComposeKind));
// 新着ボタンを、高さの変わる発言欄の上に置く。
new ResizeObserver(() => $("room").style.setProperty("--form-h", $("post-form").offsetHeight + "px")).observe($("post-form"));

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
      const found = (s) => s.toLowerCase().indexOf(q.toLowerCase());
      // 本文になければ、画像の説明で見つかっている。
      const alts = (m.images ?? []).map((x) => x.alt).filter(Boolean).join("、");
      const text = found(m.body) < 0 && alts ? `画像: ${alts}` : m.body;
      const at = Math.max(0, found(text) - 20);
      b.append(el("span", "name", m.room), el("span", "sub", `${m.author}${m.reply ? `(${m.reply.author}への返信)` : ""} · ${time(m.created_at)}`),
        el("span", "", (at ? "…" : "") + text.slice(at, at + 90)));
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
