/* =====================================================================
   Realm 转发 · 面板脚本（原生 JS，无依赖）
   - 所有数据只通过 api(method, path, body) 获取
   - 来自服务器的文字一律经 html`` 模板转义后插入
   ===================================================================== */
'use strict';

/* ---------- 1. 小工具 ---------- */
const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
const mainEl = () => document.getElementById('main');

const ESC_MAP = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
function esc(v) { return String(v == null ? '' : v).replace(/[&<>"']/g, (c) => ESC_MAP[c]); }

class Raw { constructor(s) { this.s = s; } toString() { return this.s; } }
const raw = (s) => new Raw(String(s));
function part(v) {
  if (v == null || v === false || v === true) return '';
  if (v instanceof Raw) return v.s;
  if (Array.isArray(v)) return v.map(part).join('');
  return esc(v);
}
/** 模板：${} 内的值默认转义，只有 raw() / html`` 产物原样插入 */
function html(strings, ...vals) {
  let out = strings[0];
  for (let i = 0; i < vals.length; i++) out += part(vals[i]) + strings[i + 1];
  return new Raw(out);
}
/** 生成属性串：true → 布尔属性，空值省略 */
function attrs(o) {
  let s = '';
  for (const [k, v] of Object.entries(o)) {
    if (v == null || v === false || (v === '' && k !== 'value')) continue;
    s += v === true ? ` ${k}` : ` ${k}="${esc(v)}"`;
  }
  return raw(s);
}
function setHTML(el, frag) {
  if (!el) return;
  el.innerHTML = part(frag);
  applyDynamic(el);
}
/** 重画表格时保留横向滚动位置（定时刷新的表格滚到右边后不会跳回去） */
function keepScrollX(el, fn) {
  const xs = el ? $$('.table-wrap', el).map((w) => w.scrollLeft) : [];
  const out = fn();
  if (el && xs.some((x) => x)) $$('.table-wrap', el).forEach((w, i) => { if (xs[i]) w.scrollLeft = xs[i]; });
  return out;
}
/** CSP 不允许 style 属性，进度条宽度在插入后用 JS 设置 */
function applyDynamic(root) {
  $$('[data-pct]', root).forEach((el) => {
    const p = Math.max(0, Math.min(100, Number(el.dataset.pct) || 0));
    el.style.transform = `scaleX(${p / 100})`;
  });
}
const reducedMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;
function safeUrl(u, kind) {
  const s = String(u || '');
  if (kind === 'img') return /^data:image\/(png|jpe?g|gif|webp|svg\+xml);base64,[a-z0-9+/=]+$/i.test(s) ? s : '';
  return /^https?:\/\//i.test(s) ? s : '';
}

/* ---------- 2. 图标（同一套 24px 线性图标） ---------- */
const ICONS = {
  download: '<path d="M12 4v11"/><path d="M7 10l5 5 5-5"/><path d="M5 20h14"/>',
  upload: '<path d="M12 20V9"/><path d="M7 14l5-5 5 5"/><path d="M5 4h14"/>',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M15 9V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h3"/>',
  check: '<path d="M5 12.5l4.5 4.5L19 7.5"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  edit: '<path d="M4 20h4L19 9l-4-4L4 16v4z"/><path d="M13.5 6.5l4 4"/>',
  trash: '<path d="M4 7h16M10 11v6M14 11v6M6 7l1 12a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2l1-12M9 7V4h6v3"/>',
  pause: '<path d="M9 6v12M15 6v12"/>',
  play: '<path d="M8 5.5v13l10-6.5-10-6.5z"/>',
  refresh: '<path d="M20 11a8 8 0 0 0-14.6-4.5M4 4v4h4M4 13a8 8 0 0 0 14.6 4.5M20 20v-4h-4"/>',
  menu: '<path d="M4 7h16M4 12h16M4 17h16"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>',
  logout: '<path d="M15 4h3a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-3M10 8l-4 4 4 4M6 12h10"/>',
  alert: '<path d="M12 4l9 16H3l9-16z"/><path d="M12 10v4M12 17h.01"/>',
  info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/>',
  okCircle: '<circle cx="12" cy="12" r="9"/><path d="M8 12.5l3 3 5-6"/>',
  lock: '<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>',
  ban: '<circle cx="12" cy="12" r="9"/><path d="M5.7 5.7l12.6 12.6"/>',
  pauseCircle: '<circle cx="12" cy="12" r="9"/><path d="M10 9v6M14 9v6"/>',
  search: '<circle cx="11" cy="11" r="6.5"/><path d="M16 16l4 4"/>',
  external: '<path d="M14 4h6v6M20 4l-9 9M18 14v4a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4"/>',
  eye: '<path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z"/><circle cx="12" cy="12" r="3"/>',
  eyeOff: '<path d="M3 3l18 18"/><path d="M10.6 5.6c.5-.1.9-.1 1.4-.1 6 0 9.5 6.5 9.5 6.5a17 17 0 0 1-3.2 4M6.6 6.7C4 8.4 2.5 12 2.5 12S6 18.5 12 18.5c1.6 0 3-.4 4.3-1.1"/><path d="M9.9 9.9a3 3 0 0 0 4.2 4.2"/>',
  arrowDown: '<path d="M12 5v14M6 13l6 6 6-6"/>',
  arrowUp: '<path d="M12 19V5M6 11l6-6 6 6"/>',
  chevronDown: '<path d="M6 9l6 6 6-6"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  route: '<path d="M4 8.5h13l-3.5-3.5M20 15.5H7l3.5 3.5"/>',
  cart: '<path d="M3 4h2.5l2.2 11.5h10.6L20.5 8H6.6"/><circle cx="9" cy="19.5" r="1.3"/><circle cx="17" cy="19.5" r="1.3"/>',
  receipt: '<path d="M6 3h12v18l-3-2-3 2-3-2-3 2V3z"/><path d="M9 8h6M9 12h6"/>',
  activity: '<path d="M3 12h4l3-7 4 14 3-7h4"/>',
  user: '<circle cx="12" cy="8" r="4"/><path d="M4 21c1.5-4 4.5-6 8-6s6.5 2 8 6"/>',
  settings: '<path d="M4 6h9M17 6h3M4 12h3M11 12h9M4 18h11M19 18h1"/><circle cx="15" cy="6" r="2"/><circle cx="9" cy="12" r="2"/><circle cx="17" cy="18" r="2"/>',
  inbox: '<path d="M3 13l3-8h12l3 8v6H3v-6z"/><path d="M3 13h5l1 2h6l1-2h5"/>',
  server: '<rect x="4" y="4" width="16" height="7" rx="1.5"/><rect x="4" y="13" width="16" height="7" rx="1.5"/><path d="M8 7.5h.01M8 16.5h.01"/>',
  globe: '<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 2.6 3.8 5.6 3.8 9s-1.3 6.4-3.8 9c-2.5-2.6-3.8-5.6-3.8-9S9.5 5.6 12 3z"/>',
  chevronRight: '<path d="M9 6l6 6-6 6"/>',
  filter: '<path d="M4 5h16l-6 7.5V18l-4 2v-7.5L4 5z"/>',
  sort: '<path d="M8 9.5l4-4 4 4M8 14.5l4 4 4-4"/>',
  barChart: '<path d="M4 20h16"/><path d="M7 16v-5M12 16V6M17 16v-8"/>',
  toggle: '<rect x="3" y="7" width="18" height="10" rx="5"/><circle cx="16" cy="12" r="2.5"/>',
  send: '<path d="M21 3L3 10.5l7 2.5 2.5 7L21 3z"/><path d="M10 13l4.5-4.5"/>',
};
function icon(name, cls = '') {
  return raw(`<svg class="od-icon${cls ? ' ' + cls : ''}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${ICONS[name] || ''}</svg>`);
}

/* ---------- 3. 格式化（时间一律按香港时间显示） ---------- */
const DTF = new Intl.DateTimeFormat('en-GB', {
  timeZone: 'Asia/Hong_Kong', year: 'numeric', month: '2-digit', day: '2-digit',
  hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
});
function toDate(v) {
  if (v == null || v === '') return null;
  const d = v instanceof Date ? v : new Date(v);
  return isNaN(d.getTime()) ? null : d;
}
function hk(d) {
  const o = {};
  for (const p of DTF.formatToParts(d)) o[p.type] = p.value;
  if (o.hour === '24') o.hour = '00';
  return o;
}
function fmtDate(v) { const d = toDate(v); if (!d) return '—'; const p = hk(d); return `${p.year}-${p.month}-${p.day}`; }
/** 「12-04 15:30」：不带年份的短时间 */
function fmtShortTime(v) { const d = toDate(v); if (!d) return '—'; const p = hk(d); return `${p.month}-${p.day} ${p.hour}:${p.minute}`; }
function fmtDateTime(v) { const d = toDate(v); if (!d) return '—'; const p = hk(d); return `${p.year}-${p.month}-${p.day} ${p.hour}:${p.minute}`; }
function fmtHM(v) { const d = toDate(v); if (!d) return '—'; const p = hk(d); return `${p.hour}:${p.minute}`; }
function fmtClock(v) { const d = toDate(v); if (!d) return '—'; const p = hk(d); return `${p.hour}:${p.minute}:${p.second}`; }
function daysLeft(v) { const d = toDate(v); return d ? Math.ceil((d.getTime() - Date.now()) / 86400000) : null; }
function fmtAgo(v) {
  const d = toDate(v); if (!d) return '—';
  const s = Math.max(0, Math.round((Date.now() - d.getTime()) / 1000));
  if (s < 10) return '刚刚';
  if (s < 60) return `${s} 秒前`;
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`;
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`;
  return `${Math.floor(s / 86400)} 天前`;
}
const trimNum = (n, digits) => String(Number(n.toFixed(digits)));
function scaled(n, units, base) {
  let v = Math.max(0, Number(n) || 0); let i = 0;
  while (v >= base && i < units.length - 1) { v /= base; i++; }
  return `${i === 0 ? Math.round(v) : trimNum(v, v < 10 ? 2 : v < 100 ? 1 : 0)} ${units[i]}`;
}
const fmtBytes = (b) => scaled(b, ['B', 'KB', 'MB', 'GB', 'TB', 'PB'], 1024);
/** 每条规则限速上限（Mbps），与服务器端 maxRateMbps 一致 */
const MAX_RATE = 5000;
const fmtBps = (b) => scaled(b, ['bps', 'Kbps', 'Mbps', 'Gbps', 'Tbps'], 1000);
function fmtYuan(fen) { const n = Math.round(Number(fen) || 0); return '¥' + (n % 100 === 0 ? String(n / 100) : (n / 100).toFixed(2)); }
function fmtYuan2(fen) { return '¥' + ((Number(fen) || 0) / 100).toFixed(2); }
/** 批量价：「数量=每TB元, …」→ [{min_tb, fen_per_tb}, …]；空 = 不打折 */
function parseTiers(text) {
  const tiers = [], seen = new Set();
  for (const part of String(text || '').split(/[,，;；\s]+/).filter(Boolean)) {
    const m = /^(\d+)(?:TB)?[=:：](\d+(?:\.\d{1,2})?)$/i.exec(part);
    if (!m) return { tiers, err: `「${part}」看不懂，格式是 数量=每TB价格，多档用逗号隔开` };
    const n = Number(m[1]), fen = Math.round(parseFloat(m[2]) * 100);
    if (n < 2 || n > 100) return { tiers, err: '起买数量要在 2–100 TB 之间' };
    if (!(fen > 0)) return { tiers, err: '每 TB 价格要大于 0' };
    if (seen.has(n)) return { tiers, err: `${n} TB 写了两次` };
    seen.add(n);
    tiers.push({ min_tb: n, fen_per_tb: fen });
  }
  if (tiers.length > 8) return { tiers, err: '最多 8 档' };
  return { tiers: tiers.sort((a, b) => a.min_tb - b.min_tb), err: '' };
}
const tiersText = (tiers) => (tiers || []).map((t) => `${t.min_tb}=${trimNum(t.fen_per_tb / 100, 2)}`).join(', ');
/** 按流量购买量：0.5–100 TB，0.5 TB 递增 */
const tbOK = (v) => Number.isFinite(v) && v >= 0.5 && v <= 100 && Number.isInteger(v * 2);
/** 买 tb TB 的价格（分），按 GB 计、向上取整到分，与服务器端一致 */
const trafficFen = (tb) => Math.ceil((Math.round(tb * 1024) * fenPerTBFor(tb)) / 1024);
/** 买 tb TB 时每 TB 的价格：够得着的最便宜批量价，不高于原价 */
function fenPerTBFor(tb) {
  const t = (state.me && state.me.traffic) || {};
  let per = Number(t.fen_per_tb) || 0;
  for (const x of t.tiers || []) if (tb >= x.min_tb && x.fen_per_tb < per) per = x.fen_per_tb;
  return per;
}
/** 生效的批量价（比原价便宜的档） */
function cheaperTiers() {
  const t = (state.me && state.me.traffic) || {};
  return (t.tiers || []).filter((x) => x.fen_per_tb < (Number(t.fen_per_tb) || 0));
}
function fmtGB(gb) { const n = Number(gb) || 0; return n <= 0 ? '不限' : n >= 1024 ? `${trimNum(n / 1024, 2)} TB` : `${n} GB`; }
const tbCeil = (gb) => Math.ceil((Number(gb) || 0) / 1024);
const PAY_NAMES = { alipay: '支付宝', wxpay: '微信支付', usdt_trx: 'USDT · TRC20', usdt_bsc: 'USDT · BSC', usdt_pol: 'USDT · Polygon' };
const CHAIN_NAMES = { trx: 'TRC20', bsc: 'BSC', pol: 'Polygon' };
const isUSDT = (t) => /^usdt_/.test(t || '');
const payName = (t) => PAY_NAMES[t] || t || '—';
const payLogo = (t) => PAY_NAMES[t] ? html`<span class="pay-logo pay-logo-${t}" aria-hidden="true"></span>` : '';
const payLabel = (t) => html`<span class="pay-with">${payLogo(t)}${payName(t)}</span>`;
function monthLabel(ym) { const m = /^(\d{4})-(\d{2})$/.exec(ym || ''); return m ? `${Number(m[2])} 月` : '本月'; }
const TARGET_LINE = /^(\[[0-9a-fA-F:.]+\]|[^\s:[\]]+):(\d{1,5})$/;
function targetsError(v) {
  const lines = String(v || '').split('\n').map((x) => x.trim()).filter(Boolean);
  if (!lines.length) return '请至少填一个目标，例如 1.1.1.1:443';
  if (lines.length > 10) return '一条规则最多 10 个目标';
  for (const [i, line] of lines.entries()) {
    const m = TARGET_LINE.exec(line);
    if (!m) return `「${line}」格式不对：要写成 地址:端口，IPv6 写成 [地址]:端口`;
    if (!intIn(m[2], 1, 65535)) return `「${line}」的端口要在 1–65535 之间`;
    if (i > 50) break;
  }
  return '';
}
const ruleTargets = (r) => r.targets || [];
const targetsText = (r) => ruleTargets(r).map((t) => fmtTarget(t.host, t.port)).join('\n');
const BALANCE_NAMES = { rand: '随机', fifo: '从上到下', hash: 'IP 哈希' };
const PP_NAMES = { 0: '关闭', 1: 'v1 (TCP)', 2: 'v2 (TCP)', 3: 'v2 (TCP+UDP)' };
function fmtTarget(host, port) { const h = String(host || ''); return h.includes(':') ? `[${h}]:${port}` : `${h}:${port}`; }
function hkDateInput(v) { const d = toDate(v); if (!d) return ''; const p = hk(d); return `${p.year}-${p.month}-${p.day}`; }

/* ---------- 4. 数据层：唯一的数据入口 ---------- */
async function api(method, path, body) {
  const headers = { 'X-Requested-With': 'realm-panel' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  let res;
  try {
    res = await fetch(path, { method, headers, credentials: 'same-origin', body: body !== undefined ? JSON.stringify(body) : undefined });
  } catch (_) {
    const err = new Error('网络连接失败，请检查网络后重试'); err.status = 0; throw err;
  }
  const text = await res.text();
  let data = null;
  if (text) { try { data = JSON.parse(text); } catch (_) { data = null; } }
  if (!res.ok) {
    const err = new Error((data && data.error) || `请求失败（${res.status}）`);
    err.status = res.status; throw err;
  }
  return data;
}

/* ---------- 5. 全局状态 ---------- */
const state = {
  me: null,
  route: null,
  token: 0,
  cleanups: [],
  navFocus: false,
  expectHash: null,
  returnTo: null,
  rules: [], entries: [], rulesFilter: 'all', rulesRegions: [], rulesPortFrom: '', rulesPortTo: '', rulesViewLoaded: false,
  rulesSel: new Set(), rulesQuery: '', rulesSort: { key: 'port', dir: 'asc' }, rulesMenu: null, rulesList: [], entryHelp: false,
  plans: [], months: [1, 3, 6, 12], payTypes: null, quote: null,
  buy: { planId: null, months: 1, tb: 1, payType: null },
  orders: [],
  mon: null, hist: null, monitorServer: null, monUpdated: null,
  pay: null,
  usersQuery: '', adminUsers: [], adminPlans: [], adminOrders: [], adminOrdersFilter: 'all',
  adminDomains: [], adminServers: [], adminSettings: null,
  adminGroups: [], usersGroup: '', usersSel: new Set(),
};

/* ---------- 6. 通用界面：Toast / 弹窗 / 确认 ---------- */
function topDialog() {
  const open = $$('dialog[open]').filter((d) => !d._closing && !d.classList.contains('is-closing'));
  return open.length ? open[open.length - 1] : null;
}
/** 模态弹窗处于顶层，Toast 要挪进最上层弹窗里才看得见 */
function moveToasts() {
  const host = document.getElementById('toasts');
  if (!host) return;
  const parent = topDialog() || document.body;
  if (host.parentNode !== parent) parent.appendChild(host);
}
function toast(msg, type = 'ok') {
  const host = document.getElementById('toasts');
  if (!host) return;
  moveToasts();
  const el = document.createElement('div');
  el.className = `toast toast-${type}`;
  el.setAttribute('role', type === 'error' ? 'alert' : 'status');
  setHTML(el, html`${icon(type === 'error' ? 'alert' : type === 'info' ? 'info' : 'okCircle')}<p class="toast-msg">${msg}</p>`);
  host.appendChild(el);
  while (host.children.length > 3) host.firstElementChild.remove();
  setTimeout(() => {
    el.classList.add('is-leaving');
    setTimeout(() => el.remove(), reducedMotion() ? 0 : 160);
  }, type === 'error' ? 5200 : 3200);
}

let modalSeq = 0;
function openModal({ title, body, foot, size = '', persistent = false, onClose, returnFocus }) {
  const dlg = document.createElement('dialog');
  const id = `m${++modalSeq}`;
  dlg.className = `modal${size ? ' modal-' + size : ''}`;
  dlg.setAttribute('aria-labelledby', `${id}-t`);
  setHTML(dlg, html`<div class="modal-head"><h2 class="modal-title" id="${id}-t">${title}</h2><button type="button" class="icon-btn modal-x" data-action="modal-close" aria-label="关闭">${icon('close')}</button></div><div class="modal-body">${body}</div>${foot ? html`<div class="modal-foot">${foot}</div>` : ''}`);
  dlg._onClose = onClose;
  dlg._returnFocus = returnFocus || document.activeElement;
  dlg.addEventListener('cancel', (e) => { e.preventDefault(); closeModal(dlg); });
  if (!persistent) dlg.addEventListener('click', (e) => { if (e.target === dlg) closeModal(dlg); });
  document.body.appendChild(dlg);
  dlg.showModal();
  moveToasts();
  requestAnimationFrame(() => {
    const f = dlg.querySelector('[data-autofocus]') ||
      dlg.querySelector('.modal-body input:not([type=hidden]):not([disabled]):not(.vh-input):not([readonly]), .modal-body select:not([disabled])');
    if (f) f.focus();
  });
  return dlg;
}
function closeModal(dlg, opts = {}) {
  if (!dlg || !dlg.open || dlg._closing) return;
  dlg._closing = true;
  const finish = () => {
    dlg.close();
    moveToasts();
    dlg.remove();
    if (typeof dlg._onClose === 'function') { try { dlg._onClose(); } catch (e) { console.error(e); } }
    if (opts.noFocus) return;
    let target = typeof opts.focus === 'function' ? opts.focus() : opts.focus;
    if (!target || !target.isConnected) {
      const rf = typeof dlg._returnFocus === 'function' ? dlg._returnFocus() : dlg._returnFocus;
      target = rf && rf.isConnected ? rf : null;
    }
    if (!target) target = $('#main .page-title, #main .auth-title') || mainEl();
    if (target && typeof target.focus === 'function') target.focus();
  };
  if (reducedMotion()) finish();
  else { dlg.classList.add('is-closing'); setTimeout(finish, 140); }
}
function closeAllModals() { $$('dialog.modal[open]').forEach((d) => closeModal(d, { noFocus: true })); }

/** 确认弹窗；传 onConfirm 时在弹窗内执行，失败会把错误显示在弹窗里 */
function confirmDialog({ title, message, confirmText = '确定', danger = false, onConfirm, focusAfter }) {
  const dlg = openModal({
    title, size: 'sm',
    body: html`<div class="modal-text">${message}</div><div class="alert alert-danger" data-form-error role="alert" hidden></div>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">取消</button><button type="button" class="btn ${danger ? 'btn-danger' : 'btn-primary'}" data-role="confirm" data-autofocus>${confirmText}</button>`,
  });
  const btn = $('[data-role="confirm"]', dlg);
  btn.addEventListener('click', async () => {
    if (!onConfirm) { closeModal(dlg, { focus: focusAfter }); return; }
    try {
      await withBusy(btn, '处理中…', onConfirm);
      closeModal(dlg, { focus: focusAfter });
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(dlg, e.message);
    }
  });
  return dlg;
}

async function withBusy(btn, label, fn) {
  if (!btn) return fn();
  const orig = btn.innerHTML;
  const hadFocus = document.activeElement === btn;
  btn.disabled = true;
  btn.classList.add('is-busy');
  btn.setAttribute('aria-busy', 'true');
  btn.textContent = label;
  try {
    return await fn();
  } finally {
    if (btn.isConnected) {
      btn.disabled = false;
      btn.classList.remove('is-busy');
      btn.removeAttribute('aria-busy');
      btn.innerHTML = orig;
      if (hadFocus && !topDialogBlocks(btn)) btn.focus();
    }
  }
}
function topDialogBlocks(el) { const d = topDialog(); return !!d && !d.contains(el); }

function emptyBlock({ ic = 'inbox', title, text, actions, error = false }) {
  return html`<div class="empty${error ? ' is-error' : ''}"><span class="empty-icon">${icon(ic)}</span><p class="empty-title">${title}</p>${text ? html`<p class="empty-text">${text}</p>` : ''}${actions ? html`<div class="empty-actions">${actions}</div>` : ''}</div>`;
}
function errorBlock(message, action = 'retry') {
  return emptyBlock({
    ic: 'alert', error: true, title: '加载失败', text: message || '请稍后再试。',
    actions: html`<button type="button" class="btn btn-primary" data-action="${action}">${icon('refresh')}重试</button>`,
  });
}
function skeletonRows(n = 4) {
  return html`<div class="sk-rows" aria-hidden="true">${Array.from({ length: n }, () => html`<div class="sk-row"><span class="sk sk-line"></span><span class="sk sk-line sk-w80"></span><span class="sk sk-line sk-w60"></span><span class="sk sk-line sk-w40"></span></div>`)}</div>`;
}
function pageHead(title, sub, actions) {
  return html`<div class="page-head"><div class="page-head-text"><h1 class="page-title" tabindex="-1">${title}</h1>${sub ? html`<p class="page-sub">${sub}</p>` : ''}</div>${actions ? html`<div class="page-actions">${actions}</div>` : ''}</div>`;
}
function skeletonPage(title) {
  return html`<div class="container">${pageHead(title || raw('<span class="sk sk-title"></span>'))}<div class="panel" aria-busy="true"><span class="sr-only">正在加载…</span>${skeletonRows(4)}</div></div>`;
}
function meter(pct, cls = '', label = '') {
  return html`<div class="meter ${cls}" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${Math.round(Math.min(100, pct))}" ${attrs({ 'aria-label': label })}><span class="meter-fill" data-pct="${pct}"></span></div>`;
}
const meterCls = (pct) => (pct >= 100 ? 'is-danger' : pct >= 85 ? 'is-warn' : '');

/* ---------- 7. 表单：字段、校验、提交 ---------- */
function fieldError(id) { return html`<p class="field-error" id="${id}-err" hidden></p>`; }
function formErrorBox() { return html`<div class="alert alert-danger" data-form-error role="alert" hidden></div>`; }
function field(o) {
  const describedby = [o.help ? `${o.id}-help` : '', `${o.id}-err`].filter(Boolean).join(' ');
  const input = html`<input class="input${o.mono ? ' mono' : ''}"${attrs({
    id: o.id, name: o.name, type: o.type || 'text', value: o.value == null ? '' : String(o.value),
    'data-validate': o.validate, placeholder: o.placeholder, inputmode: o.inputmode,
    autocomplete: o.autocomplete || 'off', maxlength: o.maxlength, readonly: !!o.readonly,
    disabled: !!o.disabled, 'data-match': o.match, 'aria-required': o.req ? 'true' : '',
    spellcheck: 'false', 'aria-describedby': describedby,
  })}>`;
  let control = input;
  if (o.affix) control = html`<span class="input-affix">${input}<span class="affix" aria-hidden="true">${o.affix}</span></span>`;
  if (o.pwToggle) control = html`<span class="input-affix has-btn">${input}<button type="button" class="icon-btn affix-btn" data-action="toggle-pw" aria-label="显示密码" aria-pressed="false">${icon('eye')}</button></span>`;
  if (o.button) control = html`<div class="input-group">${control}${o.button}</div>`;
  return html`<div class="field${o.cls ? ' ' + o.cls : ''}"><label class="label" for="${o.id}">${o.label}${o.req ? html`<span class="req" aria-hidden="true">*</span>` : ''}${o.opt ? html`<span class="opt">可选</span>` : ''}</label>${control}${o.help ? html`<p class="help" id="${o.id}-help">${o.help}</p>` : ''}${fieldError(o.id)}</div>`;
}
function switchField({ name, checked, label, help, id }) {
  return html`<label class="switch"><input class="vh-input" type="checkbox" role="switch"${attrs({ id, name, checked: !!checked })}><span class="switch-track" aria-hidden="true"></span><span class="switch-text"><strong>${label}</strong>${help ? html`<span class="help">${help}</span>` : ''}</span></label>`;
}
function submitBtn(label, formId, cls = 'btn btn-primary') {
  return html`<button type="button" class="${cls}" data-action="submit"${attrs({ 'data-form-id': formId })}>${label}</button>`;
}

/* 规则端口范围：以服务端 /api/me 为准 */
const portRange = () => [Number(state.me && state.me.port_min) || 10001, Number(state.me && state.me.port_max) || 55000];
const portRangeText = () => portRange().join('–');
const intIn = (v, a, b) => /^\d+$/.test(String(v)) && Number(v) >= a && Number(v) <= b;
const isDomain = (v) => v.length <= 253 && /^([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,62}$/i.test(v);
function hostError(v) {
  if (!v) return '请输入目标地址';
  if (/\s/.test(v)) return '目标地址不能包含空格';
  if (/^[a-z]+:\/\//i.test(v) || v.includes('/')) return '只填主机名或 IP，不要带 http:// 或路径';
  const bare = v.replace(/^\[(.*)\]$/, '$1');
  if (/^[0-9a-f:]+$/i.test(bare) && bare.includes(':') && (bare.match(/:/g) || []).length >= 2) return '';
  if (/:\d+$/.test(v)) return '端口请填在「目标端口」里';
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(v)) return v.split('.').every((n) => Number(n) <= 255) ? '' : 'IP 地址格式不正确';
  return isDomain(v) ? '' : '请输入有效的 IP 地址或域名';
}
const VALIDATORS = {
  email: (v) => (!v ? '请输入邮箱' : /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v) ? '' : '邮箱格式不正确，例如 name@example.com'),
  password: (v) => (v ? '' : '请输入密码'),
  login: (v) => (v ? '' : '请输入邮箱或用户名'),
  username: (v) => (!v ? '请输入用户名' : v.includes('@') ? (/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v) ? '' : '邮箱格式不正确') : /^[a-z0-9][a-z0-9_.-]{1,31}$/i.test(v) ? '' : '只能用字母、数字和 _ . -，2 到 32 位，以字母或数字开头'),
  newpass: (v) => (!v ? '请输入密码' : v.length < 8 ? '密码至少 8 位' : v.length > 72 ? '密码最多 72 位' : ''),
  confirm: (v, inp) => {
    const other = document.getElementById(inp.dataset.match);
    return !v ? '请再输入一次密码' : other && other.value !== v ? '两次输入的密码不一致' : '';
  },
  optpass: (v) => (!v ? '' : v.length < 8 ? '新密码至少 8 位' : ''),
  port: (v) => { const [a, b] = portRange(); return v === '' ? '请输入端口' : intIn(v, a, b) ? '' : `端口需为 ${a}–${b} 之间的整数`; },
  tport: (v) => (v === '' ? '请输入目标端口' : intIn(v, 1, 65535) ? '' : '目标端口需为 1–65535 之间的整数'),
  targets: (v) => targetsError(v),
  rate: (v) => (v === '' ? '请输入限速' : intIn(v, 1, MAX_RATE) ? '' : `限速需为 1–${MAX_RATE} 之间的整数`),
  host: (v) => hostError(v),
  remark: (v) => (v.length > 40 ? '备注最多 40 个字' : ''),
  domain: (v) => (!v ? '请输入域名' : isDomain(v) ? '' : '域名格式不正确，例如 hk2.example.com'),
  name: (v) => (!v ? '请输入名称' : v.length > 16 ? '名称最多 16 个字' : ''),
  ports: (v) => (v === '' ? '请输入端口数' : intIn(v, 0, 1000) ? '' : '端口数需为 0–1000 之间的整数'),
  money: (v) => (v === '' ? '请输入金额' : /^\d+(\.\d{1,2})?$/.test(v) ? '' : '请输入金额，最多两位小数，例如 20 或 12.5'),
  moneyunset: (v) => (!v || /^\d+(\.\d{1,2})?$/.test(v) ? '' : '请输入金额，最多两位小数；留空 = 暂不设置'),
  tb: (v) => (v === '' ? '请输入流量' : /^\d+(\.\d{1,3})?$/.test(v) && Number(v) > 0 ? '' : '请输入大于 0 的数字，例如 3 或 0.5'),
  tbz: (v) => (v === '' ? '请输入流量，0 表示不限' : /^\d+(\.\d{1,3})?$/.test(v) ? '' : '请输入数字，例如 3 或 0.5；0 表示不限'),
  capm: (v) => (!v || intIn(v, 0, MAX_RATE) ? '' : `填 1–${MAX_RATE} 之间的整数；留空或 0 表示不限速`),
  moneyopt: (v) => (!v || /^\d+(\.\d{1,2})?$/.test(v) ? '' : '请输入金额，最多两位小数；留空自动计算'),
  tiers: (v) => parseTiers(v).err,
  int: (v) => (v === '' ? '请输入数字' : /^-?\d+$/.test(v) ? '' : '请输入整数'),
  url: (v) => (!v ? '请输入网关地址' : /^https?:\/\/[^\s]+$/i.test(v) ? '' : '请输入以 http:// 或 https:// 开头的地址'),
  required: (v) => (v ? '' : '此项必填'),
  evm: (v) => (!v || /^0x[0-9a-fA-F]{40}$/.test(v) ? '' : '地址格式不对：0x 开头加 40 位十六进制'),
  tron: (v) => (!v || /^T[1-9A-HJ-NP-Za-km-z]{33}$/.test(v) ? '' : '地址格式不对：T 开头的 34 位 TRON 地址'),
  pct: (v) => (!v || (/^-?\d+(\.\d{1,2})?$/.test(v) && Number(v) >= -10 && Number(v) <= 30) ? '' : '填 -10 到 30 之间的数，最多两位小数'),
  fxrate: (v) => (!v || (/^\d+(\.\d{1,4})?$/.test(v) && Number(v) >= 4 && Number(v) <= 10) ? '' : '填 4 到 10 之间的数，例如 7.2'),
};
function setFieldError(inp, msg) {
  if (!inp) return;
  if (msg) inp.setAttribute('aria-invalid', 'true'); else inp.removeAttribute('aria-invalid');
  const err = document.getElementById(`${inp.id}-err`);
  if (!err) return;
  if (msg) { setHTML(err, html`${icon('alert')}<span>${msg}</span>`); err.hidden = false; }
  else { err.textContent = ''; err.hidden = true; }
}
function validateInput(inp) {
  const fn = VALIDATORS[inp.dataset.validate];
  if (!fn || inp.disabled) return '';
  const v = inp.type === 'password' ? inp.value : inp.value.trim();
  const msg = fn(v, inp) || '';
  setFieldError(inp, msg);
  return msg;
}
function showFormError(scope, msg) {
  const box = scope && $('[data-form-error]', scope);
  if (!box) { if (msg) toast(msg, 'error'); return; }
  if (!msg) { box.hidden = true; box.textContent = ''; return; }
  setHTML(box, html`${icon('alert')}<div class="alert-body">${msg}</div>`);
  box.hidden = false;
}
function validateForm(form) {
  showFormError(form, '');
  let first = null;
  $$('[data-validate]', form).forEach((inp) => { const m = validateInput(inp); if (m && !first) first = inp; });
  if (first) first.focus();
  return !first;
}
const fv = (form, name) => { const el = form.elements.namedItem(name); return el ? String(el.value).trim() : ''; };
async function triggerSubmit(form, btn) {
  if (!form || form._busy || (btn && btn.disabled)) return;
  const fn = FORMS[form.dataset.form];
  if (!fn) return;
  form._busy = true;
  try { await fn(form, btn); } finally { form._busy = false; }
}

async function copyText(text, btn, label) {
  let ok = false;
  try {
    if (navigator.clipboard && window.isSecureContext) { await navigator.clipboard.writeText(text); ok = true; }
  } catch (_) { ok = false; }
  if (!ok) {
    const ta = document.createElement('textarea');
    ta.value = text; ta.setAttribute('readonly', ''); ta.className = 'sr-only';
    (topDialog() || document.body).appendChild(ta);
    ta.select();
    try { ok = document.execCommand('copy'); } catch (_) { ok = false; }
    ta.remove();
    if (btn && btn.isConnected) btn.focus();
  }
  if (!ok) { toast('复制失败，请手动选择文本复制', 'error'); return; }
  toast(label ? `已复制${label}` : `已复制 ${text}`);
  if (btn && !btn.classList.contains('is-copied')) {
    const orig = btn.innerHTML;
    btn.classList.add('is-copied');
    setHTML(btn, label ? html`${icon('check')}已复制` : icon('check'));
    setTimeout(() => { if (btn.isConnected) { btn.classList.remove('is-copied'); btn.innerHTML = orig; } }, 1500);
  }
}
function genPassword(len = 12) {
  const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789';
  const arr = new Uint32Array(len);
  crypto.getRandomValues(arr);
  return Array.from(arr, (n) => chars[n % chars.length]).join('');
}
function handleActionError(e) {
  if (e && e.status === 401) { onUnauthorized(); return; }
  toast((e && e.message) || '操作失败，请重试', 'error');
}
function focusKey(key, fallbackSel = '#main .page-title') {
  const el = $(`[data-focus-key="${key}"]`) || $(fallbackSel);
  if (el) el.focus();
}

/* ---------- 8. 外壳：顶部导航 + 手机抽屉 ---------- */
const NAV = [
  { key: 'rules', path: '/rules', label: '转发规则', ic: 'route' },
  { key: 'buy', path: '/buy', label: '购买套餐', ic: 'cart' },
  { key: 'orders', path: '/orders', label: '订单', ic: 'receipt' },
  { key: 'monitor', path: '/monitor', label: '监控', ic: 'activity' },
  { key: 'account', path: '/account', label: '账号', ic: 'user' },
  { key: 'admin', path: '/admin/servers', label: '管理', ic: 'settings', admin: true },
];
const trafficLeft = (me) => Math.max(0, Number(me && me.traffic && me.traffic.left) || 0);
const TIB = 1024 ** 4;
function planLine(me) {
  if (!me) return '';
  if (me.admin) return '管理员 · 不限端口和流量';
  const role = '';
  if (me.plan && me.plan.metered) return `${role}${me.plan.name} · 剩余 ${fmtBytes(trafficLeft(me))}`;
  if (me.plan) return `${role}${me.plan.name} · ${fmtDate(me.plan_expires)} 到期`;
  return `${role}${me.plan_expires ? '套餐已到期' : '免费账户'}`;
}
function renderShell() {
  const me = state.me;
  const nav = $('#topnav'), end = $('#topbar-end'), dnav = $('#drawer-nav'), dfoot = $('#drawer-foot');
  const r = ROUTES[state.route];
  const active = r && r.nav;
  document.body.dataset.auth = me ? 'in' : 'out';
  if (!me) {
    setHTML(nav, '');
    setHTML(end, html`<a class="btn btn-ghost" href="/">返回首页</a>`);
    setHTML(dnav, ''); setHTML(dfoot, '');
    return;
  }
  const items = NAV.filter((n) => !n.admin || me.admin);
  const cur = (n) => (n.key === active ? raw(' aria-current="page"') : '');
  setHTML(nav, items.map((n) => html`<a href="#${n.path}"${cur(n)}>${n.label}</a>`));
  setHTML(end, html`<div class="user-chip"><span class="user-chip-email od-truncate" title="${me.email}">${me.email}</span><span class="user-chip-plan">${planLine(me)}</span></div><button type="button" class="btn btn-ghost logout-btn" data-action="logout">${icon('logout')}退出</button><button type="button" class="icon-btn menu-btn" data-action="drawer-open" aria-label="打开导航" aria-haspopup="dialog">${icon('menu')}</button>`);
  setHTML(dnav, items.map((n) => html`<a href="#${n.path}"${cur(n)}>${icon(n.ic)}${n.label}</a>`));
  setHTML(dfoot, html`<div class="drawer-user"><strong>${me.email}</strong><span>${planLine(me)}</span></div><button type="button" class="btn btn-block" data-action="logout">${icon('logout')}退出登录</button>`);
}
function openDrawer() {
  const d = $('#drawer');
  if (d && !d.open) { d.showModal(); moveToasts(); }
}
function closeDrawer(immediate) {
  const d = $('#drawer');
  if (!d || !d.open) return;
  if (immediate || reducedMotion()) { d.classList.remove('is-closing'); d.close(); moveToasts(); return; }
  d.classList.add('is-closing');
  setTimeout(() => { d.classList.remove('is-closing'); if (d.open) d.close(); moveToasts(); }, 140);
}

/* ---------- 9. 路由 ---------- */
const ROUTES = {
  '/login': { page: pageLogin, public: true, title: '登录' },
  '/register': { page: pageRegister, public: true, title: '注册' },
  '/rules': { page: pageRules, nav: 'rules', title: '转发规则' },
  '/buy': { page: pageBuy, nav: 'buy', title: '购买套餐' },
  '/orders': { page: pageOrders, nav: 'orders', title: '订单' },
  '/monitor': { page: pageMonitor, nav: 'monitor', title: '监控' },
  '/account': { page: pageAccount, nav: 'account', title: '账号' },
  '/admin/servers': { page: adminServers, nav: 'admin', admin: true, title: '服务器 · 管理' },
  '/admin/domains': { page: adminDomains, nav: 'admin', admin: true, title: '入口域名 · 管理' },
  '/admin/plans': { page: adminPlans, nav: 'admin', admin: true, title: '套餐 · 管理' },
  '/admin/users': { page: adminUsers, nav: 'admin', admin: true, title: '用户 · 管理' },
  '/admin/groups': { page: adminGroups, nav: 'admin', admin: true, title: '分组 · 管理' },
  '/admin/orders': { page: adminOrders, nav: 'admin', admin: true, title: '订单 · 管理' },
  '/admin/settings': { page: adminSettings, nav: 'admin', admin: true, title: '设置 · 管理' },
};
function normalizePath(p) {
  let s = String(p || '').replace(/^#/, '').split('?')[0];
  if (!s || s === '/') s = '/rules';
  if (s === '/admin' || s === '/admin/') s = '/admin/servers';
  return s;
}
function go(path) {
  path = normalizePath(path);
  state.navFocus = true;
  const target = '#' + path;
  if (location.hash !== target) {
    state.expectHash = target;
    try { location.hash = target; } catch (_) { state.expectHash = null; }
  }
  render(path);
}
function runCleanups() {
  const list = state.cleanups; state.cleanups = [];
  list.forEach((fn) => { try { fn(); } catch (e) { console.error(e); } });
}
async function render(path, opts = {}) {
  path = normalizePath(path);
  runCleanups();
  const token = ++state.token;
  const ctx = { token, stale: () => token !== state.token, onCleanup: (fn) => state.cleanups.push(fn) };
  state.route = path;
  closeDrawer(true);
  if (!opts.keepModals) closeAllModals();
  const wantFocus = state.navFocus;
  state.navFocus = false;
  if (wantFocus) window.scrollTo(0, 0);
  const r = ROUTES[path];
  document.title = `${r ? r.title : '页面不存在'} · Realm 转发`;
  const focusMain = () => { if (wantFocus) { const m = mainEl(); if (m) m.focus({ preventScroll: true }); } };

  if (!r) {
    renderShell();
    setHTML(mainEl(), html`<div class="container not-found">${emptyBlock({ ic: 'globe', title: '页面不存在', text: '这个地址没有对应的页面，可能是链接写错了。', actions: html`<a class="btn btn-primary" href="#/rules">回到转发规则</a>` })}</div>`);
    focusMain();
    return;
  }
  if (r.public) {
    renderShell();
    r.page(ctx);
    focusMain();
    return;
  }
  if (!state.me) {
    renderShell();
    setHTML(mainEl(), skeletonPage(''));
    try {
      state.me = await api('GET', '/api/me');
    } catch (e) {
      if (ctx.stale()) return;
      if (e.status === 401) { state.returnTo = path; go('/login'); return; }
      setHTML(mainEl(), html`<div class="container">${errorBlock(e.message)}</div>`);
      return;
    }
    if (ctx.stale()) return;
  }
  renderShell();
  focusMain();
  if (r.admin && !state.me.admin) {
    setHTML(mainEl(), html`<div class="container not-found">${emptyBlock({ ic: 'ban', title: '没有权限', text: '只有管理员可以访问这个页面。', actions: html`<a class="btn btn-primary" href="#/rules">回到转发规则</a>` })}</div>`);
    return;
  }
  try {
    await r.page(ctx);
  } catch (e) {
    if (ctx.stale()) return;
    pageError(e, r.title.split(' · ')[0]);
  }
}
function pageError(e, title) {
  if (e && e.status === 401) { onUnauthorized(); return; }
  const adminBody = $('#admin-body');
  if (adminBody) { setHTML(adminBody, html`<div class="panel">${errorBlock(e.message)}</div>`); return; }
  setHTML(mainEl(), html`<div class="container">${pageHead(title)}<div class="panel">${errorBlock(e && e.message)}</div></div>`);
}
function onUnauthorized() {
  if (state.route === '/login') return;
  state.me = null;
  state.returnTo = state.route && ROUTES[state.route] && !ROUTES[state.route].public ? state.route : null;
  closeAllModals();
  toast('登录已失效，请重新登录', 'info');
  go('/login');
}
/** 支付成功等场景：在弹窗背后刷新当前页面 */
function refreshCurrentPage() {
  const r = ROUTES[state.route];
  if (r && !r.public) render(state.route, { keepModals: true });
}

/* ---------- 10. 登录 / 注册 ---------- */
function authShell(title, sub, form, alt) {
  return html`<div class="auth"><div class="auth-card">
    <div class="auth-head"><h1 class="auth-title" tabindex="-1">${title}</h1><p class="auth-sub">${sub}</p></div>
    <div id="auth-session"></div>
    ${form}
    ${alt}
  </div><a class="auth-back" href="/">返回首页</a></div>`;
}
function sessionNote() {
  const box = $('#auth-session');
  if (!box || !state.me) return;
  setHTML(box, html`<div class="alert alert-info">${icon('info')}<div class="alert-body">当前已登录 <strong>${state.me.email}</strong>。<a href="#/rules">进入面板</a></div></div>`);
  box.classList.add('stack-md');
}
function checkSession(ctx) {
  if (state.me) { sessionNote(); return; }
  api('GET', '/api/me').then((me) => {
    if (ctx.stale()) return;
    state.me = me; renderShell(); sessionNote();
  }).catch(() => {});
}
function pageLogin(ctx) {
  setHTML(mainEl(), authShell('登录', '登录 Realm 转发，管理你的端口转发规则。',
    html`<form class="form" id="login-form" data-form="login" novalidate>
      ${formErrorBox()}
      ${field({ id: 'lg-email', name: 'email', label: '邮箱或用户名', validate: 'login', autocomplete: 'username', placeholder: 'name@example.com' })}
      ${field({ id: 'lg-pw', name: 'password', type: 'password', label: '密码', validate: 'password', autocomplete: 'current-password', pwToggle: true })}
      ${submitBtn('登录', null, 'btn btn-primary btn-lg btn-block')}
    </form>`,
    html`<div id="tg-login-slot"></div><p class="auth-alt">还没有账号？<a href="#/register">免费注册</a></p><p class="auth-note">忘记密码？目前不支持自助找回，请联系管理员重置。</p>`));
  checkSession(ctx);
  api('GET', '/api/tg').then((r) => {
    const slot = $('#tg-login-slot');
    if (ctx.stale() || !slot || !r || !r.enabled) return;
    setHTML(slot, html`<div class="auth-or"><span>或</span></div><button type="button" class="btn btn-lg btn-block" data-action="tg-login">${icon('send')}用 Telegram 登录</button>`);
  }).catch(() => { /* 拿不到就只显示密码登录 */ });
}
async function pageRegister(ctx) {
  let open = true;
  try { open = (await api('GET', '/api/register')).open !== false; } catch (_) { /* 拿不到就照常显示表单，提交时服务端会再挡 */ }
  if (ctx.stale()) return;
  if (!open) {
    setHTML(mainEl(), authShell('注册', '目前不开放自助注册。',
      html`<div class="reg-closed" role="note">${icon('user')}<p>请联系管理员开通账号</p></div>`,
      html`<p class="auth-alt">已经有账号？<a href="#/login">登录</a></p>`));
    checkSession(ctx);
    return;
  }
  setHTML(mainEl(), authShell('注册', '注册后可以查看服务器带宽；购买套餐后即可添加转发规则。',
    html`<form class="form" id="register-form" data-form="register" novalidate>
      ${formErrorBox()}
      ${field({ id: 'rg-email', name: 'email', type: 'email', label: '邮箱', validate: 'email', autocomplete: 'email', inputmode: 'email', placeholder: 'name@example.com', help: '用于登录，不会公开。' })}
      ${field({ id: 'rg-pw', name: 'password', type: 'password', label: '密码', validate: 'newpass', autocomplete: 'new-password', help: '至少 8 位。', pwToggle: true })}
      ${field({ id: 'rg-pw2', name: 'password2', type: 'password', label: '确认密码', validate: 'confirm', match: 'rg-pw', autocomplete: 'new-password', pwToggle: true })}
      ${submitBtn('注册', null, 'btn btn-primary btn-lg btn-block')}
      <p class="help">注册即表示你同意不将本服务用于任何违法用途。</p>
    </form>`,
    html`<p class="auth-alt">已经有账号？<a href="#/login">登录</a></p>`));
  checkSession(ctx);
}
async function afterAuth(msg) {
  state.me = await api('GET', '/api/me');
  const back = state.returnTo;
  state.returnTo = null;
  go(back && ROUTES[back] && !ROUTES[back].public ? back : '/rules');
  toast(msg);
}

/* ---------- 11. 转发规则 ---------- */
function ruleStatus(r) {
  if (!r.enabled) return { key: 'paused', label: '已暂停', cls: 'status-muted', ic: 'pauseCircle' };
  if (r.port_taken) return { key: 'warn', label: '端口被占用', cls: 'status-warn', ic: 'alert' };
  if (!r.active) return { key: 'stopped', label: '已停用', cls: 'status-danger', ic: 'ban' };
  if (r.problem) return { key: 'warn', label: '异常', cls: 'status-warn', ic: 'alert' };
  return { key: 'ok', label: '正常', cls: 'status-ok', ic: 'okCircle' };
}
const RULE_FILTERS = [['all', '全部'], ['ok', '正常'], ['paused', '已暂停'], ['stopped', '已停用'], ['warn', '异常']];

/* 地区：每个入口域名属于一个地区，规则可以开在一个或多个地区 */
async function loadRegions() {
  try { state.regions = (await api('GET', '/api/regions')) || { all: [], offered: [] }; } catch (_) { state.regions = state.regions || { all: [], offered: [] }; }
  return state.regions;
}
const regionLabel = (c) => ((state.regions && state.regions.all || []).find((x) => x.code === c) || {}).name || c;
const multiRegion = () => ((state.regions && state.regions.offered) || []).length > 1;
function regionTags(codes) {
  return html`<span class="region-tags">${(codes || []).map((c) => html`<span class="tag">${regionLabel(c)}</span>`)}</span>`;
}
function regionField(sel) {
  const R = state.regions || { all: [], offered: [] };
  const have = new Set([...(R.offered || []), ...(sel || [])]);
  const codes = (R.all || []).map((x) => x.code).filter((c) => have.has(c));
  if (codes.length < 2) return '';
  return html`<div class="field"><span class="label" id="rf-regions-label">地区<span class="req" aria-hidden="true">*</span></span>
    <div class="seg" role="group" aria-labelledby="rf-regions-label" aria-describedby="rf-regions-help">${codes.map((c) => html`<label class="seg-item"><input class="vh-input" type="checkbox"${attrs({ name: 'regions', value: c, checked: !sel || sel.includes(c) })}><span class="seg-chip">${regionLabel(c)}</span></label>`)}</div>
    <p class="help" id="rf-regions-help">可以多选：选中的地区都开这个端口，连哪个地区的入口都行。选几个地区都只算 1 个端口，流量合计。</p>${fieldError('rf-regions')}</div>`;
}

async function pageRules(ctx) {
  setHTML(mainEl(), skeletonPage('转发规则'));
  const [me, rules, entries] = await Promise.all([api('GET', '/api/me'), api('GET', '/api/rules'), api('GET', '/api/entries'), loadRegions()]);
  if (ctx.stale()) return;
  state.me = me; state.rules = rules || []; state.entries = entries || [];
  state.rulesSel = new Set();
  state.rulesQuery = '';
  loadRulesView();
  renderShell();
  renderRules();
  bindRulesPage(ctx);
}
/** 重新拉取账号和规则并重画本页；成功返回 true */
async function refreshRules() {
  try {
    const [me, rules] = await Promise.all([api('GET', '/api/me'), api('GET', '/api/rules')]);
    state.me = me; state.rules = rules || [];
    renderShell();
    if (state.route === '/rules') renderRules();
    return true;
  } catch (e) {
    if (e.status === 401) { onUnauthorized(); return false; }
    toast(`列表刷新失败：${e.message}`, 'error');
    return false;
  }
}
// Bought (metered) traffic: valid this many days from each purchase.
const validDays = (t) => (t && Number(t.valid_days)) || 30;
function planNotices(me) {
  const out = [];
  const t = me.traffic || {};
  if (me.plan && t.metered && t.over) {
    out.push(html`<div class="alert alert-danger" role="status">${icon('alert')}<div class="alert-body"><p><strong>购买的流量已用完或已过期，规则已暂停。</strong></p><p>再买流量后，规则 1 分钟内恢复。规则不会被删除。</p><div class="alert-actions"><button type="button" class="btn btn-primary btn-sm" data-action="buy-traffic">买流量</button></div></div></div>`);
  } else if (me.plan && t.metered && trafficLeft(me) < 100 * 1024 ** 3) {
    out.push(html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body"><p><strong>剩余流量不多了（${fmtBytes(trafficLeft(me))}）。</strong>用完后规则会暂停，再买流量就恢复。</p><div class="alert-actions"><button type="button" class="btn btn-sm" data-action="buy-traffic">买流量</button></div></div></div>`);
  }
  const soon = ((t.lots) || [])[0];
  if (me.plan && t.metered && !t.over && soon && toDate(soon.expires_at) - Date.now() < 3 * 86400e3 && Number(soon.left) >= 1024 ** 3) {
    out.push(html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body"><p><strong>有 ${fmtBytes(Number(soon.left))} 流量将在 ${fmtDateTime(soon.expires_at)} 过期。</strong>过期没用完的流量作废。</p></div></div>`);
  }
  if (me.plan && !t.metered && t.over) {
    out.push(html`<div class="alert alert-danger" role="status">${icon('alert')}<div class="alert-body"><p><strong>本月流量已用完，规则已暂停。</strong></p><p>购买流量重置后本月已用清零，规则 1 分钟内恢复；也可以等 ${fmtDateTime(t.resets_at)} 自动清零。</p>${t.reset_fen > 0 ? html`<div class="alert-actions"><button type="button" class="btn btn-primary btn-sm" data-action="reset-open">重置流量 ${fmtYuan(t.reset_fen)}</button></div>` : ''}</div></div>`);
  }
  const left = daysLeft(me.plan_expires);
  if (me.plan && left != null && left <= 7) {
    out.push(html`<div class="alert alert-warn">${icon('clock')}<div class="alert-body"><p><strong>套餐将在 ${left <= 0 ? '今天' : `${left} 天后`}（${fmtDate(me.plan_expires)}）到期。</strong>${trafficLeft(me) > 0 ? `到期后自动改用按流量套餐，用你买的流量（剩余 ${fmtBytes(trafficLeft(me))}）。` : '到期后规则停用，7 天内续费可恢复。'}</p><div class="alert-actions"><a class="btn btn-sm" href="#/buy">续费</a></div></div></div>`);
  }
  if (me.plan && me.rules_used > me.ports) {
    out.push(html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body">现有 ${me.rules_used} 条规则，超出套餐端口数（${me.ports} 个），多出的规则已停用。删除不用的规则或升级套餐后会自动恢复。</div></div>`);
  }
  // 套餐已到期（没有按流量兜底）：规则停用，宽限期内续费可恢复
  if (!me.admin && !me.plan && me.plan_expires) {
    const graceLeft = 7 + (daysLeft(me.plan_expires) || 0);
    out.push(html`<div class="alert alert-danger" role="status">${icon('ban')}<div class="alert-body"><p><strong>套餐已于 ${fmtDate(me.plan_expires)} 到期，规则已停用。</strong></p><p>${graceLeft > 0 ? `${graceLeft} 天内续费可恢复全部规则，之后规则会被删除。` : '到期超过 7 天的规则会被删除。'}</p><div class="alert-actions"><a class="btn btn-primary btn-sm" href="#/buy">续费套餐</a></div></div></div>`);
  }
  return out;
}

/* 概况 chip：流量 / 到期 / 规则数 */
function rchip(label, value, o = {}) {
  const tone = o.tone ? ` is-${o.tone}` : '';
  const inner = html`<span class="rchip-label">${label}</span><span class="rchip-value">${o.tone ? icon('alert') : ''}${value}</span>${o.cta ? html`<span class="rchip-cta">${o.cta}${icon('chevronRight')}</span>` : ''}`;
  if (o.action) return html`<li><button type="button" class="rchip is-link${tone}" data-action="${o.action}"${attrs({ 'data-focus-key': o.focusKey, title: o.title })}>${inner}</button></li>`;
  if (o.href) return html`<li><a class="rchip is-link${tone}" href="${o.href}"${attrs({ title: o.title })}>${inner}</a></li>`;
  return html`<li><span class="rchip${tone}"${attrs({ title: o.title })}>${inner}</span></li>`;
}
function rulesChips(me) {
  const t = me.traffic || {};
  const used = Number(t.used) || 0, quota = Number(t.quota) || 0;
  const of = (s) => html`<span class="rchip-of"> / ${s}</span>`;
  const items = [];
  if (me.admin) {
    items.push(rchip('流量', html`本月已用 <span class="num">${fmtBytes(used)}</span>${of('不限')}`));
    items.push(rchip('到期', '管理员，不限期'));
  } else if (!me.plan) {
    const expired = !!me.plan_expires;
    items.push(rchip('套餐', expired ? html`已于 <span class="num">${fmtDate(me.plan_expires)}</span> 到期` : '免费账户，没有转发端口', { href: '#/buy', cta: expired ? '续费' : '购买套餐', tone: expired ? 'danger' : '' }));
  } else if (me.plan.metered) {
    const left = trafficLeft(me);
    const lots = t.lots || [];
    const lot = lots[0];
    items.push(rchip('流量', html`剩余 <span class="num">${fmtBytes(left)}</span>`, {
      action: 'buy-traffic', cta: '买流量',
      tone: t.over ? 'danger' : left < 100 * 1024 ** 3 ? 'warn' : '',
      title: `累计购买 ${fmtBytes(Number(t.bought) || 0)}，${monthLabel(t.month)}已用 ${fmtBytes(used)}`,
    }));
    items.push(rchip('到期', lot ? html`最早一笔流量 <span class="num">${fmtDateTime(lot.expires_at)}</span> 到期` : '没有未过期的流量', {
      tone: lot && toDate(lot.expires_at) - Date.now() < 3 * 86400e3 ? 'warn' : '',
      title: lot ? `这笔还剩 ${fmtBytes(Number(lot.left) || 0)}；共 ${lots.length} 笔未过期，每笔从购买起 ${validDays(t)} 天内有效` : '',
    }));
  } else {
    const pct = quota ? (used / quota) * 100 : 0;
    const canReset = t.reset_fen > 0 && quota > 0;
    items.push(rchip('流量', html`本月已用 <span class="num">${fmtBytes(used)}</span>${of(quota ? fmtBytes(quota) : '不限')}`, {
      tone: t.over ? 'danger' : pct >= 85 ? 'warn' : '',
      action: canReset ? 'reset-open' : '', focusKey: 'reset', cta: canReset ? `重置 ${fmtYuan(t.reset_fen)}` : '',
      title: `${fmtDateTime(t.resets_at)} 清零（香港时间）`,
    }));
    const left = daysLeft(me.plan_expires);
    items.push(rchip('到期', html`<span class="num">${fmtDate(me.plan_expires)}</span>${left != null ? html`<span class="rchip-of">（${left > 0 ? `还剩 ${left} 天` : '今天到期'}）</span>` : ''}`, {
      href: '#/buy', cta: '续费', tone: left != null && left <= 7 ? 'warn' : '',
    }));
  }
  const limited = !me.admin && !!me.plan;
  items.push(rchip('规则数', html`<span class="num">${me.rules_used}</span>${of(me.admin ? '不限' : me.ports)}`, {
    tone: limited && me.rules_used > me.ports ? 'danger' : limited && me.rules_used >= me.ports ? 'warn' : '',
  }));
  return html`<ul class="rchips" aria-label="账户概况">${items}</ul>`;
}

// Entry addresses can be shown as the entry domains (default) or as the
// IPs of the servers online now; the choice is kept in this browser.
const ENTRY_MODE_KEY = 'entryMode';
function entryMode() {
  if (!state.entryMode) {
    try { state.entryMode = localStorage.getItem(ENTRY_MODE_KEY) === 'ip' ? 'ip' : 'domain'; } catch (_) { state.entryMode = 'domain'; }
  }
  return state.entryMode;
}
/* 专属域名：默认一个双栈域名，仅 IPv4 / 仅 IPv6 的按需添加 */
const ENTRY_KINDS = [['v4', '仅 IPv4'], ['v6', '仅 IPv6']];
// entryHost: what a client connects to for a rule in this entry's region.
function entryHost(e) {
  if (!e) return '';
  if (entryMode() !== 'ip') return e.dual;
  const v4 = e.ipv4 || [], v6 = e.ipv6 || [];
  return v4.length ? v4[0] : v6.length ? `[${v6[0]}]` : '';
}
/* 入口地址：一条细条，域名 / IP 切换 + 复制，说明默认收起 */
function entryStrip(entries) {
  if (state.me && state.me.entries_hidden) {
    // 没有套餐、套餐过期或流量用完：不显示入口域名和服务器 IP
    return html`<section class="estrip" aria-labelledby="entry-h">
      <div class="estrip-bar">
        <h2 class="estrip-title" id="entry-h">入口地址</h2>
        <div class="estrip-hosts"><span class="estrip-none is-locked">${icon('lock')}有可用的套餐和流量时才显示入口域名和服务器 IP</span></div>
      </div>
    </section>`;
  }
  const ip = entryMode() === 'ip';
  const many = new Set(entries.map((e) => e.region)).size > 1;
  // In IP mode, regions with several domains would list the same servers
  // again: show each region once.
  const shown = ip ? entries.filter((e, i) => entries.findIndex((x) => x.region === e.region) === i) : entries;
  const desc = ip
    ? '客户端连接「服务器 IP:端口」，同一地区的 IP 都能用。服务器调整或换 IP 后，域名会自动跟着更新，长期使用建议用域名。'
    : (many ? '客户端连接「入口:端口」。规则只在它选的地区开放，请用对应地区的入口。' : '客户端连接「入口:端口」。') + '这是你的专属域名，线路调整时会自动指向新的服务器，客户端不用改。双栈域名同时有 IPv4 和 IPv6，客户端自己决定走哪个；需要固定走一种时，可以添加仅 IPv4（v4- 开头）或仅 IPv6（v6- 开头）的域名，比如手机流量走 IPv6 不稳时用仅 IPv4 的。几个域名用同一个端口，转发到同一个目标。';
  const modes = [['domain', '域名'], ['ip', 'IP']];
  const open = !!state.entryHelp;
  // One region a line: [region] kind address copy … [+ the names it does
  // not have yet]. Domain mode lines each kind of name up in a column
  // across the regions (a region without that kind leaves its cell empty);
  // IP mode just wraps.
  const host = (k, h) => html`<span class="estrip-host"><span class="estrip-kind">${k}</span><span class="mono od-truncate" title="${h}">${h}</span><button type="button" class="icon-btn icon-btn-sm" data-action="copy" data-copy="${h}" aria-label="复制 ${h}" title="复制">${icon('copy')}</button></span>`;
  const tag = (e) => (many ? html`<span class="tag estrip-region">${e.region_name || e.region}</span>` : '');
  const KINDS = [['dual', '双栈'], ...ENTRY_KINDS];
  const kinds = ip ? [] : KINDS.filter(([k]) => shown.some((e) => e[k]));
  const cols = kinds.length;
  const addBtns = (e) => ENTRY_KINDS.filter(([k]) => !e[k]).map(([k, label]) => html`<button type="button" class="btn btn-ghost btn-sm" data-action="entry-add" data-kind="${k}" data-region="${e.region}" data-focus-key="entry-add-${k}-${e.region}" aria-label="添加${many ? (e.region_name || e.region) : ''}${label}专属域名" title="添加一个只解析到 ${label.slice(2)} 的${many ? ` ${e.region_name || e.region}` : ''}专属域名">${icon('plus')}${label} 域名</button>`);
  const hosts = !shown.length ? html`<span class="estrip-none">暂时没有可用入口，请联系管理员。</span>`
    : ip ? shown.map((e) => {
      const list = [...(e.ipv4 || []).map((h) => ['IPv4', h]), ...(e.ipv6 || []).map((h) => ['IPv6', h])];
      return html`<div class="estrip-line">${tag(e)}${list.length ? list.map(([k, h]) => host(k, h)) : html`<span class="estrip-none">这个地区暂时没有在线的服务器，请先用域名</span>`}</div>`;
    })
    : shown.map((e) => html`<div class="estrip-line">${tag(e)}${kinds.map(([k, label]) => (e[k] ? host(label, e[k]) : html`<span class="estrip-pad" aria-hidden="true"></span>`))}<span class="estrip-add">${addBtns(e)}</span></div>`);
  return html`<section class="estrip" aria-labelledby="entry-h">
    <div class="estrip-bar${many ? ' is-stack' : ''}">
      <h2 class="estrip-title" id="entry-h">入口地址</h2>
      <div class="estrip-hosts"><div class="estrip-grid${many ? ' is-many' : ''}${cols ? ` is-cols n${cols}` : ''}">${hosts}</div></div>
      <div class="estrip-end">
        ${entries.length ? html`<div class="seg-mini" role="group" aria-label="入口显示方式">${modes.map(([k, label]) => html`<button type="button" data-action="entry-mode" data-mode="${k}" aria-pressed="${entryMode() === k ? 'true' : 'false'}" data-focus-key="entry-mode-${k}">${label}</button>`)}</div>` : ''}
        <button type="button" class="btn btn-ghost btn-sm estrip-more" data-action="entry-help" aria-expanded="${open ? 'true' : 'false'}" aria-controls="entry-help" data-focus-key="entry-help">${icon('info')}说明</button>
      </div>
    </div>
    <p class="estrip-help" id="entry-help"${open ? '' : raw(' hidden')}>${desc}</p>
  </section>`;
}

/* 规则列表：搜索、状态筛选、排序、选择 */
const ruleName = (r) => r.remark || `端口 ${r.port}`;
const filterLabel = (k) => (RULE_FILTERS.find(([x]) => x === k) || [null, '全部'])[1];
const RULE_SORTS = [['port:asc', '默认排序'], ['name:asc', '规则名 A→Z'], ['name:desc', '规则名 Z→A'], ['entry:asc', '入口 升序'], ['entry:desc', '入口 降序'], ['target:asc', '出口 升序'], ['target:desc', '出口 降序'], ['bytes:desc', '流量 多→少'], ['bytes:asc', '流量 少→多']];
const PP_SHORT = { 1: 'v1', 2: 'v2', 3: 'v2 + UDP' };
const rulesMobile = () => window.matchMedia('(max-width: 760px)').matches;
function ruleEntry(r) {
  const e = state.entries.find((x) => (r.regions || []).includes(x.region)) || state.entries[0];
  const h = entryHost(e);
  return h ? `${h}:${r.port}` : '';
}
/* 规则开在的每个地区一行：[地区, 入口:端口]（该地区没有入口时为空） */
function ruleEntries(r) {
  const regions = (r.regions || []).length ? r.regions : [(state.entries[0] || {}).region].filter(Boolean);
  return regions.map((c) => {
    const h = entryHost(state.entries.find((x) => x.region === c));
    return [c, h ? `${h}:${r.port}` : ''];
  });
}
function firstTarget(r) { const t = ruleTargets(r)[0]; return t ? fmtTarget(t.host, t.port) : ''; }
function ruleMatches(r, words) {
  const hay = [r.port, r.remark, ruleName(r), ...ruleEntries(r).map(([, h]) => h), targetsText(r)].join('\n').toLowerCase();
  return words.every((w) => hay.includes(w));
}
function rulesCmp(a, b) {
  const { key, dir } = state.rulesSort;
  let v = 0;
  if (key === 'name') v = ruleName(a).localeCompare(ruleName(b), 'zh-Hans-CN', { numeric: true });
  else if (key === 'entry') v = ruleEntry(a).localeCompare(ruleEntry(b), 'en', { numeric: true });
  else if (key === 'target') v = firstTarget(a).localeCompare(firstTarget(b), 'en', { numeric: true });
  else if (key === 'bytes') v = (Number(a.month_bytes) || 0) - (Number(b.month_bytes) || 0);
  else v = a.port - b.port;
  return (dir === 'desc' ? -v : v) || a.port - b.port;
}
/* 端口范围：两头各自可空；填了但不合法的一头不生效，并给出提示 */
function rulesPortRange() {
  const parse = (v) => {
    const s = String(v == null ? '' : v).trim();
    if (!s) return { n: null, bad: false };
    const n = /^\d{1,5}$/.test(s) ? Number(s) : NaN;
    return n >= 1 && n <= 65535 ? { n, bad: false } : { n: null, bad: true };
  };
  const a = parse(state.rulesPortFrom), b = parse(state.rulesPortTo);
  let err = a.bad || b.bad ? '端口要在 1–65535 之间' : '';
  let from = a.n, to = b.n;
  if (from != null && to != null && from > to) { err = '起始端口比结束端口大'; from = to = null; }
  return { from, to, err, on: from != null || to != null };
}
/* 规则开在哪些地区（没写地区的规则算默认地区） */
const ruleRegionCodes = (r) => ruleEntries(r).map(([c]) => c);
/* 可以按地区筛选的地区：规则用到的 + 开放的，按地区表的顺序 */
function rulesRegionOptions() {
  const used = new Set(state.rules.flatMap(ruleRegionCodes));
  const R = state.regions || { all: [], offered: [] };
  const have = new Set([...(R.offered || []), ...used]);
  return (R.all || []).map((x) => x.code).filter((c) => have.has(c));
}
const rulesShowRegions = () => rulesRegionOptions().length > 1;
/** 筛选：搜索、状态、地区、端口范围。每组的数量按「其他条件」算，方便看切过去有几条 */
function rulesVisible() {
  const words = String(state.rulesQuery || '').toLowerCase().split(/\s+/).filter(Boolean);
  const pr = rulesPortRange();
  const f = state.rulesFilter;
  const opts = rulesRegionOptions();
  const regs = opts.length > 1 ? state.rulesRegions.filter((c) => opts.includes(c)) : [];
  const pass = (r, skip) => (!words.length || ruleMatches(r, words))
    && (skip === 'port' || ((pr.from == null || r.port >= pr.from) && (pr.to == null || r.port <= pr.to)))
    && (skip === 'status' || f === 'all' || ruleStatus(r).key === f)
    && (skip === 'region' || !regs.length || ruleRegionCodes(r).some((c) => regs.includes(c)));
  const counts = { all: 0, ok: 0, paused: 0, stopped: 0, warn: 0 };
  const regionCounts = {};
  state.rules.forEach((r) => {
    if (pass(r, 'status')) { counts.all++; counts[ruleStatus(r).key]++; }
    if (pass(r, 'region')) ruleRegionCodes(r).forEach((c) => { regionCounts[c] = (regionCounts[c] || 0) + 1; });
  });
  const list = state.rules.filter((r) => pass(r)).sort(rulesCmp);
  return { counts, regionCounts, list, port: pr };
}
/** 生效中的筛选条件（不含搜索），用于标签和「清除全部」 */
function rulesActiveFilters() {
  const out = [];
  if (state.rulesFilter !== 'all') out.push({ k: 'status', label: `状态：${filterLabel(state.rulesFilter)}` });
  const opts = rulesRegionOptions();
  const regs = opts.length > 1 ? state.rulesRegions.filter((c) => opts.includes(c)) : [];
  if (regs.length) out.push({ k: 'region', label: `地区：${regs.map(regionLabel).join('、')}` });
  const pr = rulesPortRange();
  if (pr.on) out.push({ k: 'port', label: `端口：${pr.from != null ? pr.from : 1}–${pr.to != null ? pr.to : 65535}` });
  return out;
}
/* 筛选和排序记在本机，刷新后还在（搜索词不记） */
const RULES_VIEW_KEY = 'rp-rules-view';
function loadRulesView() {
  if (state.rulesViewLoaded) return;
  state.rulesViewLoaded = true;
  let v = null;
  try { v = JSON.parse(localStorage.getItem(RULES_VIEW_KEY) || 'null'); } catch (_) { v = null; }
  if (!v || typeof v !== 'object') return;
  if (RULE_FILTERS.some(([k]) => k === v.status)) state.rulesFilter = v.status;
  if (Array.isArray(v.regions)) state.rulesRegions = v.regions.filter((c) => typeof c === 'string' && c.length <= 16).slice(0, 32);
  if (typeof v.from === 'string' && v.from.length <= 6) state.rulesPortFrom = v.from;
  if (typeof v.to === 'string' && v.to.length <= 6) state.rulesPortTo = v.to;
  if (v.sort && RULE_SORTS.some(([s]) => s === `${v.sort.key}:${v.sort.dir}`)) state.rulesSort = { key: v.sort.key, dir: v.sort.dir };
}
function saveRulesView() {
  const v = { status: state.rulesFilter, regions: state.rulesRegions, from: state.rulesPortFrom, to: state.rulesPortTo, sort: state.rulesSort };
  try { localStorage.setItem(RULES_VIEW_KEY, JSON.stringify(v)); } catch (_) {}
}
const selectedRules = () => state.rules.filter((r) => state.rulesSel.has(String(r.id)));

function rulesToolbar(me, hasPlan, full) {
  const rules = state.rules;
  const addBtn = hasPlan
    ? html`<button type="button" class="btn btn-primary" id="add-rule-btn" data-action="rule-add"${full ? raw(` aria-disabled="true" data-why="端口已用满（${me.rules_used}/${me.ports}），请删除不用的规则或升级套餐"`) : ''}>${icon('plus')}添加规则</button>`
    : html`<a class="btn btn-primary" id="add-rule-btn" href="#/buy">购买套餐</a>`;
  return html`<div class="rtools">
    <div class="rtools-main">
      ${addBtn}
      ${hasPlan ? html`<button type="button" class="btn" data-action="rules-import" data-focus-key="rules-import">${icon('upload')}批量导入</button>` : ''}
      ${rules.length ? html`<button type="button" class="btn" id="rules-export-btn" data-action="rules-menu" data-menu="export" aria-haspopup="menu" aria-expanded="false" aria-controls="rules-menu" data-focus-key="rules-export" title="把规则复制到剪贴板">${icon('copy')}批量导出${icon('chevronDown', 'btn-caret')}</button>
      <button type="button" class="btn" id="rules-batch-btn" data-action="rules-menu" data-menu="batch" aria-haspopup="menu" aria-expanded="false" aria-controls="rules-menu" data-focus-key="rules-batch" data-needs-sel>${icon('toggle')}批量切换${icon('chevronDown', 'btn-caret')}</button>
      <button type="button" class="btn" id="rules-test-btn" data-action="rules-batch-test" data-focus-key="rules-test" data-needs-sel>${icon('activity')}测试选中</button>
      <button type="button" class="btn" data-action="rules-copy-entries" data-needs-sel title="把选中规则的 入口:端口 一行一个复制">${icon('copy')}复制入口</button>
      <button type="button" class="btn btn-del" id="rules-del-btn" data-action="rules-batch-delete" data-focus-key="rules-del" data-needs-sel>${icon('trash')}删除选中</button>` : ''}
    </div>
    ${rules.length ? html`<div class="rtools-end">
      <span class="rsel" data-sel-info hidden><span>已选 <span class="num" data-sel-n>0</span> 条</span><button type="button" class="btn-link rsel-clear" data-action="rules-clear-sel">取消选择</button></span>
    </div>` : ''}
  </div>`;
}
/* 筛选栏：搜索、状态、入口地区、端口范围。p：d 桌面筛选栏，m 手机抽屉（两处共用 state） */
function rulesFilterFields(p) {
  const regs = rulesShowRegions() ? rulesRegionOptions() : [];
  return html`<div class="rf-grid">
    <div class="rf-field rf-search">
      <label class="rf-label" for="rf-q-${p}">搜索</label>
      <span class="rsearch-field">${icon('search')}<input class="input" type="search" id="rf-q-${p}" data-rf-input="q" value="${state.rulesQuery}" placeholder="端口、备注、入口或目标" autocomplete="off" spellcheck="false" enterkeyhint="search"${p === 'd' ? raw(' aria-keyshortcuts="/"') : ''}></span>
    </div>
    <div class="rf-field">
      <span class="rf-label" id="rf-st-${p}">状态</span>
      <div class="rf-chips" role="group" aria-labelledby="rf-st-${p}">${RULE_FILTERS.map(([k, l]) => html`<button type="button" class="filter-btn" data-action="rules-status" data-filter="${k}" data-rf-status="${k}" aria-pressed="false">${l}<span class="count">0</span></button>`)}</div>
    </div>
    ${regs.length ? html`<div class="rf-field">
      <span class="rf-label" id="rf-rg-${p}">入口地区<span class="rf-label-sub">可多选</span></span>
      <div class="rf-chips" role="group" aria-labelledby="rf-rg-${p}">${regs.map((c) => html`<button type="button" class="filter-btn" data-action="rules-region" data-region="${c}" data-rf-region="${c}" aria-pressed="false">${regionLabel(c)}<span class="count">0</span></button>`)}</div>
    </div>` : ''}
    <div class="rf-field">
      <span class="rf-label" id="rf-pt-${p}">端口范围</span>
      <div class="rf-port" role="group" aria-labelledby="rf-pt-${p}">
        <label class="sr-only" for="rf-from-${p}">起始端口</label><input class="input num" id="rf-from-${p}" data-rf-input="from" inputmode="numeric" maxlength="5" placeholder="1" value="${state.rulesPortFrom}" autocomplete="off" aria-describedby="rf-err-${p}">
        <span class="rf-port-to" aria-hidden="true">到</span>
        <label class="sr-only" for="rf-to-${p}">结束端口</label><input class="input num" id="rf-to-${p}" data-rf-input="to" inputmode="numeric" maxlength="5" placeholder="65535" value="${state.rulesPortTo}" autocomplete="off" aria-describedby="rf-err-${p}">
      </div>
      <p class="rf-err" id="rf-err-${p}" data-rf-err aria-live="polite"></p>
    </div>
  </div>`;
}
function rulesFilterPanel() {
  return html`<div class="rfilter" id="rules-filter" role="search" aria-label="筛选规则">
    ${rulesFilterFields('d')}
    <div class="rf-foot" data-rf-foot></div>
  </div>`;
}
/** 筛选控件的选中状态、数量、错误提示和标签跟着 state 走（不重画控件，焦点和输入法不受影响） */
function syncRulesFilters(v) {
  const { counts, regionCounts, list, port } = v || rulesVisible();
  const total = state.rules.length;
  $$('[data-rf-status]').forEach((b) => {
    const k = b.dataset.rfStatus, on = state.rulesFilter === k, n = counts[k] || 0;
    b.setAttribute('aria-pressed', on ? 'true' : 'false');
    b.classList.toggle('is-zero', !n && !on);
    const c = b.querySelector('.count'); if (c) c.textContent = String(n);
  });
  $$('[data-rf-region]').forEach((b) => {
    const k = b.dataset.rfRegion, on = state.rulesRegions.includes(k), n = regionCounts[k] || 0;
    b.setAttribute('aria-pressed', on ? 'true' : 'false');
    b.classList.toggle('is-zero', !n && !on);
    const c = b.querySelector('.count'); if (c) c.textContent = String(n);
  });
  $$('[data-rf-err]').forEach((el) => { el.textContent = port.err; });
  $$('[data-rf-input="from"], [data-rf-input="to"]').forEach((inp) => {
    const bad = !!port.err && !!inp.value.trim();
    if (bad) inp.setAttribute('aria-invalid', 'true'); else inp.removeAttribute('aria-invalid');
  });
  const active = rulesActiveFilters();
  const n = active.length + (state.rulesQuery ? 1 : 0);
  $$('[data-rf-foot]').forEach((el) => setHTML(el, html`${active.map((x) => html`<button type="button" class="fchip" data-action="rules-filter-clear" data-k="${x.k}" aria-label="去掉筛选：${x.label}">${x.label}${icon('close')}</button>`)}${n ? html`<button type="button" class="btn-link rf-clear" data-action="rules-clear-all">清除全部筛选</button>` : html`<span class="rf-hint">按 <kbd>/</kbd> 搜索</span>`}<span class="rf-sum" aria-live="polite">${list.length === total ? html`共 <span class="num">${total}</span> 条` : html`显示 <span class="num">${list.length}</span> / 共 <span class="num">${total}</span> 条`}</span>`));
  $$('[data-rf-trigger]').forEach((el) => { el.textContent = n ? `筛选（${n}）` : '筛选'; });
  $$('.rmbar-filter').forEach((b) => b.classList.toggle('is-on', n > 0));
  $$('[data-rf-apply]').forEach((b) => { b.textContent = `显示 ${list.length} 条结果`; });
}
/** 把输入框的值同步回 state（清除筛选后用） */
function setRulesInputs() {
  $$('[data-rf-input]').forEach((inp) => {
    const k = inp.dataset.rfInput;
    inp.value = k === 'q' ? state.rulesQuery : k === 'from' ? state.rulesPortFrom : state.rulesPortTo;
  });
}
/* 手机：筛选放在底部抽屉里，改动马上作用到后面的列表 */
function openRulesFilterSheet() {
  openModal({
    title: '筛选规则',
    size: 'sheet',
    body: rulesFilterFields('m'),
    foot: html`<button type="button" class="btn" data-action="rules-clear-all">清除</button><button type="button" class="btn btn-primary" data-action="modal-close" data-rf-apply data-autofocus>显示结果</button>`,
    returnFocus: () => $('[data-focus-key="rules-filter-m"]'),
  });
  syncRulesFilters();
}
function rulesMobileBar() {
  return html`<div class="rmbar">
    <div class="rmbar-row">
      <label class="rmbar-all"><input type="checkbox" class="rcheck" data-change="rule-select-all" data-all>全选</label>
      <span class="rmbar-count" id="rules-count-m"></span>
    </div>
    <button type="button" class="btn rmbar-filter" data-action="rules-filter-open" data-focus-key="rules-filter-m" aria-haspopup="dialog">${icon('filter')}<span data-rf-trigger>筛选</span></button>
    <span class="select-wrap"><select class="select" id="rules-sort-m" data-change="rules-sort-select" aria-label="排序方式">${RULE_SORTS.map(([v, l]) => html`<option value="${v}">${l}</option>`)}</select>${icon('chevronDown')}</span>
  </div>`;
}
function rulesTable(list) {
  const showRegions = multiRegion() || state.rules.some((r) => (r.regions || []).length > 1);
  const maxBytes = Math.max(1, ...state.rules.map((r) => Number(r.month_bytes) || 0));
  const s = state.rulesSort;
  const sortTh = (key, label, cls = '') => {
    const on = s.key === key;
    return html`<th scope="col"${attrs({ class: cls, 'aria-sort': on ? (s.dir === 'asc' ? 'ascending' : 'descending') : '' })}><button type="button" class="th-sort" data-action="rules-sort" data-key="${key}" data-focus-key="sort-${key}">${label}${icon(on ? (s.dir === 'asc' ? 'arrowUp' : 'arrowDown') : 'sort')}</button></th>`;
  };
  return html`<div class="table-wrap"><table class="table rtable">
    <thead><tr>
      <th scope="col" class="t-check"><label class="rcheck-hit"><input type="checkbox" class="rcheck" data-change="rule-select-all" data-all aria-label="全选列表中的规则"></label></th>
      ${sortTh('name', '规则名')}
      ${showRegions ? html`<th scope="col">地区</th>` : ''}
      ${sortTh('entry', '入口')}
      ${sortTh('target', '出口')}
      ${sortTh('bytes', '已用流量', 't-right')}
      <th scope="col">状态</th>
      <th scope="col" class="t-right">操作</th>
    </tr></thead>
    <tbody>${list.map((r) => rulesRow(r, showRegions, maxBytes))}</tbody>
  </table></div>`;
}
function rulesRow(r, showRegions, maxBytes) {
  const st = ruleStatus(r);
  const ts = ruleTargets(r);
  const all = ts.map((t) => fmtTarget(t.host, t.port)).join('\n');
  const lines = ruleEntries(r);
  const name = ruleName(r);
  const id = String(r.id);
  const sel = state.rulesSel.has(id);
  const bytes = Number(r.month_bytes) || 0;
  const cls = [r.enabled ? '' : 'is-dim', sel ? 'is-selected' : ''].filter(Boolean).join(' ');
  return html`<tr${attrs({ class: cls })} data-row="${id}">
    <td class="t-check"><label class="rcheck-hit"><input type="checkbox" class="rcheck" data-change="rule-select" data-id="${id}" aria-label="选择 ${name}"${sel ? raw(' checked') : ''}></label></td>
    <td class="t-name"><span class="rname${r.remark ? '' : ' is-auto'}" title="${name}">${name}</span><span class="rname-sub">${r.remark ? html`端口 <span class="num">${r.port}</span>` : '未填备注'}</span></td>
    ${showRegions ? html`<td data-label="地区"><span class="rlines">${lines.map(([c]) => html`<span class="rline"><span class="tag">${regionLabel(c)}</span></span>`)}</span></td>` : ''}
    <td data-label="入口"><span class="rlines">${lines.map(([c, entry]) => html`<span class="rline">${entry ? html`<span class="rentry"><span class="mono od-truncate" title="${entry}">${entry}</span><button type="button" class="icon-btn icon-btn-sm" data-action="copy" data-copy="${entry}" aria-label="复制${showRegions ? regionLabel(c) : ''}入口 ${entry}" title="复制入口">${icon('copy')}</button></span>` : html`<span class="subtle">—</span>`}</span>`)}</span></td>
    <td data-label="出口"><div class="rtarget"><span class="mono od-truncate" title="${all}">${ts.length ? fmtTarget(ts[0].host, ts[0].port) : '—'}</span>${ts.length > 1 || r.proxy_protocol ? html`<span class="cell-tags">${ts.length > 1 ? html`<span class="tag tag-accent" title="${all}">+${ts.length - 1}</span><span class="tag" title="负载均衡策略">${BALANCE_NAMES[r.balance] || '随机'}</span>` : ''}${r.proxy_protocol ? html`<span class="tag" title="发送 Proxy Protocol ${PP_NAMES[r.proxy_protocol] || ''}">PROXY ${PP_SHORT[r.proxy_protocol] || ''}</span>` : ''}</span>` : ''}</div></td>
    <td data-label="已用流量" class="t-right"><span class="rbytes"><span class="num">${fmtBytes(bytes)}</span><span class="meter rbytes-bar" aria-hidden="true"><span class="meter-fill" data-pct="${(bytes / maxBytes) * 100}"></span></span>${r.stats_since ? html`<span class="rbytes-since" title="统计在 ${fmtDateTime(r.stats_since)} 清空过，从那时起算">自 ${fmtShortTime(r.stats_since)} 起</span>` : ''}</span></td>
    <td data-label="状态"><div class="rstatus"><span class="status ${st.cls}">${icon(st.ic)}${st.label}</span>${r.problem && st.key !== 'paused' ? html`<span class="rproblem">${r.problem}</span>` : ''}</div></td>
    <td class="t-actions"><span class="t-actions-inner">
      <button type="button" class="btn btn-ghost btn-sm ract" data-action="rule-toggle" data-id="${id}" data-focus-key="toggle-${id}" title="${r.enabled ? '暂停' : '启用'}">${icon(r.enabled ? 'pause' : 'play')}<span class="ract-label">${r.enabled ? '暂停' : '启用'}</span></button>
      <button type="button" class="btn btn-ghost btn-sm ract" data-action="rule-test" data-id="${id}" data-focus-key="test-${id}" title="测试出口连通性">${icon('activity')}<span class="ract-label">测试</span></button>
      <button type="button" class="btn btn-ghost btn-sm ract" data-action="rule-edit" data-id="${id}" data-focus-key="edit-${id}" title="修改">${icon('edit')}<span class="ract-label">修改</span></button>
      <button type="button" class="btn btn-ghost btn-sm ract" data-action="rule-dup" data-id="${id}" data-focus-key="dup-${id}" title="复制为新规则：带上目标和设置，端口另填" aria-label="复制 ${name} 为新规则">${icon('copy')}<span class="ract-label">复制</span></button>
      <button type="button" class="btn btn-ghost-danger btn-sm ract" data-action="rule-delete" data-id="${id}" data-focus-key="del-${id}" title="删除">${icon('trash')}<span class="ract-label">删除</span></button>
    </span></td>
  </tr>`;
}
/* 清空规则统计：只影响规则列表里的「已用流量」，不改套餐流量和计费 */
function confirmClearStats(rs, after) {
  const names = rs.slice(0, 5).map((r) => (r.remark ? `${r.remark}（${r.port}）` : `端口 ${r.port}`)).join('、');
  const all = rs.length === (state.rules || []).length;
  confirmDialog({
    title: all ? '清空全部规则的流量统计？' : `清空选中 ${rs.length} 条规则的流量统计？`,
    message: html`<p>${all ? '所有规则' : html`<strong>${names}</strong>${rs.length > 5 ? ` 等 ${rs.length} 条规则` : ''}`}的「已用流量」会归零，从现在起重新统计；下个月 1 号照常从零开始。</p><p class="modal-note">只清空规则列表里的统计数字。套餐的本月已用流量和计费不变，清空不会多出可用流量。</p>`,
    confirmText: '清空统计',
    onConfirm: async () => {
      const res = await api('POST', '/api/rules/stats/clear', { ids: rs.map((r) => Number(r.id)) });
      toast(`已清空 ${res && res.cleared ? res.cleared : rs.length} 条规则的流量统计`);
      state.rulesSel = new Set();
      await refreshRules();
      if (after) after();
    },
    focusAfter: () => $('[data-focus-key="rules-stats"]') || $('#main .page-title'),
  });
}
/* 统计数据：近 24 小时和本月的实际用量（全部规则合计 + 每条规则） */
async function openTrafficStats(btn) {
  const dlg = openModal({
    title: '流量统计', size: 'lg', returnFocus: btn,
    body: html`<div id="tstats" aria-busy="true"><span class="sr-only">正在加载…</span>${skeletonRows(3)}</div>`,
    foot: html`${(state.rules || []).length ? html`<button type="button" class="btn" data-action="rules-stats-clear-all">${icon('refresh')}清空全部规则统计</button>` : ''}<button type="button" class="btn btn-primary" data-action="modal-close">关闭</button>`,
  });
  let d;
  try {
    d = await api('GET', '/api/traffic/summary');
  } catch (e) {
    if (e.status === 401) { onUnauthorized(); return; }
    setHTML($('#tstats', dlg), html`<div class="alert alert-danger" role="alert">${icon('alert')}<div class="alert-body">${e.message || '加载失败，请稍后再试'}</div></div>`);
    return;
  }
  const box = $('#tstats', dlg);
  if (!box || !dlg.open) return;
  box.removeAttribute('aria-busy');
  const q = d.quota || {};
  const monthNo = Number(String(d.month_key || '').slice(5)) || '';
  let quotaLine = '';
  if (q.metered) quotaLine = html`购买的流量还剩 <span class="num">${fmtBytes(q.left)}</span>`;
  else if (Number(q.quota) > 0) quotaLine = html`套餐额度已用 <span class="num">${fmtBytes(q.used)}</span> / <span class="num">${fmtBytes(q.quota)}</span>`;
  const daySub = d.day_since
    ? html`从 <span class="num">${fmtShortTime(d.day_since)}</span> 开始统计`
    : html`<span class="num">${fmtShortTime(d.from)}</span> 至今`;
  const rules = (d.rules || []).slice().sort((a, b) => (Number(b.month) || 0) - (Number(a.month) || 0) || (Number(b.day) || 0) - (Number(a.day) || 0) || a.port - b.port);
  const gone = d.gone || [0, 0];
  const nameOf = (r) => (r.remark ? html`<span class="tstats-name">${r.remark}</span><span class="tstats-port num">${r.port}</span>` : html`<span class="tstats-name num">端口 ${r.port}</span>`);
  setHTML(box, html`
    <div class="tstats-tiles">
      <div class="tstats-tile"><span class="tstats-label">近 24 小时</span><span class="tstats-value num">${fmtBytes(d.day)}</span><span class="tstats-sub">${daySub}</span></div>
      <div class="tstats-tile"><span class="tstats-label">本月${monthNo ? `（${monthNo} 月）` : ''}</span><span class="tstats-value num">${fmtBytes(d.month)}</span><span class="tstats-sub">${quotaLine || '上传 + 下载合计'}</span></div>
    </div>
    ${rules.length || gone[1] ? html`<div class="table-wrap tstats-table"><table class="table">
      <thead><tr><th scope="col">规则</th><th scope="col" class="t-right">近 24 小时</th><th scope="col" class="t-right">本月</th></tr></thead>
      <tbody>${rules.map((r) => html`<tr><td class="t-head"><span class="tstats-rule">${nameOf(r)}</span></td><td class="t-right num t-nowrap" data-label="近 24 小时">${fmtBytes(r.day)}</td><td class="t-right num t-nowrap" data-label="本月">${fmtBytes(r.month)}</td></tr>`)}
      ${gone[0] || gone[1] ? html`<tr class="is-dim"><td class="t-head"><span class="tstats-name">已删除的规则</span></td><td class="t-right num t-nowrap" data-label="近 24 小时">${fmtBytes(gone[0])}</td><td class="t-right num t-nowrap" data-label="本月">${fmtBytes(gone[1])}</td></tr>` : ''}</tbody>
    </table></div>` : html`<p class="subtle">还没有规则。</p>`}
    <p class="tstats-note">${icon('info')}<span>这里是实际用量，上传 + 下载合计，几分钟更新一次。规则列表里的「已用流量」清空后从清空时重新算，不影响这里的数字和套餐流量。</span></p>`);
}
/* 规则测试：同组每台服务器对每个出口 tcping 4 次 */
const PING_N = 4;
const fmtMs = (ms) => (ms === -2 ? '拒绝' : ms < 0 ? '超时' : `${ms < 10 ? ms.toFixed(1) : Math.round(ms)} ms`);
const pingLevel = (ms) => (ms < 0 ? 'is-bad' : ms >= 200 ? 'is-slow' : ms >= 100 ? 'is-mid' : 'is-ok');
function pingSummary(ms) {
  const ok = ms.filter((x) => x >= 0);
  return { avg: ok.length ? ok.reduce((a, b) => a + b, 0) / ok.length : -1, lost: ms.length - ok.length };
}
function ruleTestBody(v) {
  const byRule = new Map(v.rules.map((id) => [id, []]));
  for (const p of v.parts || []) (byRule.get(p.rule_id) || byRule.set(p.rule_id, []).get(p.rule_id)).push(p);
  const head = html`<thead><tr><th scope="col">服务器</th><th scope="col">出口</th><th scope="col">${PING_N} 次延迟</th><th scope="col" class="t-right">平均</th><th scope="col" class="t-right">丢包</th></tr></thead>`;
  const rows = (p) => {
    if (p.state === 'waiting' || p.state === 'running') {
      return html`<tr class="rt-pending"><td class="t-head mono">${p.server}</td><td colspan="4" data-label="结果"><span class="dot pulse" aria-hidden="true"></span>${p.state === 'waiting' ? '等待服务器领取…' : '测试中…'}</td></tr>`;
    }
    if (p.err) return html`<tr><td class="t-head mono">${p.server || '—'}</td><td colspan="4" data-label="结果"><span class="status status-danger">${icon('alert')}${p.err}</span></td></tr>`;
    return (p.targets || []).map((t) => {
      if (t.err) return html`<tr><td class="t-head mono">${p.server}</td><td class="mono" data-label="出口">${t.target}</td><td colspan="3" data-label="结果"><span class="status status-danger">${icon('alert')}${t.err}</span></td></tr>`;
      const ms = t.ms || [];
      const sum = pingSummary(ms);
      return html`<tr><td class="t-head mono">${p.server}</td><td class="mono" data-label="出口"><span title="${t.addr ? `解析到 ${t.addr}` : ''}">${t.target}</span></td><td class="num" data-label="${PING_N} 次延迟"><span class="rt-pings">${ms.map((x) => html`<span class="rt-ms ${pingLevel(x)}" title="${x === -2 ? '对方拒绝连接：主机能连上，但这个端口没有服务在监听' : x < 0 ? '2 秒内没有连上' : ''}">${fmtMs(x)}</span>`)}</span></td><td class="t-right num t-nowrap rt-avg ${pingLevel(sum.avg)}" data-label="平均">${sum.avg < 0 ? '不通' : fmtMs(sum.avg)}</td><td class="t-right num t-nowrap${sum.lost ? ' rt-lost' : ''}" data-label="丢包">${sum.lost}/${ms.length || PING_N}</td></tr>`;
    });
  };
  const sections = [...byRule.entries()].map(([id, parts]) => {
    const r = findRule(String(id)) || { port: '?', remark: '' };
    return html`<section class="rt-rule" aria-label="${ruleName(r)}"><h3 class="rt-title">${ruleName(r)}${r.remark ? html` <span class="subtle num">端口 ${r.port}</span>` : ''}</h3>
      <div class="table-wrap"><table class="table rt-table">${head}<tbody>${parts.map(rows)}</tbody></table></div></section>`;
  });
  return html`<p class="help rt-note">${v.done ? '' : html`<span class="dot pulse" aria-hidden="true"></span>`}从规则所在的每台入口服务器，对每个出口建立 ${PING_N} 次 TCP 连接（间隔 1 秒），显示连接耗时。「超时」是 2 秒内没连上，「拒绝」是主机在但端口没有服务。</p>${sections}`;
}
async function openRuleTest(ids, btn) {
  if (!ids.length) return;
  let v;
  try {
    v = await withBusy(btn, '测试中…', () => api('POST', '/api/rules/test', { ids: ids.map(Number) }));
  } catch (e) { handleActionError(e); return; }
  const dlg = openModal({
    title: ids.length > 1 ? `测试 ${ids.length} 条规则` : '测试规则', size: 'xl', returnFocus: btn,
    body: html`<div id="rt-box" aria-live="polite">${ruleTestBody(v)}</div>`,
    foot: html`<button type="button" class="btn" data-action="rule-test-again" data-ids="${ids.join(',')}" id="rt-again"${v.done ? '' : raw(' disabled')}>${icon('refresh')}重新测试</button><button type="button" class="btn btn-primary" data-action="modal-close">关闭</button>`,
  });
  const started = Date.now();
  while (!v.done && dlg.open && Date.now() - started < 70000) {
    await new Promise((r) => setTimeout(r, 1000));
    if (!dlg.open) return;
    try { v = await api('GET', `/api/rules/test/${v.id}`); } catch (e) { if (e.status === 401) { onUnauthorized(); return; } break; }
    const box = $('#rt-box', dlg);
    if (box) setHTML(box, ruleTestBody(v));
  }
  const again = $('#rt-again', dlg);
  if (again) again.disabled = false;
}
/** 管理员把用户调到了别的组：入口已换，旧入口过一会儿停用；端口被占用的规则暂停 */
function movedNotice(rules) {
  const until = rules.map((r) => r.moved_until).filter(Boolean).map(toDate).sort((a, b) => b - a)[0];
  const taken = rules.filter((r) => r.port_taken).length;
  if (!until && !taken) return '';
  if (rules.some((r) => r.moved_hold)) {
    // 新线路上有端口冲突：入口继续走原线路，冲突解决后自动切换
    return html`<div class="alert alert-warn" role="status">${icon('alert')}<div class="alert-body">
      <p><strong>转发线路调整中，目前一切照旧。</strong>${taken} 条规则的端口在新线路上已被别人占用。修改这${taken > 1 ? '些' : '条'}规则换一个端口（或等端口空出来）后，你的入口域名会自动切到新线路；在那之前继续走原线路，不受影响。</p>
    </div></div>`;
  }
  return html`<div class="alert alert-warn" role="status">${icon('alert')}<div class="alert-body">
    ${until ? html`<p><strong>转发线路已调整。</strong>下面的入口域名已自动指向新线路，客户端不用改。如果客户端里填的不是下面显示的入口（比如服务器 IP），请在 <span class="num">${fmtShortTime(until)}</span> 前改过来，之后旧线路停止转发。</p>` : ''}
    ${taken ? html`<p>${taken} 条规则的端口在新线路上已被占用，暂停中。修改规则换一个端口即可恢复；端口空出来后也会自动恢复。</p>` : ''}
  </div></div>`;
}
function renderRules() {
  closeRulesMenu(false);
  const me = state.me, rules = state.rules;
  if (!state.rulesSel) state.rulesSel = new Set();
  const hasPlan = !!me.plan || !!me.admin;
  const full = hasPlan && !me.admin && me.rules_used >= me.ports;
  const headActions = html`<button type="button" class="btn" data-action="rules-refresh" data-focus-key="rules-refresh">${icon('refresh')}刷新</button><button type="button" class="btn" data-action="rules-stats" data-focus-key="rules-stats">${icon('barChart')}统计数据</button>`;
  setHTML(mainEl(), html`<div class="container rules-page">
    ${pageHead('转发规则', '每个端口一条规则，TCP 和 UDP 同时转发；改动 1 分钟内生效。', headActions)}
    <div class="rules-stack">
      ${planNotices(me)}
      ${movedNotice(rules)}
      ${rulesChips(me)}
      ${entryStrip(state.entries)}
      <section class="panel rules-panel" aria-labelledby="rules-h">
        <h2 class="sr-only" id="rules-h">规则列表</h2>
        ${rulesToolbar(me, hasPlan, full)}
        ${rules.length ? rulesFilterPanel() : ''}
        ${rules.length ? rulesMobileBar() : ''}
        <div id="rules-body"></div>
      </section>
    </div>
    ${rules.length ? html`<div class="rselbar" role="region" aria-label="批量操作" data-sel-info hidden>
      <span class="rselbar-count">已选 <span class="num" data-sel-n>0</span> 条</span>
      <button type="button" class="btn btn-sm" data-action="rules-menu" data-menu="batch" aria-haspopup="menu" aria-expanded="false" aria-controls="rules-menu" data-focus-key="rules-batch-m">${icon('toggle')}切换</button>
      <button type="button" class="btn btn-sm" data-action="rules-batch-test" data-focus-key="rules-test-m">${icon('activity')}测试</button>
      <button type="button" class="btn btn-sm btn-del" data-action="rules-batch-delete">${icon('trash')}删除</button>
      <button type="button" class="icon-btn" data-action="rules-clear-sel" aria-label="取消选择" title="取消选择">${icon('close')}</button>
    </div>` : ''}
    <div class="rmenu" id="rules-menu" role="menu" hidden></div>
    <p class="sr-only" id="rules-sel-live" aria-live="polite"></p>
  </div>`);
  drawRulesBody();
}
/** 只重画列表部分（筛选 / 搜索 / 排序时用），不动搜索框，输入法和焦点不受影响 */
function drawRulesBody() {
  const box = document.getElementById('rules-body');
  if (!box) return;
  const me = state.me, rules = state.rules;
  const hasPlan = !!me.plan || !!me.admin;
  const v = rulesVisible();
  const { list } = v;
  // 看不见的规则不保留选中，批量操作只作用于眼前的列表
  const ids = new Set(list.map((r) => String(r.id)));
  Array.from(state.rulesSel).forEach((id) => { if (!ids.has(id)) state.rulesSel.delete(id); });
  state.rulesList = list;
  const q = state.rulesQuery;
  const active = rulesActiveFilters();
  let body;
  if (!rules.length) {
    body = hasPlan
      ? emptyBlock({ ic: 'route', title: '还没有转发规则', text: `选一个 ${portRangeText()} 之间的端口，填上目标地址和端口就能开始转发，1 分钟内生效。`, actions: html`<button type="button" class="btn btn-primary" data-action="rule-add">${icon('plus')}添加第一条规则</button><button type="button" class="btn" data-action="rules-import">${icon('upload')}批量导入</button>` })
      : emptyBlock({ ic: 'route', title: '购买套餐后即可添加规则', text: '免费账户没有转发端口。', actions: html`<a class="btn btn-primary" href="#/buy">购买套餐</a><a class="btn" href="#/monitor">查看服务器带宽</a>` });
  } else {
    const why = [...active.map((x) => x.label), q ? `包含「${q}」` : ''].filter(Boolean).join('，');
    const clearLabel = active.length && q ? '清除筛选和搜索' : active.length ? '清除全部筛选' : '清空搜索';
    body = html`${rulesTable(list)}${list.length ? '' : emptyBlock({ ic: 'search', title: '没有符合条件的规则', text: `${why}：没有这样的规则。`, actions: html`<button type="button" class="btn" data-action="rules-clear-all" data-focus-key="rules-clear-all">${clearLabel}</button>` })}`;
  }
  setHTML(box, body);
  const cntM = document.getElementById('rules-count-m');
  if (cntM) cntM.textContent = list.length === rules.length ? `共 ${list.length} 条` : `显示 ${list.length} / 共 ${rules.length} 条`;
  const so = document.getElementById('rules-sort-m');
  if (so) so.value = `${state.rulesSort.key}:${state.rulesSort.dir}`;
  syncRulesFilters(v);
  syncRulesSelection();
}
/** 勾选变化时只同步表头复选框、行高亮和工具栏，不重画表格 */
function syncRulesSelection() {
  const list = state.rulesList || [];
  const sel = state.rulesSel;
  const n = sel.size;
  const allOn = list.length > 0 && list.every((r) => sel.has(String(r.id)));
  $$('input[data-all]').forEach((cb) => { cb.checked = allOn; cb.indeterminate = n > 0 && !allOn; cb.disabled = !list.length; });
  $$('#rules-body tr[data-row]').forEach((tr) => {
    const on = sel.has(tr.dataset.row);
    tr.classList.toggle('is-selected', on);
    const cb = tr.querySelector('input[data-change="rule-select"]');
    if (cb) cb.checked = on;
  });
  $$('[data-sel-info]').forEach((el) => { el.hidden = !n; });
  $$('[data-sel-n]').forEach((el) => { el.textContent = String(n); });
  $$('[data-needs-sel]').forEach((b) => {
    if (n) { b.removeAttribute('aria-disabled'); delete b.dataset.why; }
    else { b.setAttribute('aria-disabled', 'true'); b.dataset.why = '请先勾选要操作的规则'; }
  });
  const live = document.getElementById('rules-sel-live');
  if (live) live.textContent = n ? `已选 ${n} 条规则` : '';
}

/* 下拉菜单（状态筛选 / 批量切换）：固定定位在按钮下方，避免被表格滚动区裁掉 */
function rulesMenuItems(kind) {
  if (kind === 'status') {
    const { counts } = rulesVisible();
    return RULE_FILTERS.map(([k, l]) => {
      const on = state.rulesFilter === k;
      return html`<button type="button" class="rmenu-item" role="menuitemradio" aria-checked="${on ? 'true' : 'false'}" tabindex="-1" data-action="rules-status" data-filter="${k}"><span class="rmenu-check">${on ? icon('check') : ''}</span><span class="rmenu-text">${l}</span><span class="rmenu-count num">${counts[k]}</span></button>`;
    });
  }
  if (kind === 'export') {
    const nl = (state.rulesList || []).length, ns = state.rulesSel.size, na = state.rules.length;
    const item = (scope, ic, text, n, off) => html`<button type="button" class="rmenu-item" role="menuitem" tabindex="-1" data-action="rules-export" data-scope="${scope}"${off ? raw(' aria-disabled="true"') : ''}>${icon(ic)}<span class="rmenu-text">${text}</span><span class="rmenu-count num">${n}</span></button>`;
    return html`${item('all', 'copy', '导出全部', na, false)}${nl !== na ? item('list', 'filter', '导出筛选结果', nl, !nl) : ''}${item('sel', 'check', '导出选中', ns, !ns)}<p class="rmenu-note">复制到剪贴板，可以粘贴到 NyanPass 或「批量导入」</p>`;
  }
  const n = state.rulesSel.size;
  const edits = BATCH_FIELDS.filter(([k]) => k !== 'regions' || multiRegion());
  return html`<button type="button" class="rmenu-item" role="menuitem" tabindex="-1" data-action="rules-batch" data-op="enable">${icon('play')}<span class="rmenu-text">启用选中的 ${n} 条</span></button><button type="button" class="rmenu-item" role="menuitem" tabindex="-1" data-action="rules-batch" data-op="disable">${icon('pause')}<span class="rmenu-text">暂停选中的 ${n} 条</span></button><div class="rmenu-sep" role="separator"></div>${edits.map(([k, l]) => html`<button type="button" class="rmenu-item" role="menuitem" tabindex="-1" data-action="rules-batch-edit" data-field="${k}">${icon('edit')}<span class="rmenu-text">修改${l}</span></button>`)}<div class="rmenu-sep" role="separator"></div><button type="button" class="rmenu-item" role="menuitem" tabindex="-1" data-action="rules-copy-entries">${icon('copy')}<span class="rmenu-text">复制选中 ${n} 条的入口</span></button><button type="button" class="rmenu-item" role="menuitem" tabindex="-1" data-action="rules-batch-clear-stats">${icon('refresh')}<span class="rmenu-text">清空选中 ${n} 条的流量统计</span></button>`;
}
function openRulesMenu(kind, trigger) {
  closeRulesMenu(false);
  const menu = document.getElementById('rules-menu');
  if (!menu || !trigger) return;
  setHTML(menu, rulesMenuItems(kind));
  menu.setAttribute('aria-label', { status: '按状态筛选', export: '批量导出' }[kind] || '批量切换');
  menu.hidden = false;
  trigger.setAttribute('aria-expanded', 'true');
  state.rulesMenu = { kind, trigger };
  placeRulesMenu();
  const items = $$('.rmenu-item', menu);
  const first = items.find((i) => i.getAttribute('aria-checked') === 'true') || items[0];
  if (first) first.focus();
}
function closeRulesMenu(focusTrigger) {
  const m = state.rulesMenu;
  if (!m) return;
  state.rulesMenu = null;
  const menu = document.getElementById('rules-menu');
  if (menu) { menu.hidden = true; setHTML(menu, ''); }
  if (m.trigger.isConnected) {
    m.trigger.setAttribute('aria-expanded', 'false');
    if (focusTrigger) m.trigger.focus();
  }
}
function placeRulesMenu() {
  const m = state.rulesMenu;
  const menu = document.getElementById('rules-menu');
  if (!m || !menu) return;
  if (!m.trigger.isConnected) { closeRulesMenu(false); return; }
  const r = m.trigger.getBoundingClientRect();
  const w = menu.offsetWidth, h = menu.offsetHeight;
  const vw = document.documentElement.clientWidth, vh = window.innerHeight;
  let left = m.kind === 'status' ? r.right - w : r.left;
  left = Math.max(8, Math.min(left, vw - w - 8));
  let top = r.bottom + 4;
  if (top + h > vh - 8 && r.top - h - 4 > 8) top = r.top - h - 4;
  menu.style.left = `${Math.round(left)}px`;
  menu.style.top = `${Math.round(top)}px`;
}
function focusSelectAll() {
  const m = rulesMobile();
  const el = $(m ? '.rmbar input[data-all]' : '.rtable thead input[data-all]');
  // 手机上从底部操作条取消时不要把页面滚回顶部
  if (el && !el.disabled) el.focus({ preventScroll: m });
}

/** 批量启用 / 暂停 / 删除（POST /api/rules/batch），完成后刷新列表 */
async function rulesBatch(action) {
  const ids = selectedRules().map((r) => r.id);
  if (!ids.length) return;
  const res = await api('POST', '/api/rules/batch', { ids, action });
  const done = res && res.done != null ? res.done : ids.length;
  if (action === 'delete') state.rulesSel.clear();
  await refreshRules();
  const verb = { enable: '启用', disable: '暂停', delete: '删除' }[action];
  toast(`已${verb} ${done} 条规则，1 分钟内生效`);
}

/* 本页专用的键盘 / 指针 / 输入监听，离开页面时移除 */
function bindRulesPage(ctx) {
  const onKey = (e) => {
    if (state.route !== '/rules') return;
    const m = state.rulesMenu;
    if (m) {
      const items = $$('#rules-menu .rmenu-item');
      const i = items.indexOf(document.activeElement);
      if (e.key === 'Escape') { e.preventDefault(); closeRulesMenu(true); return; }
      if (e.key === 'Tab') { closeRulesMenu(false); return; }
      if (!items.length) return;
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        const next = i < 0 ? 0 : (i + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length;
        items[next].focus();
      } else if (e.key === 'Home' || e.key === 'End') {
        e.preventDefault();
        items[e.key === 'Home' ? 0 : items.length - 1].focus();
      }
      return;
    }
    const t = e.target;
    if (e.key === 'Escape' && t && t.dataset && t.dataset.rfInput === 'q' && t.value) { e.preventDefault(); t.value = ''; state.rulesQuery = ''; drawRulesBody(); return; }
    if (e.key === '/' && !e.ctrlKey && !e.metaKey && !e.altKey && !topDialog() && !rulesMobile()
      && !(t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)))) {
      const inp = document.getElementById('rf-q-d');
      if (inp) { e.preventDefault(); inp.focus(); inp.select(); }
    }
  };
  const onDown = (e) => {
    const m = state.rulesMenu;
    if (!m) return;
    const menu = document.getElementById('rules-menu');
    if ((menu && menu.contains(e.target)) || m.trigger.contains(e.target)) return;
    closeRulesMenu(false);
  };
  const onInput = (e) => {
    const t = e.target;
    const k = t && t.dataset && t.dataset.rfInput;
    if (!k || e.isComposing) return;
    if (k === 'q') {
      const q = t.value.trim();
      if (q === state.rulesQuery) return;
      state.rulesQuery = q;
    } else {
      const val = t.value.trim();
      if (k === 'from') state.rulesPortFrom = val; else state.rulesPortTo = val;
      saveRulesView();
    }
    drawRulesBody();
  };
  const onScroll = () => placeRulesMenu();
  const onResize = () => closeRulesMenu(false);
  document.addEventListener('keydown', onKey);
  document.addEventListener('pointerdown', onDown, true);
  document.addEventListener('input', onInput);
  document.addEventListener('compositionend', onInput);
  window.addEventListener('scroll', onScroll, true);
  window.addEventListener('resize', onResize);
  ctx.onCleanup(() => {
    document.removeEventListener('keydown', onKey);
    document.removeEventListener('pointerdown', onDown, true);
    document.removeEventListener('input', onInput);
    document.removeEventListener('compositionend', onInput);
    window.removeEventListener('scroll', onScroll, true);
    window.removeEventListener('resize', onResize);
    closeRulesMenu(false);
  });
}
const findRule = (id) => state.rules.find((r) => String(r.id) === String(id));
/** 套餐限速时规则表单的说明；没有限速返回空 */
function rateCapNote() {
  const cap = Number(state.me && state.me.traffic && state.me.traffic.rate_cap) || 0;
  return cap > 0 ? `你的套餐限速 ${cap} Mbps：账号下所有规则在每台服务器上合计最多 ${cap} Mbps，这里的单条限速不起作用。` : '';
}
const ruleBody = (r, patch = {}) => ({ port: r.port, targets: targetsText(r), balance: r.balance || 'rand', proxy_protocol: Number(r.proxy_protocol) || 0, rate_mbps: r.rate_mbps, remark: r.remark || '', enabled: r.enabled, ...patch });

/* rule：要修改的规则；copyFrom：复制为新规则时的原规则（目标和设置照搬，端口留空） */
function openRuleModal(rule, copyFrom) {
  const isEdit = !!rule;
  const r = rule || (copyFrom ? { ...copyFrom, port: '', enabled: true } : { port: '', targets: [], balance: 'rand', proxy_protocol: 0, rate_mbps: MAX_RATE, remark: '', enabled: true });
  const balance = r.balance || 'rand', pp = Number(r.proxy_protocol) || 0;
  const sel = (id, name, opts, cur, describedby) => html`<span class="select-wrap"><select class="select"${attrs({ id, name, 'aria-describedby': describedby })}>${opts.map(([v, l]) => html`<option value="${v}"${String(v) === String(cur) ? raw(' selected') : ''}>${l}</option>`)}</select>${icon('chevronDown')}</span>`;
  openModal({
    title: isEdit ? `修改规则 · 端口 ${rule.port}` : copyFrom ? `复制为新规则 · 来自端口 ${copyFrom.port}` : '添加转发规则',
    persistent: true,
    body: html`<form class="form" id="rule-form" data-form="rule"${attrs({ 'data-id': isEdit ? rule.id : '' })} novalidate>
      ${formErrorBox()}
      ${field({ id: 'rf-port', name: 'port', label: '端口', req: true, mono: true, inputmode: 'numeric', value: r.port, validate: 'port', placeholder: '例如 23456', help: `${portRangeText()} 之间任选一个没被占用的端口，TCP 和 UDP 同时转发。`, button: html`<button type="button" class="btn" data-action="random-port">随机</button>` })}
      <div class="field">
        <label class="label" for="rf-targets">目标地址<span class="req" aria-hidden="true">*</span></label>
        <textarea class="input mono textarea" id="rf-targets" name="targets" rows="3" data-validate="targets" aria-required="true" aria-describedby="rf-targets-help rf-targets-err" spellcheck="false" autocomplete="off" placeholder="${'1.1.1.1:443\n[2001:db8::1]:443\nexample.com:443'}">${targetsText(r)}</textarea>
        <p class="help" id="rf-targets-help">一行一个，写成 地址:端口；IPv6 写成 [地址]:端口；也可以填域名。最多 10 个，填多个时按「高级选项」里的策略分配连接。</p>${fieldError('rf-targets')}
      </div>
      ${regionField(isEdit || copyFrom ? r.regions : null)}
      ${field({ id: 'rf-rate', name: 'rate_mbps', label: '限速', req: true, mono: true, inputmode: 'numeric', value: r.rate_mbps, validate: 'rate', affix: 'Mbps', help: rateCapNote() || `1–${MAX_RATE}（${MAX_RATE / 1000} Gbps），默认 ${MAX_RATE}。服务器带宽由所有用户共享，限速是上限，不是保证。` })}
      ${field({ id: 'rf-remark', name: 'remark', label: '备注', opt: true, value: r.remark || '', validate: 'remark', maxlength: 40, placeholder: '例如 东京 Web 节点', help: '最多 40 个字，只有你自己看得到。' })}
      ${switchField({ name: 'enabled', checked: r.enabled, label: '启用', help: '关闭后保留规则和端口，但不转发流量。' })}
      <details class="adv"${balance !== 'rand' || pp ? raw(' open') : ''}>
        <summary>${icon('chevronDown')}高级选项</summary>
        <div class="adv-body">
          <div class="field"><label class="label" for="rf-balance">负载均衡策略</label>${sel('rf-balance', 'balance', [['rand', '随机'], ['fifo', '从上到下'], ['hash', 'IP 哈希']], balance, 'rf-balance-help')}
            <p class="help" id="rf-balance-help">只有一个目标时不起作用。随机：每个新连接随机选一个目标。从上到下：一直用最上面能连上的目标，连不上的跳过 30 秒再试。IP 哈希：按用户的 IP 固定分配，同一个 IP 总是连到同一个目标，适合需要会话保持的服务；某个目标连不上时，原本分到它的用户会暂时改到其他目标。UDP 没法判断目标是否可用，所以「从上到下」时 UDP 总是发给第一个目标。</p></div>
          <div class="field"><label class="label" for="rf-pp">发送 Proxy Protocol</label>${sel('rf-pp', 'proxy_protocol', [[0, '关闭'], [1, 'v1 (TCP)'], [2, 'v2 (TCP)'], [3, 'v2 (TCP+UDP)']], pp, 'rf-pp-help')}
            <p class="help" id="rf-pp-help">连接目标时先发一个 PROXY 头，让目标拿到用户的真实 IP。目标程序必须开启接收 Proxy Protocol，否则连接会失败。UDP：只在每个会话开始时单独发一个头，后面的包不带，目标程序要支持这种方式才有用。</p></div>
        </div>
      </details>
    </form>`,
    foot: html`<span class="foot-note">保存后 1 分钟内生效</span><button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn(isEdit ? '保存修改' : '添加规则', 'rule-form')}`,
  });
}

/* 批量修改：选中的规则统一改成同一个出口 / 入口地区 / 负载均衡策略 / Proxy Protocol / 限速。
   只改打开的项，其他保持每条规则原样。 */
const BATCH_FIELDS = [['targets', '出口'], ['regions', '入口地区'], ['balance', '负载均衡策略'], ['pp', 'Proxy Protocol'], ['rate', '限速']];
function openBatchEditModal(only) {
  const rs = selectedRules();
  if (!rs.length) return;
  const first = rs[0];
  const sel = (id, name, opts, cur) => html`<span class="select-wrap"><select class="select"${attrs({ id, name })}>${opts.map(([v, l]) => html`<option value="${v}"${String(v) === String(cur) ? raw(' selected') : ''}>${l}</option>`)}</select>${icon('chevronDown')}</span>`;
  const bodies = {
    targets: html`<label class="label" for="be-targets">新的目标地址</label>
      <textarea class="input mono textarea" id="be-targets" name="targets" rows="3" spellcheck="false" autocomplete="off" aria-describedby="be-targets-help" placeholder="${'1.1.1.1:443\n[2001:db8::1]:443\nexample.com:443'}">${targetsText(first)}</textarea>
      <p class="help" id="be-targets-help">一行一个，最多 10 个。选中的规则全部改成转发到这些目标（已填入第一条选中规则的目标）。</p>`,
    regions: regionField(first.regions),
    balance: html`<label class="label" for="be-balance">负载均衡策略</label>${sel('be-balance', 'balance', [['rand', '随机'], ['fifo', '从上到下'], ['hash', 'IP 哈希']], first.balance || 'rand')}
      <p class="help">只对有多个目标的规则起作用。</p>`,
    pp: html`<label class="label" for="be-pp">发送 Proxy Protocol</label>${sel('be-pp', 'proxy_protocol', [[0, '关闭'], [1, 'v1 (TCP)'], [2, 'v2 (TCP)'], [3, 'v2 (TCP+UDP)']], Number(first.proxy_protocol) || 0)}
      <p class="help">目标程序必须开启接收 Proxy Protocol，否则连接会失败。</p>`,
    rate: field({ id: 'be-rate', name: 'rate_mbps', label: '限速', mono: true, inputmode: 'numeric', value: first.rate_mbps || MAX_RATE, affix: 'Mbps', help: rateCapNote() || `1–${MAX_RATE}（${MAX_RATE / 1000} Gbps）。` }),
  };
  const names = rs.slice(0, 4).map((r) => (r.remark ? `${r.remark}（${r.port}）` : `端口 ${r.port}`)).join('、');
  openModal({
    title: `批量修改 ${rs.length} 条规则`, persistent: true,
    body: html`<form class="form" id="batch-form" data-form="rulesBatchEdit" novalidate>
      ${formErrorBox()}
      <p class="help">${names}${rs.length > 4 ? ` 等 ${rs.length} 条` : ''}。打开要修改的项，没打开的保持每条规则原样。</p>
      ${BATCH_FIELDS.filter(([k]) => k !== 'regions' || multiRegion()).map(([k, l]) => html`<div class="batch-sec${only === k ? ' is-on' : ''}">
        <label class="switch"><input class="vh-input" type="checkbox" role="switch" name="pick" value="${k}" data-change="batch-pick"${only === k ? raw(' checked') : ''}><span class="switch-track" aria-hidden="true"></span><span class="switch-text"><strong>修改${l}</strong></span></label>
        <div class="batch-sec-body field" id="be-sec-${k}"${only === k ? '' : raw(' hidden')}>${bodies[k]}</div>
      </div>`)}
    </form>`,
    foot: html`<span class="foot-note">保存后 1 分钟内生效</span><button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn(`修改 ${rs.length} 条`, 'batch-form')}`,
  });
  const box = only && document.querySelector(`#be-sec-${only} textarea, #be-sec-${only} select, #be-sec-${only} input`);
  if (box) setTimeout(() => box.focus(), 0);
}

function openImportModal() {
  openModal({
    title: '批量导入规则', size: 'lg', persistent: true,
    body: html`<form class="form" id="import-form" data-form="rulesImport" novalidate>
      ${formErrorBox()}
      <div class="field">
        <label class="label" for="imp-text">规则<span class="req" aria-hidden="true">*</span></label>
        <textarea class="input mono textarea" id="imp-text" name="text" rows="10" spellcheck="false" autocomplete="off" aria-describedby="imp-help" placeholder="${'日本#23456#1.2.3.4#443\n随机端口##example.com#443\n{"name":"多目标","listen_port":0,"dest":["1.1.1.1:443","[2001:db8::1]:443"]}'}"></textarea>
        <div class="help" id="imp-help">
          <p>一行一条，和 NyanPass 的批量导入格式相同，两种写法可以混用：</p>
          <ul class="help-list">
            <li><code>名称#监听端口#目标地址#目标端口</code>：监听端口留空表示随机。</li>
            <li>一行一个 JSON：NyanPass 或本面板「导出」的内容可以直接粘贴。<code>listen_port</code> 为 0 表示随机，<code>dest</code> 可以写多个目标。</li>
          </ul>
          <p>条数不限，只要不超过套餐的端口数；超出的部分不会导入，会逐条列出。</p>
        </div>
      </div>
      <div id="imp-result" aria-live="polite"></div>
    </form>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">关闭</button>${submitBtn('导入', 'import-form')}`,
  });
}
/* 批量导出：把规则（一行一个 JSON）复制到剪贴板。剪贴板写入要在点击的那一刻开始
   （Safari 等请求回来再写会被拒），所以把请求交给 ClipboardItem；不支持就请求回来再复制，
   还不行就弹框让人手动复制。 */
/** 导出到剪贴板。ports：只导出这些端口的规则（筛选结果 / 选中），不给就是全部 */
async function exportRules(btn, ports) {
  const want = ports ? new Set(ports.map(Number)) : null;
  const n = want ? want.size : state.rules.length;
  // 导出是一行一条规则（JSONL），按 listen_port 挑出要的行
  const pick = (t) => (want ? t.split('\n').filter((line) => {
    try { return want.has(Number(JSON.parse(line).listen_port)); } catch (_) { return false; }
  }).map((l) => `${l}\n`).join('') : t);
  const fetchText = () => fetch('/api/rules/export', { credentials: 'same-origin', headers: { 'X-Requested-With': 'realm-panel' } }).then((res) => {
    if (res.status === 401) { onUnauthorized(); throw new Error(''); }
    if (!res.ok) throw new Error('导出失败');
    return res.text();
  }).then(pick);
  const done = () => toast(`已复制 ${n} 条规则到剪贴板，可以直接粘贴到 NyanPass 或本面板的「批量导入」`);
  const textP = fetchText();
  textP.catch(() => {});
  try {
    if (window.isSecureContext && navigator.clipboard && navigator.clipboard.write && window.ClipboardItem) {
      try {
        const item = new ClipboardItem({ 'text/plain': textP.then((t) => new Blob([t], { type: 'text/plain' })) });
        await withBusy(btn, '导出中…', () => navigator.clipboard.write([item]));
        done();
        return;
      } catch (_) { /* 没让写，或者请求失败：下面再试一次，请求失败会在那里报出来 */ }
    }
    const text = await withBusy(btn, '导出中…', () => textP);
    let ok = false;
    try {
      if (window.isSecureContext && navigator.clipboard) { await navigator.clipboard.writeText(text); ok = true; }
    } catch (_) { ok = false; }
    if (ok) { done(); return; }
    showExport(text, n);
  } catch (e) { if (e.message) toast(e.message, 'error'); }
}
/** 复制选中规则的入口（每个地区一行 入口:端口） */
async function copySelectedEntries(btn) {
  const lines = [];
  selectedRules().slice().sort(rulesCmp).forEach((r) => ruleEntries(r).forEach(([, h]) => { if (h && !lines.includes(h)) lines.push(h); }));
  if (!lines.length) { toast('选中的规则还没有入口地址', 'error'); return; }
  await copyText(lines.join('\n'), btn, ` ${lines.length} 个入口`);
}
function showExport(text, n) {
  openModal({
    title: `导出的规则（${n} 条）`,
    body: html`<div class="field">
      <label class="label" for="exp-text">浏览器没让自动复制，请点下面的按钮，或全选后手动复制</label>
      <textarea class="input mono textarea" id="exp-text" rows="10" readonly spellcheck="false">${text}</textarea>
    </div>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">关闭</button><button type="button" class="btn btn-primary" data-action="copy-field" data-target="exp-text" data-copy-label=" ${n} 条规则" data-autofocus>${icon('copy')}复制</button>`,
  });
  const ta = document.getElementById('exp-text');
  if (ta) { ta.focus(); ta.select(); }
}

/* ---------- 12. 购买套餐 ---------- */
const planById = (id) => state.plans.find((p) => String(p.id) === String(id));
function payTypeSeg(pay, name, selected, changeKey, labelledby) {
  if (!pay || !pay.ready || !pay.types || !pay.types.length) {
    return html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body">在线支付暂未开放，请联系管理员。</div></div>`;
  }
  const usdtNote = pay.usdt_rate && pay.types.some(isUSDT)
    ? html`<p class="help">USDT 按实时汇率换算，当前 1 USDT ≈ ¥${trimNum(pay.usdt_rate, 4)}，下单后显示精确金额。</p>` : '';
  return html`<div class="seg" role="radiogroup"${attrs({ 'aria-labelledby': labelledby })}>${pay.types.map((t) => html`<label class="seg-item"><input class="vh-input" type="radio"${attrs({ name, value: t, checked: t === selected, 'data-change': changeKey })}><span class="seg-chip">${payLogo(t)}${payName(t)}</span></label>`)}</div>${usdtNote}`;
}
async function pageBuy(ctx) {
  setHTML(mainEl(), skeletonPage('购买套餐'));
  const [me, plansRes, pay] = await Promise.all([api('GET', '/api/me'), api('GET', '/api/plans'), api('GET', '/api/pay/types')]);
  if (ctx.stale()) return;
  state.me = me;
  state.plans = ((plansRes && plansRes.plans) || []).filter((p) => p.price_fen > 0 || p.metered).sort((a, b) => (a.sort - b.sort) || (a.price_fen - b.price_fen));
  state.months = plansRes && plansRes.months && plansRes.months.length ? plansRes.months : [1, 3, 6, 12];
  state.payTypes = pay || { types: [], ready: false };
  const b = state.buy;
  if (b.planId === 'metered') b.planId = (state.plans.find((p) => p.metered) || {}).id;
  if (!planById(b.planId)) b.planId = me.plan && planById(me.plan.id) ? me.plan.id : (planGroups(state.plans)[0] || [])[3]?.[0]?.id;
  if (!tbOK(b.tb)) b.tb = 1;
  if (!state.months.includes(b.months)) b.months = state.months[0];
  if (!state.payTypes.types.includes(b.payType)) b.payType = state.payTypes.types[0] || null;
  renderShell();
  renderBuy();
  requestQuote();
}
function currentPlanNote(me) {
  if (me.plan && me.plan.metered) {
    return html`<div class="alert alert-info">${icon('info')}<div class="alert-body">当前是「${me.plan.name}」套餐，剩余流量 <span class="num">${fmtBytes(trafficLeft(me))}</span>。再买的流量加到剩余里，每次买的从购买起 ${validDays(me.traffic)} 天内有效，先用快到期的。</div></div>`;
  }
  if (me.plan) {
    return html`<div class="alert alert-info">${icon('info')}<div class="alert-body">当前套餐「${me.plan.name}」，到期 <span class="num">${fmtDate(me.plan_expires)}</span>（还剩 ${Math.max(0, daysLeft(me.plan_expires))} 天）。选择同一套餐即为续费；换套餐时剩余时间按价值折算。${trafficLeft(me) > 0 ? `另有已购流量 ${fmtBytes(trafficLeft(me))}，套餐到期后自动改用按流量套餐继续使用。` : ''}</div></div>`;
  }
  if (me.plan_expires) {
    const grace = 7 + daysLeft(me.plan_expires);
    return html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body">套餐已于 <span class="num">${fmtDate(me.plan_expires)}</span> 到期，规则已停用。${grace > 0 ? `${grace} 天内续费可恢复全部规则。` : '到期超过 7 天的规则已被删除。'}</div></div>`;
  }
  return '';
}
function renderBuy() {
  const me = state.me, plans = state.plans, b = state.buy;
  if (!plans.length) {
    setHTML(mainEl(), html`<div class="container">${pageHead('购买套餐')}<div class="panel">${emptyBlock({ ic: 'cart', title: '暂时没有可购买的套餐', text: '请稍后再来，或联系管理员。' })}</div></div>`);
    return;
  }
  const curId = me.plan ? me.plan.id : null;
  const perTB = Number(me.traffic && me.traffic.fen_per_tb) || 0;
  const sel = planById(b.planId) || {};
  const hasMetered = plans.some((p) => p.metered), hasMonthly = plans.some((p) => !p.metered);
  const lead = hasMetered && hasMonthly ? `按流量套餐没有月费，按 TB 买流量，买后 ${validDays(state.me && state.me.traffic)} 天内有效；包月套餐可选 ${state.months.join('、')} 个月。功能都相同。`
    : hasMetered ? `没有月费，按 TB 买流量，买后 ${validDays(state.me && state.me.traffic)} 天内有效。` : `按月购买，可选 ${state.months.join('、')} 个月。所有套餐功能相同，只有端口数和每月流量不同。`;
  setHTML(mainEl(), html`<div class="container">
    ${pageHead('购买套餐', lead)}
    <div class="stack-lg">
      ${currentPlanNote(me)}
      <div class="buy-layout">
        <section aria-labelledby="pick-h">
          <h2 class="sr-only" id="pick-h">选择套餐</h2>
          ${planGroups(plans).map(([gid, title, note, list]) => html`<div class="plan-group">
          ${planGroups(plans).length > 1 ? html`<h3 class="plan-group-title" id="pg-${gid}">${title}${note ? html`<span class="plan-group-note">${note}</span>` : ''}</h3>` : ''}
          <div class="plan-options" role="radiogroup" aria-labelledby="${planGroups(plans).length > 1 ? `pg-${gid}` : 'pick-h'}">
            ${list.map((p) => html`<label class="plan-option"><input class="vh-input" type="radio"${attrs({ name: 'buy-plan', value: p.id, checked: String(p.id) === String(b.planId), 'data-change': 'buy-plan' })}>
              <span class="po-card">
                <span class="po-top"><span class="po-name">${p.name}</span><span class="po-radio" aria-hidden="true"></span></span>
                ${p.metered ? html`<span class="po-price"><span class="num">${fmtYuan(perTB)}</span><span class="per">/TB</span></span>
                <span class="po-specs">
                  <span class="po-spec"><span>转发端口</span><b><span class="num">${p.ports}</span> 个</b></span>
                  <span class="po-spec"><span>月费</span><b>没有</b></span>
                  <span class="po-spec"><span>流量</span><b>按 TB 买，${validDays(state.me && state.me.traffic)} 天有效</b></span>
                  ${cheaperTiers().map((x) => html`<span class="po-spec"><span>买 ${x.min_tb} TB 起</span><b><span class="num">${fmtYuan(x.fen_per_tb)}</span>/TB</b></span>`)}
                  ${p.rate_cap_mbps > 0 ? html`<span class="po-spec"><span>限速</span><b class="num">${p.rate_cap_mbps} Mbps</b></span>` : ''}
                </span>` : html`<span class="po-price"><span class="num">${fmtYuan(p.price_fen)}</span><span class="per">/月</span></span>
                <span class="po-specs">
                  <span class="po-spec"><span>转发端口</span><b><span class="num">${p.ports}</span> 个</b></span>
                  ${isBandwidthPlan(p) ? html`<span class="po-spec"><span>带宽</span><b class="num">${p.rate_cap_mbps} Mbps</b></span>
                  <span class="po-spec"><span>流量</span><b>不限</b></span>` : html`<span class="po-spec"><span>每月流量</span><b class="num">${fmtGB(p.traffic_gb)}</b></span>
                  ${p.rate_cap_mbps > 0 ? html`<span class="po-spec"><span>限速</span><b class="num">${p.rate_cap_mbps} Mbps</b></span>` : ''}`}
                </span>`}
                <span class="po-flags">${p.id === curId ? html`<span class="tag tag-accent">当前套餐</span>` : ''}${me.rules_used > p.ports ? html`<span class="tag">少于现有 ${me.rules_used} 条规则</span>` : ''}</span>
              </span></label>`)}
          </div></div>`)}
        </section>
        <aside class="panel checkout" aria-labelledby="checkout-h">
          <div class="panel-head"><h2 class="panel-title" id="checkout-h">结算</h2></div>
          <div class="panel-body">
            <div class="checkout-section" id="buy-amount">${buyAmount(sel)}</div>
            <div class="checkout-section"><span class="checkout-label" id="paytype-label">支付方式</span>
              ${payTypeSeg(state.payTypes, 'buy-paytype', b.payType, 'buy-paytype', 'paytype-label')}
            </div>
            <div class="quote-box" id="quote-box" aria-live="polite"></div>
            <div class="checkout-foot">
              <button type="button" class="btn btn-primary btn-lg btn-block" id="buy-pay-btn" data-action="buy-pay" disabled>去支付</button>
              <p class="help">支付宝或微信：跳转到支付页面付款，付完自动回到订单页。</p>
            </div>
          </div>
        </aside>
      </div>
    </div>
  </div>`);
}
/** 按带宽的套餐：不限流量、有限速的包月套餐 */
const isBandwidthPlan = (p) => !p.metered && !(p.traffic_gb > 0) && p.rate_cap_mbps > 0;
/** 购买页分组：包月（按流量额度）、按带宽、按流量 */
function planGroups(plans) {
  const groups = [
    ['metered', '按流量', '没有月费，按 TB 买', plans.filter((p) => p.metered)],
    ['monthly', '包月', '每月固定流量', plans.filter((p) => !p.metered && !isBandwidthPlan(p))],
    ['bandwidth', '按带宽', '不限流量，按速度买', plans.filter(isBandwidthPlan).sort((a, b) => a.rate_cap_mbps - b.rate_cap_mbps)],
  ];
  return groups.filter((g) => g[3].length);
}
const TB_CHOICES = [0.5, 1, 3, 10, 30];
function buyAmount(plan) {
  const b = state.buy;
  if (plan.metered) {
    const perTB = Number(state.me.traffic && state.me.traffic.fen_per_tb) || 0;
    return html`<span class="checkout-label" id="tb-label">购买流量</span>
      <div class="seg" role="radiogroup" aria-labelledby="tb-label">${TB_CHOICES.map((n) => html`<label class="seg-item"><input class="vh-input" type="radio"${attrs({ name: 'buy-tb', value: n, checked: n === b.tb, 'data-change': 'buy-tb' })}><span class="seg-chip">${n} TB</span></label>`)}</div>
      <div class="field"><label class="label" for="buy-tb">或者输入数量</label><span class="input-affix"><input class="input mono" id="buy-tb" type="text" inputmode="decimal" autocomplete="off" spellcheck="false" aria-describedby="buy-tb-help"${attrs({ value: String(b.tb) })}><span class="affix" aria-hidden="true">TB</span></span><p class="help" id="buy-tb-help">0.5–100 TB，按 0.5 TB 递增，每 TB ${fmtYuan(perTB)}（0.5 TB ${fmtYuan(Math.ceil(perTB / 2))}）${cheaperTiers().map((x) => `；${x.min_tb} TB 起每 TB ${fmtYuan(x.fen_per_tb)}`).join('')}。上传和下载都算流量。</p></div>`;
  }
  return html`<span class="checkout-label" id="months-label">购买时长</span>
    <div class="seg" role="radiogroup" aria-labelledby="months-label">${state.months.map((m) => html`<label class="seg-item"><input class="vh-input" type="radio"${attrs({ name: 'buy-months', value: m, checked: m === b.months, 'data-change': 'buy-months' })}><span class="seg-chip">${m} 个月</span></label>`)}</div>`;
}
let quoteSeq = 0;
async function requestQuote() {
  const b = state.buy, box = $('#quote-box'), btn = $('#buy-pay-btn');
  if (!box || !btn) return;
  const seq = ++quoteSeq;
  state.quote = null;
  btn.disabled = true;
  setHTML(btn, '去支付');
  const plan = planById(b.planId);
  if (plan && plan.metered) {
    if (!tbOK(b.tb)) {
      setHTML(box, html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body">请输入 0.5 到 100 之间、0.5 的整数倍的数量，例如 0.5、2、3.5。</div></div>`);
      return;
    }
    state.quote = { metered: true, tb: b.tb, per: fenPerTBFor(b.tb), amount_fen: trafficFen(b.tb), bulk: fenPerTBFor(b.tb) < (Number(state.me.traffic && state.me.traffic.fen_per_tb) || 0) };
    setHTML(box, trafficQuoteView(plan, state.quote));
    btn.disabled = !(state.payTypes && state.payTypes.ready && b.payType);
    setHTML(btn, `去支付 ${fmtYuan(state.quote.amount_fen)}`);
    return;
  }
  setHTML(box, html`<div class="sk-rows" aria-hidden="true"><span class="sk sk-line sk-w60"></span><span class="sk sk-line sk-w80"></span><span class="sk sk-line sk-w40"></span></div><span class="sr-only">正在计算价格…</span>`);
  try {
    const q = await api('POST', '/api/quote', { plan_id: b.planId, months: b.months });
    if (seq !== quoteSeq || !box.isConnected) return;
    state.quote = q;
    setHTML(box, quoteView(q));
    btn.disabled = !(state.payTypes && state.payTypes.ready && b.payType);
    setHTML(btn, `去支付 ${fmtYuan(q.amount_fen)}`);
  } catch (e) {
    if (seq !== quoteSeq) return;
    if (e.status === 401) { onUnauthorized(); return; }
    setHTML(box, html`<div class="alert alert-danger">${icon('alert')}<div class="alert-body"><p>价格计算失败：${e.message}</p><div class="alert-actions"><button type="button" class="btn btn-sm" data-action="quote-retry">${icon('refresh')}重试</button></div></div></div>`);
  }
}
function trafficQuoteView(plan, q) {
  const me = state.me, t = me.traffic || {};
  const timed = me.plan && !me.plan.metered;
  const after = trafficLeft(me) + q.tb * TIB;
  let note;
  if (timed) note = `你的「${me.plan.name}」套餐到 ${fmtDate(me.plan_expires)} 才到期。在那之前买的流量先存着，不扣；到期后自动改用「${plan.name}」（${plan.ports} 个端口），从这些流量里扣。注意流量从购买起 ${validDays(t)} 天内有效，套餐没到期前也照样计时，过期没用完的作废。`;
  else if (!(Number(t.bought) > 0)) note = `付款后立即生效：${plan.ports} 个端口，上传和下载都从流量里扣，用完规则暂停，再买就恢复。`;
  else note = `流量加到剩余流量里，从现在起 ${validDays(t)} 天内有效，先用快到期的。${t.over ? '暂停的规则会在 1 分钟内恢复。' : ''}`;
  return html`<dl class="kv">
      <div class="kv-row"><dt>类型</dt><dd>买流量</dd></div>
      <div class="kv-row"><dt>流量</dt><dd><span class="num">${q.tb}</span> TB · <span class="num">${fmtYuan(q.per)}/TB × ${q.tb}</span>${q.bulk ? html` <span class="tag tag-accent">批量价</span>` : ''}</dd></div>
      <div class="kv-row"><dt>付款后剩余</dt><dd class="num">${fmtBytes(after)}</dd></div>
      <div class="kv-row is-total"><dt>应付</dt><dd class="num">${fmtYuan(q.amount_fen)}</dd></div>
    </dl>
    <p class="help quote-note">${note}</p>
    ${!timed && me.rules_used > plan.ports ? html`<div class="alert alert-warn quote-note">${icon('alert')}<div class="alert-body">你现在有 ${me.rules_used} 条规则，「${plan.name}」只有 ${plan.ports} 个端口，请先删掉多出来的规则。</div></div>` : ''}`;
}
function quoteView(q) {
  const me = state.me;
  const plan = planById(state.buy.planId) || q.plan || {};
  const fromMetered = !!(me.plan && me.plan.metered);
  if (fromMetered) q = { ...q, change: false };
  const renew = !q.change && me.plan && String(me.plan.id) === String(plan.id);
  const kind = q.change ? '换套餐' : renew ? '续费' : '新购';
  let note = '';
  if (fromMetered) note = `付款后改用「${plan.name}」套餐。到期前不扣你买的流量；到期后自动换回「${me.plan.name}」，接着用剩下的流量。`;
  else if (q.change) note = `当前「${me.plan ? me.plan.name : ''}」还剩 ${Math.max(0, daysLeft(me.plan_expires))} 天，按价值折算为「${plan.name}」${q.credit_days} 天，已计入新的到期时间。`;
  else if (renew) note = `在当前到期时间 ${fmtDate(me.plan_expires)} 的基础上顺延 ${q.months} 个月。`;
  else if (me.plan_expires && 7 + daysLeft(me.plan_expires) > 0) note = '付款后套餐从现在开始计算，已停用的规则会在 1 分钟内恢复。';
  return html`<dl class="kv">
      <div class="kv-row"><dt>类型</dt><dd>${kind}</dd></div>
      <div class="kv-row"><dt>套餐</dt><dd>${plan.name} · <span class="num">${fmtYuan(plan.price_fen)} × ${q.months}</span> 个月</dd></div>
      ${q.change ? html`<div class="kv-row"><dt>剩余时间折算</dt><dd><span class="num">+${q.credit_days}</span> 天</dd></div>` : ''}
      <div class="kv-row"><dt>付款后到期</dt><dd class="num">${fmtDate(q.expires)}</dd></div>
      <div class="kv-row is-total"><dt>应付</dt><dd class="num">${fmtYuan(q.amount_fen)}</dd></div>
    </dl>
    ${note ? html`<p class="help quote-note">${note}</p>` : ''}
    ${q.keeps_traffic && !fromMetered ? html`<p class="help quote-note">已购流量（剩余 ${fmtBytes(trafficLeft(me))}）保留，套餐到期后继续使用。</p>` : ''}
    ${me.rules_used > plan.ports ? html`<div class="alert alert-warn quote-note">${icon('alert')}<div class="alert-body">你现在有 ${me.rules_used} 条规则，「${plan.name}」只有 ${plan.ports} 个端口，付款后多出的 ${me.rules_used - plan.ports} 条规则会被停用。</div></div>` : ''}`;
}

/* ---------- 13. 支付弹窗（二维码 + 倒计时 + 轮询） ---------- */
async function ensurePayTypes() {
  if (state.payTypes) return state.payTypes;
  try { state.payTypes = await api('GET', '/api/pay/types'); } catch (_) { state.payTypes = null; }
  return state.payTypes;
}
/* 易支付（支付宝 / 微信）：按易支付的常规做法跳到网关的支付页面，付完由网关跳回订单页 */
function goCashier(order) {
  const url = safeUrl(order.cashier, 'link');
  if (!url) { toast('支付页面暂时打不开，请稍后在「订单」页继续支付', 'error'); return; }
  toast('正在跳转到支付页面…', 'info');
  location.assign(url);
}
function openPayModal(order, ctx) {
  if (!order.usdt && !isUSDT(order.pay_type)) { goCashier(order); return; }
  if (state.pay && !state.pay.closed && state.pay.dlg) closeModal(state.pay.dlg, { noFocus: true });
  const s = {
    id: order.order_id, order, payType: order.pay_type,
    deadline: Date.now() + (Number(order.expires_in) || 600) * 1000,
    paid: false, loadingQR: false, closed: false, expiredDrawn: false, ctx,
  };
  state.pay = s;
  s.dlg = openModal({
    title: ctx.kind === 'reset' ? '支付流量重置' : isUSDT(order.pay_type) ? 'USDT 支付' : '扫码支付',
    size: 'sm', persistent: true,
    body: html`<div class="pay" data-pay></div>`,
    returnFocus: ctx.returnFocus,
    onClose: () => {
      s.closed = true;
      clearInterval(s.tick); clearTimeout(s.pollT);
      if (state.pay === s) state.pay = null;
      if (!s.paid) toast('订单已保留，可以在「订单」页继续支付', 'info');
    },
  });
  renderPayBody(s);
  s.tick = setInterval(() => updateCountdown(s), 1000);
  schedulePoll(s);
  if (!state.payTypes) ensurePayTypes().then(() => { if (!s.closed && !s.paid) renderPayBody(s); });
}
function countdownText(s) {
  const left = Math.max(0, Math.round((s.deadline - Date.now()) / 1000));
  const u = s.order && s.order.usdt;
  if (!left) return html`订单已超时取消`;
  const mm = String(Math.floor(left / 60)).padStart(2, '0'), ss = String(left % 60).padStart(2, '0');
  return html`请在 <span class="num">${mm}:${ss}</span> 内完成支付，超时订单自动取消`;
}
function renderPayBody(s) {
  const box = s.dlg && $('[data-pay]', s.dlg);
  if (!box) return;
  if (s.paid) {
    setHTML(box, paySuccess(s));
    const done = $('[data-role="pay-done"]', box);
    if (done) done.focus();
    return;
  }
  const o = s.order;
  const expired = Date.now() >= s.deadline;
  s.expiredDrawn = expired;
  if (o.usdt) { renderUSDTBody(s, box, expired); return; }
  const qr = safeUrl(o.qr_image, 'img');
  const cashier = safeUrl(o.cashier, 'link');
  setHTML(box, html`
    <div class="pay-summary"><span class="pay-what">${s.ctx.label} · 订单 <span class="num">#${s.id}</span></span><span class="pay-amount num">${fmtYuan(o.amount_fen)}</span></div>
    <div class="pay-qr">
      ${s.loadingQR ? html`<span class="sk"></span><span class="sr-only">正在生成二维码…</span>`
        : qr ? html`<img src="${qr}" width="200" height="200" alt="${payName(s.payType)}付款二维码，金额 ${fmtYuan(o.amount_fen)}">`
        : html`<div class="pay-qr-empty">${icon('info')}<span>二维码暂时无法显示，请使用下方的收银台页面付款。</span></div>`}
      ${expired && !s.loadingQR ? payCancelledMask(false) : ''}
    </div>
    <p class="pay-hint">${expired ? '请刷新二维码后再扫码。' : `打开${payName(s.payType)}，扫一扫付款`}</p>
    <p class="pay-countdown${!expired && s.deadline - Date.now() < 60000 ? ' is-low' : ''}" data-countdown>${countdownText(s)}</p>
    <p class="pay-waiting"><span class="dot pulse" aria-hidden="true"></span>付款完成后会自动更新，请不要关闭此窗口</p>
    ${cashier ? html`<a class="pay-alt" href="${cashier}" target="_blank" rel="noopener noreferrer">改用收银台页面付款${icon('external')}</a>` : ''}
  `);
}
function payCancelledMask(usdt) {
  return html`<div class="pay-qr-mask" role="status"><span>订单超过 10 分钟没有支付，已自动取消</span><span class="pay-mask-note">${usdt ? '已经转账的话不用担心，到账后会自动生效。' : '已经付款的话不用担心，到账后会自动生效。'}没付的话请关闭窗口重新下单。</span></div>`;
}
function renderUSDTBody(s, box, expired) {
  const o = s.order, u = o.usdt;
  const qr = safeUrl(o.qr_image, 'img');
  const oldIn = $('[data-usdt-hash]', box), oldDet = $('.usdt-claim', box);
  const keep = oldIn ? oldIn.value : '', open = oldDet ? oldDet.open : false;
  const base = (Math.floor(Number(u.micro) / 10000) / 100).toFixed(2);
  setHTML(box, html`
    <div class="pay-summary"><span class="pay-what">${s.ctx.label} · 订单 <span class="num">#${s.id}</span></span><span class="pay-amount num">${fmtYuan(o.amount_fen)}</span></div>
    <p class="usdt-net">网络 <strong>${u.network}</strong></p>
    <div class="pay-qr">
      ${s.loadingQR ? html`<span class="sk"></span><span class="sr-only">正在获取金额…</span>`
        : qr ? html`<img src="${qr}" width="200" height="200" alt="USDT 收款地址二维码">` : ''}
      ${expired && !s.loadingQR ? payCancelledMask(u) : ''}
    </div>
    <dl class="usdt-rows">
      <div class="usdt-row"><dt>转账金额</dt><dd><span class="num usdt-amount">${u.amount}</span> USDT</dd><button type="button" class="btn btn-sm" data-action="copy" data-copy="${u.amount}">${icon('copy')}复制</button></div>
      <div class="usdt-row"><dt>收款地址</dt><dd class="mono usdt-addr">${u.address}</dd><button type="button" class="btn btn-sm" data-action="copy" data-copy="${u.address}">${icon('copy')}复制</button></div>
    </dl>
    <div class="alert alert-warn usdt-warn">${icon('alert')}<div class="alert-body">只能在 <strong>${u.network}</strong> 上转 USDT，<strong>到账金额要正好是 ${u.amount}</strong>，末几位小数用来识别你的订单。从交易所提币时手续费要另外加上，保证到账数不少。</div></div>
    <p class="pay-countdown${!expired && s.deadline - Date.now() < 60000 ? ' is-low' : ''}" data-countdown>${countdownText(s)}</p>
    <p class="help">汇率 1 USDT = ¥${u.rate}</p>
    <p class="pay-waiting"><span class="dot pulse" aria-hidden="true"></span>链上确认后自动到账，通常 1 分钟内，请不要关闭此窗口</p>
    <details class="usdt-claim"${attrs({ open })}><summary>已经转账但没有到账？</summary>
      <div class="usdt-claim-body">
        <p class="help">金额不精确（比如被扣了手续费）或者过了保留时间，可以提交交易哈希核对。到账金额不能少于 ${base} USDT。</p>
        <div class="input-group"><input class="input mono" data-usdt-hash placeholder="交易哈希或区块浏览器链接" spellcheck="false" autocomplete="off" aria-label="交易哈希"><button type="button" class="btn" data-action="usdt-claim">核对</button></div>
      </div>
    </details>
  `);
  const inp = $('[data-usdt-hash]', box);
  if (inp && keep) inp.value = keep;
}
async function payDone(s) {
  s.paid = true;
  clearInterval(s.tick); clearTimeout(s.pollT);
  try { state.me = await api('GET', '/api/me'); renderShell(); } catch (_) { /* 成功状态不依赖这一步 */ }
  if (s.closed) return;
  renderPayBody(s);
  refreshCurrentPage();
}
function updateCountdown(s) {
  if (s.closed || s.paid || s.loadingQR) return;
  const expired = Date.now() >= s.deadline;
  if (expired !== s.expiredDrawn) { renderPayBody(s); return; }
  const el = s.dlg && $('[data-countdown]', s.dlg);
  if (!el) return;
  setHTML(el, countdownText(s));
  el.classList.toggle('is-low', !expired && s.deadline - Date.now() < 60000);
}
async function reloadQR(s, type, focusSel) {
  if (s.loadingQR || s.paid) return;
  s.loadingQR = true;
  renderPayBody(s);
  try {
    const o = await api('POST', `/api/orders/${encodeURIComponent(s.id)}/qrcode`, { pay_type: type });
    if (s.closed) return;
    s.order = { ...s.order, ...o };
    s.payType = o.pay_type || type;
    s.deadline = Date.now() + (Number(o.expires_in) || 600) * 1000;
  } catch (e) {
    if (e.status === 401) { onUnauthorized(); return; }
    if (!s.closed) toast(e.message, 'error');
  } finally {
    s.loadingQR = false;
    if (!s.closed) {
      renderPayBody(s);
      const f = (focusSel && $(focusSel, s.dlg)) || $('.modal-x', s.dlg);
      if (f) f.focus();
    }
  }
}
function schedulePoll(s) {
  s.pollT = setTimeout(async () => {
    if (s.closed || s.paid) return;
    try {
      const o = await api('GET', `/api/orders/${encodeURIComponent(s.id)}`);
      if (s.closed) return;
      if (o && o.status === 'paid') { await payDone(s); return; }
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
    }
    schedulePoll(s);
  }, 3000);
}
function paySuccess(s) {
  const me = state.me;
  const detail = s.ctx.kind === 'reset'
    ? '本月已用流量已清零，因流量用完而暂停的规则会在 1 分钟内恢复。'
    : s.ctx.kind === 'traffic'
      ? (me && me.plan && !me.plan.metered
        ? `已到账 ${s.ctx.tb || ''} TB，现有已购流量 ${fmtBytes(trafficLeft(me))}，「${me.plan.name}」到期后开始使用。`
        : `已到账 ${s.ctx.tb || ''} TB，现在剩余 ${fmtBytes(trafficLeft(me))}。暂停的规则会在 1 分钟内恢复。`)
    : me && me.plan ? `「${me.plan.name}」已生效，到期时间 ${fmtDate(me.plan_expires)}。` : '套餐已生效。';
  return html`<div class="pay-done" role="status">
    <span class="pay-done-icon">${icon('check')}</span>
    <h3>支付成功</h3>
    <p>${detail}</p>
    <p class="help">订单 <span class="num">#${s.id}</span> · <span class="num">${fmtYuan(s.order.amount_fen)}</span> · ${payLabel(s.payType)}</p>
    <div class="empty-actions"><button type="button" class="btn btn-primary" data-action="pay-go-rules">查看转发规则</button><button type="button" class="btn" data-action="modal-close" data-role="pay-done">完成</button></div>
  </div>`;
}

/* ---------- 14. 流量重置 ---------- */
async function openResetModal(trigger) {
  const me = state.me, t = (me && me.traffic) || {}, p = me && me.plan;
  if (!p || !(t.reset_fen > 0)) { toast('当前套餐不能购买流量重置', 'error'); return; }
  const tb = tbCeil(p.traffic_gb);
  const fixed = t.reset_fen !== tb * (Number(t.fen_per_tb) || 0);
  const dlg = openModal({
    title: '重置本月流量', size: 'sm',
    returnFocus: trigger,
    body: html`<div class="stack-md">
      <p class="modal-text">付款后本月已用流量清零，因流量用完而暂停的规则 1 分钟内恢复。</p>
      <dl class="kv">
        <div class="kv-row"><dt>本月已用</dt><dd class="num">${fmtBytes(t.used)} / ${t.quota ? fmtBytes(t.quota) : '不限'}</dd></div>
        <div class="kv-row"><dt>计价</dt><dd>${fixed ? `「${p.name}」套餐重置价` : html`<span class="num">${tb} TB × ${fmtYuan2(t.fen_per_tb)}</span>`}</dd></div>
        <div class="kv-row is-total"><dt>应付</dt><dd class="num">${fmtYuan(t.reset_fen)}</dd></div>
      </dl>
      <p class="help">${fixed ? `「${p.name}」套餐每月流量 ${fmtGB(p.traffic_gb)}。` : `按「${p.name}」套餐流量 ${fmtGB(p.traffic_gb)} 计价，向上取整为 ${tb} TB。`}不急的话，也可以等 ${fmtDateTime(t.resets_at)} 自动清零。</p>
      <div class="checkout-section" data-paytypes><span class="checkout-label" id="reset-pt-label">支付方式</span><span class="sk sk-line sk-w60"></span></div>
      ${formErrorBox()}
    </div>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">取消</button><button type="button" class="btn btn-primary" data-action="reset-pay" disabled>去支付 ${fmtYuan(t.reset_fen)}</button>`,
  });
  dlg._trigger = trigger;
  const box = $('[data-paytypes]', dlg);
  try {
    const pay = await api('GET', '/api/pay/types');
    state.payTypes = pay;
    if (!dlg.isConnected) return;
    setHTML(box, html`<span class="checkout-label" id="reset-pt-label">支付方式</span>${payTypeSeg(pay, 'reset-paytype', pay.types && pay.types[0], '', 'reset-pt-label')}`);
    $('[data-action="reset-pay"]', dlg).disabled = !(pay.ready && pay.types && pay.types.length);
  } catch (e) {
    if (!dlg.isConnected) return;
    if (e.status === 401) { onUnauthorized(); return; }
    setHTML(box, html`<div class="alert alert-danger">${icon('alert')}<div class="alert-body">支付方式加载失败：${e.message}</div></div>`);
  }
}

/* ---------- 15. 订单 ---------- */
const orderContent = (o) => (o.kind === 'reset' ? '流量重置' : o.kind === 'traffic' ? `流量 ${trimNum(o.gb / 1024, 2)} TB` : `${o.plan_name || '套餐'} · ${o.months} 个月`);
const orderStatus = (o) => (o.status === 'paid'
  ? html`<span class="status status-ok">${icon('okCircle')}已支付</span>`
  : o.status === 'cancelled'
    ? html`<span class="status status-muted">${icon('ban')}已取消</span>`
    : html`<span class="status status-warn">${icon('clock')}待支付</span>`);
/** 管理员手动标记的订单，交易号是 manual:<管理员账号> */
const manualBy = (o) => (String(o.trade_no || '').startsWith('manual:') ? String(o.trade_no).slice(7) : '');
async function pageOrders(ctx) {
  setHTML(mainEl(), skeletonPage('订单'));
  const list = await api('GET', '/api/orders');
  if (ctx.stale()) return;
  state.orders = (list || []).slice().sort((a, b) => (toDate(b.created_at) || 0) - (toDate(a.created_at) || 0));
  const orders = state.orders;
  const body = orders.length
    ? html`<div class="table-wrap"><table class="table">
        <thead><tr><th scope="col">订单号</th><th scope="col">内容</th><th scope="col" class="t-right">金额</th><th scope="col">支付方式</th><th scope="col">状态</th><th scope="col">创建时间</th><th scope="col" class="t-right">操作</th></tr></thead>
        <tbody>${orders.map((o) => html`<tr>
          <td class="t-head" data-label="订单号"><span class="num">#${o.id}</span></td>
          <td data-label="内容">${orderContent(o)}</td>
          <td data-label="金额" class="t-right num">${fmtYuan(o.amount_fen)}</td>
          <td data-label="支付方式">${payLabel(o.pay_type)}</td>
          <td data-label="状态">${orderStatus(o)}</td>
          <td data-label="创建时间" class="num t-nowrap">${fmtDateTime(o.created_at)}</td>
          <td class="t-actions">${o.status === 'pending' ? html`<span class="t-actions-inner"><button type="button" class="btn btn-sm" data-action="order-pay" data-id="${o.id}" data-focus-key="pay-${o.id}">继续支付</button></span>` : ''}</td>
        </tr>`)}</tbody></table></div>`
    : emptyBlock({ ic: 'receipt', title: '还没有订单', text: '购买套餐或流量重置后，订单会出现在这里。', actions: html`<a class="btn btn-primary" href="#/buy">购买套餐</a>` });
  setHTML(mainEl(), html`<div class="container">
    ${pageHead('订单', '包含套餐订单和流量重置订单。待支付的订单可以点「继续支付」；下单 10 分钟内没有支付会自动取消。')}
    <section class="panel" aria-label="订单列表">${body}</section>
  </div>`);
  // 从支付页面回来时，网关的到账通知可能还差几秒：刚下的待支付订单在这里等一会儿
  const fresh = orders.filter((o) => o.status === 'pending' && Date.now() - (toDate(o.created_at) || 0) < 15 * 60000).map((o) => String(o.id));
  if (fresh.length) {
    const until = Date.now() + 3 * 60000;
    const t = setInterval(async () => {
      if (ctx.stale() || Date.now() > until) { clearInterval(t); return; }
      try {
        const now = await api('GET', '/api/orders');
        if (ctx.stale()) return;
        if ((now || []).some((o) => fresh.includes(String(o.id)) && o.status === 'paid')) {
          clearInterval(t);
          toast('付款成功，订单已到账');
          try { state.me = await api('GET', '/api/me'); renderShell(); } catch (_) { /* 列表刷新不依赖这一步 */ }
          refreshCurrentPage();
        }
      } catch (_) { /* 下一轮再试 */ }
    }, 5000);
    ctx.onCleanup(() => clearInterval(t));
  }
}

/* ---------- 16. 监控 ---------- */
async function pageMonitor(ctx) {
  setHTML(mainEl(), skeletonPage('监控'));
  const [mon, hist] = await Promise.all([api('GET', '/api/monitor'), api('GET', '/api/monitor/history')]);
  if (ctx.stale()) return;
  state.mon = mon || { servers: [], rules: [] };
  state.hist = hist || {};
  state.monUpdated = new Date();
  const names = Object.keys(state.hist);
  if (!state.monitorServer || !names.includes(state.monitorServer)) state.monitorServer = names[0] || null;

  setHTML(mainEl(), html`<div class="container">
    ${pageHead('监控', '服务器和规则的带宽每秒实时更新。服务器带宽由所有用户共享。', html`<span class="refresh-meta" id="mon-meta" aria-live="off"></span>`)}
    <div class="stack-lg">
      <section aria-labelledby="srv-h"><h2 class="sr-only" id="srv-h">服务器实时带宽</h2><div class="server-grid" id="mon-servers"></div></section>
      <section class="panel" aria-labelledby="myrules-h">
        <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="myrules-h">我的规则</h2><p class="panel-desc">实时带宽与本月流量；本月流量为上传 + 下载合计。</p></div></div>
        <div id="mon-rules"></div>
      </section>
      <section class="panel" aria-labelledby="chart-h">
        <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="chart-h">24 小时带宽</h2><p class="panel-desc">所有服务器合计，每 5 分钟一个点，时间为香港时间。</p></div><div class="chart-tabs" role="group" aria-label="选择服务器" id="chart-tabs"></div></div>
        <div class="chart-wrap">
          <div class="chart-legend" aria-hidden="true"><span class="legend-item"><span class="legend-swatch"></span>入站</span><span class="legend-item"><span class="legend-swatch is-tx"></span>出站</span></div>
          <div class="chart-box" id="chart"></div>
          <p class="chart-summary" id="chart-summary"></p>
        </div>
      </section>
    </div>
  </div>`);
  drawMonitor();
  drawChartTabs();
  drawChart();

  // 实时：SSE 每秒推一帧（只有速率）；本月流量和规则列表仍用 /api/monitor，
  // 流断开时退回每 5 秒轮询。
  let lastFull = Date.now(), needFull = false;
  state.monLive = {};
  state.monFrameAt = 0;
  monitorStream(ctx, (d) => { if (!keepScroll(() => monitorLive(d))) needFull = true; });
  const timer = setInterval(async () => {
    if (document.hidden) return;
    const live = Date.now() - state.monFrameAt < 4000;
    if (live && !needFull && Date.now() - lastFull < 60000) return;
    try {
      const m = await api('GET', '/api/monitor');
      if (ctx.stale()) return;
      lastFull = Date.now(); needFull = false;
      state.mon = m; state.monUpdated = new Date();
      keepScroll(drawMonitor);
    } catch (e) {
      if (ctx.stale()) return;
      if (e.status === 401) { onUnauthorized(); return; }
      const meta = $('#mon-meta');
      if (meta) setHTML(meta, html`<span class="text-danger">${icon('alert')}刷新失败，稍后自动重试</span>`);
    }
  }, 5000);
  const histTimer = setInterval(async () => {
    if (document.hidden) return;
    try { const h = await api('GET', '/api/monitor/history'); if (ctx.stale()) return; state.hist = h || {}; keepScroll(drawChart); } catch (_) { /* 下次再试 */ }
  }, 300000);
  let raf = 0, lastW = 0;
  const ro = new ResizeObserver((entries) => {
    const w = Math.round(entries[0].contentRect.width);
    if (Math.abs(w - lastW) < 2) return;
    lastW = w;
    cancelAnimationFrame(raf);
    raf = requestAnimationFrame(drawChart);
  });
  const box = $('#chart');
  if (box) ro.observe(box);
  ctx.onCleanup(() => { clearInterval(timer); clearInterval(histTimer); ro.disconnect(); cancelAnimationFrame(raf); });
}
/* 服务器卡片：地址、实时速率与 60 秒曲线、资源占用（带宽 / CPU / 内存） */
const RES_WARN = 65, RES_DANGER = 85;
const resLevel = (pct) => (pct >= RES_DANGER ? 'is-danger' : pct >= RES_WARN ? 'is-warn' : '');
/* 地区用国旗 emoji 显示（悬停 / 读屏仍是地区名）；没有对应国旗的地区退回文字 */
function regionFlag(s) {
  const code = String(s.region_code || '').toLowerCase();
  const cc = code === 'uk' ? 'GB' : code.toUpperCase();
  if (!/^[A-Z]{2}$/.test(cc)) return html`<span class="tag">${s.region}</span>`;
  const flag = String.fromCodePoint(...[...cc].map((c) => 0x1f1e6 + c.charCodeAt(0) - 65));
  return html`<span class="server-flag" role="img" aria-label="${s.region}" title="${s.region}">${flag}</span>`;
}
/* IPv6 在冒号后可折行 */
const v6Breaks = (ip) => raw(esc(ip).replace(/:/g, ':<wbr>'));
function serverAddrs(s) {
  const blocked = (kind) => s.online && (kind === 'IPv6' ? s.v6_blocked : s.v4_blocked);
  const row = (kind, ip) => ip
    ? html`<div class="server-addr"><dt class="server-addr-kind">${kind}</dt><dd class="server-addr-value">${kind === 'IPv6' ? v6Breaks(ip) : ip}${blocked(kind) ? html` <span class="status status-danger server-addr-gfw" title="${kind === 'IPv6' ? '大陆连不上这个 IPv6，已从入口域名撤下，恢复后自动加回' : s.v4_kept ? '大陆连不上这个 IPv4。它是入口域名里最后一个 IPv4，暂时保留；需要手动更换 IP' : '大陆连不上这个 IPv4，已从入口域名撤下；需要手动更换 IP'}">被墙</span>` : ''}</dd><dd class="server-addr-act"><button type="button" class="icon-btn icon-btn-sm" data-action="copy" data-copy="${ip}" aria-label="复制${s.online ? '' : '上次已知的'} ${kind} 地址" title="复制">${icon('copy')}</button></dd></div>`
    : html`<div class="server-addr"><dt class="sr-only">${kind}</dt><dd class="server-addr-none">无 ${kind}</dd></div>`;
  if (!s.ipv4 && !s.ipv6) return '';
  const list = html`<dl class="server-addrs">${row('IPv4', s.ipv4)}${row('IPv6', s.ipv6)}</dl>`;
  return s.online ? list : html`<div class="server-addrs-group"><p class="server-addrs-cap">上次已知地址</p>${list}</div>`;
}
/* 资源占用三行的数据：[键, 标签, 百分比（null 为没有比例）, 数值文字, 没有比例时的说明]。
   没设带宽上限的服务器只显示当前带宽，不画比例条 */
function serverRes(s) {
  const cap = (Number(s.capacity_mbps) || 0) * 1e6;
  const rows = [];
  if (cap) {
    const bw = serverPct(s);
    rows.push(['bw', '带宽', bw, `${trimNum(bw, bw < 10 ? 1 : 0)}% / ${fmtBps(cap)}`]);
  } else {
    rows.push(['bw', '带宽', null, fmtBps(Math.max(Number(s.rx_bps) || 0, Number(s.tx_bps) || 0)), '未设置带宽上限']);
  }
  const l = s.load;
  if (l) {
    const cpu = Math.max(0, Number(l.cpu_pct) || 0);
    const used = Number(l.mem_used) || 0, total = Number(l.mem_total) || 0;
    const mem = total ? (used / total) * 100 : 0;
    rows.push(['cpu', 'CPU', cpu, `${cpu.toFixed(1)}% · ${Number(l.cores) || 1} 核`]);
    rows.push(['mem', '内存', mem, `${fmtMemPair(used, total)} · ${Math.round(mem)}%`]);
  } else {
    rows.push(['cpu', 'CPU', null, ''], ['mem', '内存', null, '']);
  }
  return rows;
}
/* 「1.2 / 3.8 GB」：两边同一单位 */
function fmtMemPair(used, total) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0, t = total;
  while (t >= 1024 && i < units.length - 1) { t /= 1024; i++; }
  const d = 1024 ** i;
  return `${(used / d).toFixed(1)} / ${(total / d).toFixed(1)} ${units[i]}`;
}
function resRow([k, label, pct, text, hint], name) {
  if (pct === null) {
    const num = text ? html`<span class="server-res-num" data-k="num">${text}</span>` : html`<span class="server-res-num"><span aria-hidden="true">—</span><span class="sr-only">暂无数据</span></span>`;
    return html`<div class="server-res-row is-na" data-res="${k}"><dt class="server-res-label">${label}</dt><dd class="server-res-bar"><span class="server-res-hint">${hint || '暂无数据'}</span></dd><dd class="server-res-value">${num}</dd></div>`;
  }
  const lv = resLevel(pct);
  return html`<div class="server-res-row${lv ? ' ' + lv : ''}" data-res="${k}"><dt class="server-res-label">${label}</dt><dd class="server-res-bar">${meter(pct, lv, `${name} ${label}占用`)}</dd><dd class="server-res-value">${resFlag(lv)}<span class="server-res-num" data-k="num">${text}</span></dd></div>`;
}
const resFlag = (lv) => html`<span class="server-res-flag" data-k="flag" data-lv="${lv}"${lv ? '' : raw(' hidden')}>${lv === 'is-danger' ? html`${icon('alert')}过高` : html`${icon('alert')}偏高`}</span>`;
/* 开机运行时长：服务器上报开机时间（unix 秒），按面板时间 at（毫秒）算 */
const bootOf = (s) => Number(s.load && s.load.boot) || 0;
function fmtUptime(boot, at) {
  const sec = Math.max(0, Math.floor((Number(at) || Date.now()) / 1000) - boot);
  const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d} 天 ${h} 小时`;
  if (h > 0) return `${h} 小时 ${m} 分钟`;
  return m > 0 ? `${m} 分钟` : '不到 1 分钟';
}
function serverUptime(s, at) {
  const boot = bootOf(s);
  if (!s.online || !boot) return '';
  return html`<p class="server-uptime" title="开机时间 ${fmtDateTime(new Date(boot * 1000))}（香港时间）">${icon('clock')}<span>开机已运行</span><span class="server-uptime-value" data-k="up">${fmtUptime(boot, at)}</span></p>`;
}
function serverCard(s) {
  const pts = (state.monLive || {})[s.name];
  return html`<article class="panel server-card${s.online ? '' : ' is-offline'}" aria-label="${s.name}" data-srv="${s.name}">
    <div class="server-top"><div class="server-ident">${s.region ? regionFlag(s) : ''}${s.group ? html`<span class="tag tag-accent" title="分组（只有管理员看得到）">${s.group}</span>` : ''}<h3 class="server-name">${s.name}</h3></div>${s.online ? html`<span class="status status-ok">${icon('okCircle')}在线</span>` : html`<span class="status status-muted">${icon('ban')}离线</span>`}</div>
    ${serverUptime(s, state.mon && state.mon.at)}
    ${serverAddrs(s)}
    ${s.online ? html`
      <div class="server-rates">
        <div class="rate"><span class="rate-label">${icon('arrowDown')}入站<span class="server-legend" aria-hidden="true"></span></span><span class="rate-value" data-k="rx">${fmtBps(s.rx_bps)}</span></div>
        <div class="rate"><span class="rate-label">${icon('arrowUp')}出站<span class="server-legend is-tx" aria-hidden="true"></span></span><span class="rate-value" data-k="tx">${fmtBps(s.tx_bps)}</span></div>
      </div>
      <div class="spark" aria-hidden="true"><div class="spark-box" data-k="spark">${raw(sparkSVG(pts))}</div><div class="spark-cap"><span>最近 60 秒</span><span class="num server-peak" data-k="peak">${sparkPeak(pts)}</span></div></div>
      <section class="server-res" aria-label="${s.name} 资源占用">
        <h4 class="server-res-title">资源占用</h4>
        <dl class="server-res-list">${serverRes(s).map((r) => resRow(r, s.name))}</dl>
      </section>`
    : html`<p class="server-note">暂时离线，新连接会自动走其他在线服务器。</p>`}
  </article>`;
}
/* 每秒更新一行：只改数字、颜色档位和进度条，不重画 */
function updateResRow(card, r, name) {
  const [k, , pct, text] = r;
  const row = card.querySelector(`[data-res="${k}"]`);
  if (!row) return;
  if ((pct === null) !== row.classList.contains('is-na')) {
    const tmp = document.createElement('dl');
    setHTML(tmp, resRow(r, name));
    row.replaceWith(tmp.firstElementChild);
    return;
  }
  if (pct === null) {
    const num = row.querySelector('[data-k="num"]');
    if (num && num.textContent !== text) num.textContent = text;
    return;
  }
  const lv = resLevel(pct);
  row.classList.toggle('is-warn', lv === 'is-warn');
  row.classList.toggle('is-danger', lv === 'is-danger');
  const num = row.querySelector('[data-k="num"]');
  if (num) num.textContent = text;
  const m = row.querySelector('.meter');
  if (m) {
    m.classList.toggle('is-warn', lv === 'is-warn');
    m.classList.toggle('is-danger', lv === 'is-danger');
    m.setAttribute('aria-valuenow', String(Math.round(Math.min(100, pct))));
    const f = m.querySelector('.meter-fill');
    if (f) { f.dataset.pct = String(pct); applyDynamic(m); }
  }
  const flag = row.querySelector('[data-k="flag"]');
  if (flag && (flag.hidden !== !lv || flag.dataset.lv !== lv)) {
    const tmp = document.createElement('span');
    setHTML(tmp, resFlag(lv));
    flag.replaceWith(tmp.firstElementChild);
  }
}
function serverPct(s) {
  const cap = (Number(s.capacity_mbps) || 0) * 1e6;
  return cap ? (Math.max(Number(s.rx_bps) || 0, Number(s.tx_bps) || 0) / cap) * 100 : 0;
}
/* 最近 60 秒的迷你曲线：只含数字，直接拼 SVG 字符串 */
function sparkSVG(pts) {
  if (!pts || pts.length < 2) return '<span class="spark-empty">正在收集实时数据…</span>';
  const W = 240, H = 44, t1 = pts[pts.length - 1].t, t0 = t1 - 60000;
  let max = 1;
  for (const p of pts) max = Math.max(max, p.rx, p.tx);
  const X = (t) => (((t - t0) / 60000) * W).toFixed(1);
  const Y = (v) => (H - 2 - (v / max) * (H - 4)).toFixed(1);
  const line = (k) => pts.map((p, i) => `${i ? 'L' : 'M'}${X(p.t)} ${Y(p[k])}`).join('');
  const area = `${line('rx')}L${X(t1)} ${H}L${X(pts[0].t)} ${H}Z`;
  return `<svg class="spark-svg" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none"><path class="area-rx" d="${area}"/><path class="line-tx" vector-effect="non-scaling-stroke" d="${line('tx')}"/><path class="line-rx" vector-effect="non-scaling-stroke" d="${line('rx')}"/></svg>`;
}
function sparkPeak(pts) {
  if (!pts || !pts.length) return '';
  let rx = 0, tx = 0;
  for (const p of pts) { rx = Math.max(rx, p.rx); tx = Math.max(tx, p.tx); }
  return `峰值 ↓${fmtBps(rx)} ↑${fmtBps(tx)}`;
}
/* 打开实时流；页面隐藏时断开，回来再连。onFrame 收到解析好的一帧。 */
/* rules=false：只要每台服务器的带宽（服务器列表页），面板就不叫 agent 每秒读每条规则的速率 */
function monitorStream(ctx, onFrame, rules = true) {
  if (!window.EventSource) return;
  let es = null, fails = 0, retry = 0;
  const close = () => { if (es) { es.close(); es = null; } clearTimeout(retry); };
  const open = () => {
    if (es || document.hidden || ctx.stale()) return;
    es = new EventSource(rules ? '/api/monitor/stream' : '/api/monitor/stream?rules=0');
    es.onmessage = (ev) => {
      fails = 0;
      let d;
      try { d = JSON.parse(ev.data); } catch (_) { return; }
      if (ctx.stale()) { close(); return; }
      state.monFrameAt = Date.now();
      onFrame(d);
    };
    es.onerror = () => {
      // 浏览器会自己重连；被服务器拒绝（如 401、429）时 readyState 为 CLOSED，由这里退避重试
      if (es && es.readyState === EventSource.CLOSED) {
        es = null;
        fails++;
        retry = setTimeout(open, Math.min(60000, 3000 * fails));
      }
    };
  };
  const vis = () => (document.hidden ? close() : open());
  document.addEventListener('visibilitychange', vis);
  ctx.onCleanup(() => { close(); document.removeEventListener('visibilitychange', vis); });
  open();
}
/* 监控页每秒改写卡片里的数字和曲线。浏览器自带的「滚动锚定」会挑屏幕顶部附近的
   元素当参照物，参照物被换掉时它会重新挑、顺手挪一下页面（iPhone Safari 上表现为
   隔几秒往下跳）；没有滚动锚定的浏览器则是内容一变高度就跳。所以这一页关掉浏览器
   自带的（styles.css: body:has(#mon-servers)），每次更新都自己做：更新前记下屏幕上
   第一个卡片（或规则行、图表）的位置，更新后把差值滚回去。 */
function keepScroll(fn) {
  if (window.scrollY <= 0) return fn();
  const topH = ($('.topbar') || {}).offsetHeight || 0;
  // The first one that starts on screen: whatever grows above it (the card
  // cut off at the top included) is what would push the view.
  const all = $$('#mon-servers [data-srv], #mon-rules tr[data-rule], #chart');
  const anchor = all.find((el) => el.getBoundingClientRect().top >= topH) || all[all.length - 1];
  if (!anchor) return fn();
  const key = anchor.dataset.srv != null ? `#mon-servers [data-srv="${CSS.escape(anchor.dataset.srv)}"]`
    : anchor.dataset.rule != null ? `#mon-rules tr[data-rule="${CSS.escape(anchor.dataset.rule)}"]` : '#chart';
  const before = anchor.getBoundingClientRect().top;
  const out = fn();
  const now = $(key);
  if (now) {
    const d = now.getBoundingClientRect().top - before;
    if (Math.abs(d) >= 1) {
      window.scrollTo({ top: window.scrollY + d, behavior: 'instant' });
      scrollDebug(`补偿 ${Math.round(d)}px（${key.replace(/^#mon-\w+ /, '')}）`);
    }
  }
  return out;
}
/* 排查用：地址加 ?dbg=scroll 打开监控页，右下角记录每次不是手指拖动引起的滚动。 */
const scrollDbg = { on: /[?&]dbg=scroll\b/.test(location.search), touching: false, lastY: 0, log: [] };
function scrollDebug(msg) {
  if (!scrollDbg.on) return;
  const box = document.getElementById('scroll-dbg') || (() => {
    const b = document.createElement('pre');
    b.id = 'scroll-dbg';
    b.className = 'scroll-dbg';
    document.body.appendChild(b);
    return b;
  })();
  const t = new Date();
  scrollDbg.log.unshift(`${String(t.getMinutes()).padStart(2, '0')}:${String(t.getSeconds()).padStart(2, '0')} ${msg}`);
  scrollDbg.log.length = Math.min(scrollDbg.log.length, 12);
  const live = Date.now() - (state.monFrameAt || 0) < 4000;
  box.textContent = `锚定支持 ${window.CSS && CSS.supports ? CSS.supports('overflow-anchor', 'auto') : '?'} · ${live ? '实时流' : '轮询'} · y=${Math.round(window.scrollY)} h=${document.documentElement.scrollHeight}\n${scrollDbg.log.join('\n')}`;
}
if (scrollDbg.on) {
  addEventListener('touchstart', () => { scrollDbg.touching = true; }, { passive: true });
  addEventListener('touchend', () => { setTimeout(() => { scrollDbg.touching = false; scrollDbg.lastY = window.scrollY; }, 1200); }, { passive: true });
  addEventListener('scroll', () => {
    const y = window.scrollY;
    if (!scrollDbg.touching && Math.abs(y - scrollDbg.lastY) >= 1) scrollDebug(`页面自己滚了 ${Math.round(y - scrollDbg.lastY)}px`);
    scrollDbg.lastY = y;
  }, { passive: true });
}
/* 一帧实时数据：只改数字、进度条和曲线，不重画整页。规则列表变了返回 false。 */
function monitorLive(d) {
  const m = state.mon || (state.mon = { servers: [], rules: [] });
  const t = Number(d.at) || Date.now();
  const hist = state.monLive || (state.monLive = {});
  for (const s of d.servers || []) {
    if (!s.online) continue;
    const a = hist[s.name] || (hist[s.name] = []);
    a.push({ t, rx: Number(s.rx_bps) || 0, tx: Number(s.tx_bps) || 0 });
    while (a.length && a[0].t < t - 60000) a.shift();
  }
  const shape = (list) => (list || []).map((s) => `${s.name}:${s.region_code || ''}:${s.online ? 1 : 0}:${s.ipv4 || ''}:${s.ipv6 || ''}:${bootOf(s)}:${s.v4_blocked ? 1 : 0}${s.v4_kept ? 1 : 0}${s.v6_blocked ? 1 : 0}`).join('|');
  const same = shape(m.servers) === shape(d.servers);
  m.servers = d.servers || [];
  m.at = t;
  const byId = new Map((d.rules || []).map((r) => [r.id, r]));
  const rulesSame = (m.rules || []).length === byId.size && (m.rules || []).every((r) => byId.has(r.id));
  for (const r of m.rules || []) {
    const x = byId.get(r.id);
    if (x) { r.in_bps = x.in_bps; r.out_bps = x.out_bps; }
  }
  state.monUpdated = new Date(t);
  const box = $('#mon-servers');
  if (!same || !box) { drawMonitor(); return rulesSame; }
  for (const s of m.servers) {
    const card = box.querySelector(`[data-srv="${CSS.escape(s.name)}"]`);
    if (!card) { drawMonitor(); return rulesSame; }
    if (!s.online) continue;
    const set = (k, v) => { const el = card.querySelector(`[data-k="${k}"]`); if (el) el.textContent = v; };
    set('rx', fmtBps(s.rx_bps));
    set('tx', fmtBps(s.tx_bps));
    set('peak', sparkPeak(hist[s.name]));
    if (bootOf(s)) set('up', fmtUptime(bootOf(s), t));
    for (const r of serverRes(s)) updateResRow(card, r, s.name);
    const sp = card.querySelector('[data-k="spark"]');
    if (sp) sp.innerHTML = sparkSVG(hist[s.name]);
  }
  const rulesBox = $('#mon-rules');
  for (const r of m.rules || []) {
    const row = rulesBox && rulesBox.querySelector(`tr[data-rule="${r.id}"]`);
    if (!row) continue;
    const i = row.querySelector('[data-k="in"]'), o = row.querySelector('[data-k="out"]');
    if (i) i.textContent = fmtBps(r.in_bps);
    if (o) o.textContent = fmtBps(r.out_bps);
  }
  drawMonitorMeta();
  return rulesSame;
}
function drawMonitorMeta() {
  const meta = $('#mon-meta');
  if (!meta) return;
  const live = Date.now() - (state.monFrameAt || 0) < 4000;
  setHTML(meta, html`<span class="dot pulse" aria-hidden="true"></span>${live ? '实时' : '每 5 秒刷新'} · 更新于 <span class="num">${fmtClock(state.monUpdated)}</span>`);
}
function drawMonitor() {
  const m = state.mon || { servers: [], rules: [] };
  const srv = $('#mon-servers'), rulesBox = $('#mon-rules');
  drawMonitorMeta();
  if (srv) setHTML(srv, (m.servers || []).length ? m.servers.map(serverCard) : html`<div class="panel">${emptyBlock({ ic: 'server', title: '暂无服务器数据', text: '稍后会自动刷新。' })}</div>`);
  if (!rulesBox) return;
  const me = state.me || {};
  const rules = (m.rules || []).slice().sort((a, b) => a.port - b.port);
  if (!rules.length) {
    setHTML(rulesBox, me.plan
      ? emptyBlock({ ic: 'route', title: '还没有规则', text: '添加规则后，这里会显示每条规则的实时带宽和本月流量。', actions: html`<a class="btn btn-primary" href="#/rules">添加规则</a>` })
      : emptyBlock({ ic: 'activity', title: '免费账户只能查看服务器总带宽', text: '购买套餐并添加规则后，这里会显示每条规则的实时带宽和本月流量。', actions: html`<a class="btn btn-primary" href="#/buy">购买套餐</a>` }));
    return;
  }
  setHTML(rulesBox, html`<div class="table-wrap"><table class="table">
    <thead><tr><th scope="col">端口</th><th scope="col">备注</th><th scope="col" class="t-right">入站</th><th scope="col" class="t-right">出站</th><th scope="col" class="t-right">本月入站</th><th scope="col" class="t-right">本月出站</th><th scope="col" class="t-right">本月合计</th></tr></thead>
    <tbody>${rules.map((r) => html`<tr data-rule="${r.id}">
      <td class="t-head" data-label="端口"><span class="num">${r.port}</span></td>
      <td data-label="备注"><span class="cell-trunc" title="${r.remark || ''}">${r.remark || '—'}</span></td>
      <td data-label="入站" class="t-right num t-nowrap" data-k="in">${fmtBps(r.in_bps)}</td>
      <td data-label="出站" class="t-right num t-nowrap" data-k="out">${fmtBps(r.out_bps)}</td>
      <td data-label="本月入站" class="t-right num t-nowrap">${fmtBytes(r.month_in)}</td>
      <td data-label="本月出站" class="t-right num t-nowrap">${fmtBytes(r.month_out)}</td>
      <td data-label="本月合计" class="t-right num t-nowrap">${fmtBytes((Number(r.month_in) || 0) + (Number(r.month_out) || 0))}</td>
    </tr>`)}</tbody></table></div>`);
}
function drawChartTabs() {
  const box = $('#chart-tabs');
  if (!box) return;
  const names = Object.keys(state.hist || {});
  setHTML(box, names.length > 1 ? names.map((n) => html`<button type="button" class="filter-btn" data-action="chart-server" data-name="${n}" aria-pressed="${n === state.monitorServer ? 'true' : 'false'}">${n}</button>`) : '');
}
function niceStep(v) {
  if (!(v > 0)) return 1;
  const exp = 10 ** Math.floor(Math.log10(v));
  const f = v / exp;
  const steps = [1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10];
  return steps.find((s) => s >= f - 1e-9) * exp;
}
function drawChart() {
  const box = $('#chart'), sum = $('#chart-summary');
  if (!box) return;
  const name = state.monitorServer;
  const pts = ((state.hist || {})[name] || []).filter((p) => p && Number.isFinite(p.t));
  if (pts.length < 2) {
    setHTML(box, emptyBlock({ ic: 'activity', title: '暂无数据', text: '最近 24 小时还没有带宽记录。' }));
    if (sum) sum.textContent = '';
    return;
  }
  const W = Math.max(280, Math.floor(box.clientWidth || 600));
  const H = W < 560 ? 210 : 260;
  const pad = { l: 72, r: 8, t: 10, b: 26 };
  const iw = W - pad.l - pad.r, ih = H - pad.t - pad.b;
  const t0 = pts[0].t, t1 = pts[pts.length - 1].t, span = Math.max(1, t1 - t0);
  let max = 1, peakRx = pts[0], peakTx = pts[0], sumRx = 0;
  for (const p of pts) {
    max = Math.max(max, p.rx || 0, p.tx || 0);
    if ((p.rx || 0) > (peakRx.rx || 0)) peakRx = p;
    if ((p.tx || 0) > (peakTx.tx || 0)) peakTx = p;
    sumRx += p.rx || 0;
  }
  const step = niceStep(max / 4), yMax = step * 4;
  const X = (t) => pad.l + ((t - t0) / span) * iw;
  const Y = (v) => pad.t + (1 - (v || 0) / yMax) * ih;
  const line = (k) => pts.map((p, i) => `${i ? 'L' : 'M'}${X(p.t).toFixed(1)} ${Y(p[k]).toFixed(1)}`).join('');
  let grid = '';
  for (let i = 0; i <= 4; i++) {
    const y = Y(step * i).toFixed(1);
    grid += `<line class="grid-line" x1="${pad.l}" x2="${W - pad.r}" y1="${y}" y2="${y}"/><text class="axis-text" x="${pad.l - 8}" y="${(Number(y) + 4).toFixed(1)}" text-anchor="end">${esc(fmtBps(step * i))}</text>`;
  }
  const every = W < 560 ? 6 : 3;
  let ticks = '';
  for (let t = Math.ceil(t0 / 3600) * 3600; t <= t1; t += 3600) {
    const hourHK = (Math.floor(t / 3600) + 8) % 24;
    if (hourHK % every) continue;
    const x = X(t);
    if (x < pad.l + 14 || x > W - pad.r - 14) continue;
    ticks += `<text class="axis-text" x="${x.toFixed(1)}" y="${H - 6}" text-anchor="middle">${String(hourHK).padStart(2, '0')}:00</text>`;
  }
  const area = `${line('rx')}L${X(t1).toFixed(1)} ${Y(0).toFixed(1)}L${X(t0).toFixed(1)} ${Y(0).toFixed(1)}Z`;
  const summary = `入站峰值 ${fmtBps(peakRx.rx)}（${fmtHM(peakRx.t * 1000)}），出站峰值 ${fmtBps(peakTx.tx)}（${fmtHM(peakTx.t * 1000)}），平均入站 ${fmtBps(sumRx / pts.length)}。`;
  box.innerHTML = `<svg class="chart-svg" viewBox="0 0 ${W} ${H}" width="${W}" height="${H}" role="img" tabindex="0" aria-label="${esc(`${name} 最近 24 小时带宽：${summary}可用左右方向键查看各时间点。`)}">
    <g>${grid}${ticks}</g>
    <path class="area-rx" d="${area}"/>
    <path class="line-tx" d="${line('tx')}"/>
    <path class="line-rx" d="${line('rx')}"/>
    <g class="cursor" hidden><line class="cursor-line" y1="${pad.t}" y2="${H - pad.b}"/><circle class="cursor-dot-tx" r="3.5"/><circle class="cursor-dot-rx" r="3.5"/></g>
    <rect class="hit" x="${pad.l}" y="${pad.t}" width="${iw}" height="${ih}"/>
  </svg><div class="chart-tip" hidden></div>`;
  if (sum) sum.textContent = `${name}：${summary}`;

  const svg = $('svg', box), cur = $('.cursor', box), tip = $('.chart-tip', box);
  const cl = $('.cursor-line', box), dRx = $('.cursor-dot-rx', box), dTx = $('.cursor-dot-tx', box);
  let idx = -1;
  const show = (i) => {
    idx = Math.max(0, Math.min(pts.length - 1, i));
    const p = pts[idx], x = X(p.t).toFixed(1);
    cl.setAttribute('x1', x); cl.setAttribute('x2', x);
    dRx.setAttribute('cx', x); dRx.setAttribute('cy', Y(p.rx).toFixed(1));
    dTx.setAttribute('cx', x); dTx.setAttribute('cy', Y(p.tx).toFixed(1));
    cur.removeAttribute('hidden');
    setHTML(tip, html`<span class="chart-tip-time">${fmtDateTime(p.t * 1000)}</span><span class="chart-tip-row"><span>入站</span><span class="num">${fmtBps(p.rx)}</span></span><span class="chart-tip-row"><span>出站</span><span class="num">${fmtBps(p.tx)}</span></span>`);
    tip.hidden = false;
    const scale = svg.getBoundingClientRect().width / W || 1;
    const px = X(p.t) * scale;
    let left = px + 12;
    if (left + tip.offsetWidth > box.clientWidth) left = px - tip.offsetWidth - 12;
    tip.style.left = `${Math.max(0, left)}px`;
    tip.style.top = `${Math.round(pad.t * scale)}px`;
  };
  const hide = () => { cur.setAttribute('hidden', ''); tip.hidden = true; idx = -1; };
  svg.addEventListener('pointermove', (e) => {
    const r = svg.getBoundingClientRect();
    const x = (e.clientX - r.left) * (W / r.width);
    if (x < pad.l - 4) { hide(); return; }
    show(Math.round(((x - pad.l) / iw) * (pts.length - 1)));
  });
  svg.addEventListener('pointerleave', hide);
  svg.addEventListener('blur', hide);
  svg.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') { e.preventDefault(); show(idx < 0 ? pts.length - 1 : idx + (e.key === 'ArrowRight' ? 1 : -1)); }
    else if (e.key === 'Home') { e.preventDefault(); show(0); }
    else if (e.key === 'End') { e.preventDefault(); show(pts.length - 1); }
    else if (e.key === 'Escape') hide();
  });
}

/* ---------- 17. 账号 ---------- */
async function pageAccount(ctx) {
  setHTML(mainEl(), skeletonPage('账号'));
  const me = await api('GET', '/api/me');
  if (ctx.stale()) return;
  state.me = me;
  renderShell();
  setHTML(mainEl(), html`<div class="container">
    ${pageHead('账号', '查看账号信息、修改密码。')}
    <div class="account-grid">
      <div class="stack-lg">
      <section class="panel" aria-labelledby="acc-h">
        <div class="panel-head"><h2 class="panel-title" id="acc-h">账号信息</h2></div>
        <div class="panel-body"><dl class="kv">
          <div class="kv-row"><dt>账号</dt><dd>${me.email}</dd></div>
          <div class="kv-row"><dt>账户类型</dt><dd>${me.admin ? '管理员' : '普通用户'}</dd></div>
          <div class="kv-row"><dt>当前套餐</dt><dd>${me.plan ? me.plan.name : me.plan_expires ? '已到期' : '免费'}</dd></div>
          <div class="kv-row"><dt>到期时间</dt><dd class="num">${me.plan_expires ? fmtDate(me.plan_expires) : '—'}</dd></div>
          <div class="kv-row"><dt>端口</dt><dd class="num">${me.rules_used} / ${me.ports}</dd></div>
        </dl></div>
        <div class="panel-foot"><button type="button" class="btn" data-action="logout">${icon('logout')}退出登录</button></div>
      </section>
      ${tgAccountPanel(me)}
      </div>
      <section class="panel" aria-labelledby="pw-h">
        <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="pw-h">修改密码</h2><p class="panel-desc">修改后，下次登录请使用新密码。</p></div></div>
        <div class="panel-body stack-lg">
          <form class="form account-form" id="pw-form" data-form="password" novalidate>
            ${formErrorBox()}
            ${field({ id: 'pw-old', name: 'old', type: 'password', label: '当前密码', validate: 'password', autocomplete: 'current-password', pwToggle: true })}
            ${field({ id: 'pw-new', name: 'new', type: 'password', label: '新密码', validate: 'newpass', autocomplete: 'new-password', help: '至少 8 位。', pwToggle: true })}
            ${field({ id: 'pw-confirm', name: 'confirm', type: 'password', label: '确认新密码', validate: 'confirm', match: 'pw-new', autocomplete: 'new-password', pwToggle: true })}
            <div>${submitBtn('修改密码', null)}</div>
          </form>
          <div class="alert alert-info">${icon('info')}<div class="alert-body">忘记密码？目前不支持自助找回，请联系管理员在后台为你重置。</div></div>
        </div>
      </section>
    </div>
  </div>`);
}

/* Telegram：绑定和登录都是「打开机器人 → 在 Telegram 里点确认 → 页面自动完成」 */
function tgAccountPanel(me) {
  const t = me.tg || {};
  if (!t.available && !t.bound) return '';
  return html`<section class="panel" aria-labelledby="tg-h">
    <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="tg-h">Telegram 登录</h2><p class="panel-desc">绑定后，可以在登录页选「用 Telegram 登录」，在 Telegram 里点确认就能登录，不用输入密码。密码照样可以用。还可以在机器人里查剩余流量、看服务器负载和下单。</p></div></div>
    <div class="panel-body">${t.bound
      ? html`<p class="tg-bound">${icon('okCircle')}<span>已绑定 <strong>${t.name || 'Telegram 账号'}</strong></span></p>${t.available ? '' : html`<p class="help">管理员暂时停用了 Telegram 登录，绑定会保留。</p>`}`
      : html`<p class="help">还没有绑定 Telegram。</p>`}</div>
    <div class="panel-foot">${t.bound
      ? html`<button type="button" class="btn" data-action="tg-unbind">解绑</button>`
      : html`<button type="button" class="btn btn-primary" data-action="tg-bind">${icon('send')}绑定 Telegram</button>`}</div>
  </section>`;
}
const TG = { kind: '', req: null, dlg: null, timer: 0, tick: 0, phase: '', deadline: 0 };
function tgStop() { clearTimeout(TG.timer); clearInterval(TG.tick); TG.timer = 0; TG.tick = 0; }
function tgLeftText() {
  const left = Math.max(0, Math.round((TG.deadline - Date.now()) / 1000));
  const mm = String(Math.floor(left / 60)).padStart(2, '0'), ss = String(left % 60).padStart(2, '0');
  return html`链接 <span class="num">${mm}:${ss}</span> 后失效`;
}
function tgStatusText(asked) {
  const btn = TG.kind === 'login' ? '确认登录' : '确认绑定';
  return asked ? `已收到，请在 Telegram 里点「${btn}」` : '等待你在 Telegram 里点「开始」…';
}
function tgBody(phase, msg) {
  if (phase === 'loading') return html`<div class="tg" aria-busy="true"><div class="pay-qr"><div class="sk"></div></div><p class="tg-status" role="status">正在生成链接…</p></div>`;
  if (phase === 'fail') {
    return html`<div class="tg"><div class="alert alert-warn">${icon('alert')}<div class="alert-body">${msg}</div></div>
      <button type="button" class="btn btn-primary btn-block" data-action="tg-restart" data-autofocus>${icon('refresh')}重新发起</button></div>`;
  }
  const r = TG.req, asked = phase === 'asked';
  const qr = safeUrl(r.qr, 'img'), link = safeUrl(r.link, 'link');
  return html`<div class="tg">
    <ol class="tg-steps">
      <li class="${asked ? 'is-done' : 'is-on'}" data-tg-step="1">打开 Telegram，在 @${r.bot} 的对话里点「开始」</li>
      <li class="${asked ? 'is-on' : ''}" data-tg-step="2">在机器人发来的消息里点「${TG.kind === 'login' ? '确认登录' : '确认绑定'}」</li>
    </ol>
    ${link ? html`<a class="btn btn-primary btn-lg btn-block" href="${link}" target="_blank" rel="noopener noreferrer" data-autofocus>${icon('send')}打开 Telegram</a>` : ''}
    ${qr ? html`<div class="tg-qr"><div class="pay-qr"><img src="${qr}" width="200" height="200" alt="打开 Telegram 机器人的二维码"></div><p class="help">在电脑上：用手机相机扫这个二维码，会打开 Telegram。</p></div>` : ''}
    <p class="tg-status" role="status" aria-live="polite" data-tg-status>${tgStatusText(asked)}</p>
    <p class="pay-countdown" data-tg-left>${tgLeftText()}</p>
  </div>`;
}
function tgPaint(phase, msg) {
  if (!TG.dlg) return;
  const prev = TG.phase;
  TG.phase = phase;
  const box = $('.modal-body', TG.dlg);
  if (prev === 'wait' && phase === 'asked') {
    // 只改步骤和状态，不重画（焦点不动）
    const s1 = $('[data-tg-step="1"]', box), s2 = $('[data-tg-step="2"]', box), st = $('[data-tg-status]', box);
    if (s1) s1.className = 'is-done';
    if (s2) s2.className = 'is-on';
    if (st) st.textContent = tgStatusText(true);
    return;
  }
  setHTML(box, tgBody(phase, msg));
  const f = $('[data-autofocus]', box);
  if (f) f.focus();
}
function tgOpen(kind, from) {
  tgStop();
  Object.assign(TG, { kind, req: null, phase: '' });
  TG.dlg = openModal({
    title: kind === 'login' ? '用 Telegram 登录' : '绑定 Telegram', size: 'sm', returnFocus: from,
    body: tgBody('loading'),
    onClose: () => { tgStop(); TG.dlg = null; TG.req = null; },
  });
  tgRequest();
}
async function tgRequest() {
  tgStop();
  TG.req = null;
  tgPaint('loading');
  try {
    const r = await api('POST', TG.kind === 'login' ? '/api/tg/login' : '/api/tg/bind');
    if (!TG.dlg) return;
    TG.req = r;
    TG.deadline = Date.now() + (r.expires_in || 180) * 1000;
    tgPaint('wait');
    TG.tick = setInterval(tgTick, 1000);
    TG.timer = setTimeout(tgPoll, 2000);
  } catch (e) {
    if (!TG.dlg) return;
    if (e.status === 401 && TG.kind === 'bind') { closeModal(TG.dlg, { noFocus: true }); onUnauthorized(); return; }
    tgPaint('fail', e.message);
  }
}
function tgTick() {
  const el = TG.dlg && $('[data-tg-left]', TG.dlg);
  if (el) setHTML(el, tgLeftText());
  if (Date.now() > TG.deadline + 5000) { tgStop(); tgPaint('fail', '链接已过期，请重新发起。'); }
}
async function tgPoll() {
  TG.timer = 0;
  const req = TG.req;
  if (!TG.dlg || !req) return;
  let r;
  try {
    r = await api('POST', '/api/tg/poll', { code: req.code, secret: req.secret });
  } catch (_) {
    if (TG.dlg && TG.req === req) TG.timer = setTimeout(tgPoll, 4000); // 网络抖动：继续等
    return;
  }
  if (!TG.dlg || TG.req !== req) return;
  if (r.status === 'wait') {
    if (r.asked && TG.phase === 'wait') tgPaint('asked');
    TG.timer = setTimeout(tgPoll, 2000);
    return;
  }
  tgStop();
  if (r.status !== 'ok') { tgPaint('fail', r.msg || '没有完成，请重新发起。'); return; }
  const kind = TG.kind;
  closeModal(TG.dlg, { noFocus: kind === 'login' });
  if (kind === 'login') {
    try { await afterAuth('已登录'); } catch (e) { toast(e.message, 'error'); }
    return;
  }
  toast(r.name ? `已绑定 Telegram ${r.name}` : '已绑定 Telegram');
  if (state.route === '/account') render('/account');
}
document.addEventListener('visibilitychange', () => {
  // 手机上从 Telegram 切回来时马上查一次
  if (!document.hidden && TG.dlg && TG.req && TG.timer) { clearTimeout(TG.timer); tgPoll(); }
});

/* ---------- 18. 管理 ---------- */
const ADMIN_TABS = [['servers', '服务器'], ['domains', '入口域名'], ['plans', '套餐'], ['users', '用户'], ['groups', '分组'], ['orders', '订单'], ['settings', '设置']];
function adminFrame(tab) {
  setHTML(mainEl(), html`<div class="container">
    ${pageHead('管理', '服务器、入口域名、套餐、用户、分组、订单和设置。')}
    <nav class="tabs" aria-label="管理分类">${ADMIN_TABS.map(([k, l]) => html`<a href="#/admin/${k}"${k === tab ? raw(' aria-current="page"') : ''}>${l}</a>`)}</nav>
    <div id="admin-body"><div class="panel" aria-busy="true"><span class="sr-only">正在加载…</span>${skeletonRows(4)}</div></div>
  </div>`);
  return $('#admin-body');
}

/* 分组：每个用户、服务器、入口域名属于一个组；用户的规则只在本组服务器上运行，用户看不到组名 */
async function loadGroups() {
  try { state.adminGroups = (await api('GET', '/api/admin/groups')) || []; } catch (e) { if (e.status === 401) throw e; state.adminGroups = state.adminGroups || []; }
  return state.adminGroups;
}
const groupLabel = (id) => ((state.adminGroups || []).find((g) => String(g.id) === String(id)) || {}).name || '默认组';
function groupSelect({ id, name, value, change, label, all }) {
  const list = state.adminGroups || [];
  return html`<span class="select-wrap"><select class="select"${attrs({ id, name, 'data-change': change, 'aria-label': label })}>${all ? html`<option value=""${value ? '' : raw(' selected')}>${all}</option>` : ''}${list.map((g) => html`<option value="${g.id}"${String(g.id) === String(value) ? raw(' selected') : ''}>${g.name}</option>`)}</select>${icon('chevronDown')}</span>`;
}
/** 能不能把用户调进这个组：要有服务器和入口域名 */
const groupBlocked = (g) => (!g.servers ? '还没有服务器' : !g.domains ? '还没有入口域名' : '');

async function adminGroups(ctx) {
  adminFrame('groups');
  await loadGroups();
  if (ctx.stale()) return;
  drawGroups();
}
function drawGroups() {
  const body = $('#admin-body');
  if (!body) return;
  const list = state.adminGroups || [];
  setHTML(body, html`<div class="stack-lg">
    <section class="panel" aria-labelledby="grp-add-h">
      <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="grp-add-h">新建分组</h2><p class="panel-desc">每个组的服务器独立：组里用户的规则只在本组服务器上运行，监控页也只能看到本组服务器。用户看不到自己所属组的名字。</p></div></div>
      <div class="panel-body">
        <form class="domain-form" id="group-form" data-form="group" novalidate>
          ${formErrorBox()}
          ${field({ id: 'grp-name', name: 'name', label: '组名', req: true, maxlength: 32, placeholder: '例如 VIP', help: '只有管理员看得到。', button: submitBtn(html`${icon('plus')}新建`, null) })}
        </form>
      </div>
    </section>
    <section class="panel" aria-labelledby="grp-list-h">
      <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="grp-list-h">分组</h2><p class="panel-desc">新组要先在「服务器」里分进服务器、在「入口域名」里加上本组的域名，才能把用户调进来。</p></div><span class="subtle">${list.length} 个</span></div>
      <div class="table-wrap"><table class="table">
        <thead><tr><th scope="col">组名</th><th scope="col" class="t-right">用户</th><th scope="col" class="t-right">服务器</th><th scope="col" class="t-right">入口域名</th><th scope="col">能否调入用户</th><th scope="col" class="t-right">操作</th></tr></thead>
        <tbody>${list.map((g) => {
          const why = groupBlocked(g);
          return html`<tr>
            <td class="t-head" data-label="组名"><span class="cell-port"><span>${g.name}</span>${g.default ? html` <span class="tag">默认</span>` : ''}</span></td>
            <td data-label="用户" class="t-right num"><a href="#/admin/users" data-action="group-users" data-id="${g.id}">${g.users}</a></td>
            <td data-label="服务器" class="t-right num">${g.servers}</td>
            <td data-label="入口域名" class="t-right num">${g.domains}</td>
            <td data-label="能否调入用户">${why ? html`<span class="status status-warn">${icon('alert')}${why}</span>` : html`<span class="status status-ok">${icon('okCircle')}可以</span>`}</td>
            <td class="t-actions"><span class="t-actions-inner">
              <button type="button" class="btn btn-ghost btn-sm" data-action="group-rename" data-id="${g.id}" data-focus-key="grp-ren-${g.id}">${icon('edit')}改名</button>
              ${g.default ? '' : html`<button type="button" class="btn btn-ghost-danger btn-sm" data-action="group-delete" data-id="${g.id}" data-focus-key="grp-del-${g.id}">${icon('trash')}删除</button>`}
            </span></td>
          </tr>`;
        })}</tbody></table></div>
    </section>
  </div>`);
}

/* 服务器 */
async function adminServers(ctx) {
  const body = adminFrame('servers');
  await Promise.all([loadRegions(), loadGroups()]);
  const load = async () => {
    const [list, today] = await Promise.all([api('GET', '/api/admin/servers'), api('GET', '/api/admin/traffic-today').catch(() => null)]);
    if (ctx.stale()) return;
    state.adminServers = list || [];
    drawServerRows();
    drawTrafficToday(today);
  };
  await load();
  if (ctx.stale()) return;
  const timer = setInterval(() => { if (!document.hidden) load().catch((e) => { if (e.status === 401) onUnauthorized(); }); }, 5000);
  ctx.onCleanup(() => clearInterval(timer));
  // 入站 / 出站每秒更新（监控页的实时流，管理员的帧里带服务器 ID）
  monitorStream(ctx, (d) => {
    const rows = $('#srv-rows');
    if (!rows) return;
    for (const s of d.servers || []) {
      if (!s.id || !s.online) continue;
      const tr = rows.querySelector(`tr[data-srv-id="${CSS.escape(s.id)}"]`);
      if (!tr) continue;
      const rx = tr.querySelector('[data-k="rx"]'), tx = tr.querySelector('[data-k="tx"]');
      if (rx) rx.textContent = fmtBps(s.rx_bps);
      if (tx) tx.textContent = fmtBps(s.tx_bps);
      const x = (state.adminServers || []).find((v) => v.id === s.id);
      if (x) { x.rx_bps = s.rx_bps; x.tx_bps = s.tx_bps; }
    }
  }, false);
  body.dataset.loaded = '1';
}
/* 当日流量：北京时间 0 点到现在，所有规则的入站 + 出站 */
function drawTrafficToday(t) {
  const el = $('#srv-today');
  if (!el || !t) return;
  const inB = Number(t.in_bytes) || 0, outB = Number(t.out_bytes) || 0;
  setHTML(el, html`<span class="srv-today-label">当日流量</span> <span class="num srv-today-total">${fmtBytes(inB + outB)}</span><span class="subtle srv-today-split"> · 入 <span class="num">${fmtBytes(inB)}</span> · 出 <span class="num">${fmtBytes(outB)}</span></span>`);
  el.title = `北京时间 ${fmtDateTime(new Date(Number(t.since) * 1000))} 起，所有规则的入站 + 出站合计`;
}
/* 大陆连通性（agent 每 30 秒自检） */
function gfwState(g, blockedNote) {
  if (!g) return '';
  const low = `少于 ${g.cn_min} 个大陆地址可达`;
  return g.blocked
    ? html`<span class="status status-danger" title="连续 ${g.streak} 次检测${low}${blockedNote}">${icon('alert')}被墙</span>`
    : g.streak > 0
      ? html`<span class="status status-warn" title="最近一次检测${low}，再失败一次就判定被墙">${icon('alert')}大陆 ${g.cn}/${g.cn_total}</span>`
      : html`<span class="subtle" title="最近一次检测：${g.cn}/${g.cn_total} 个大陆地址可达">大陆 ${g.cn}/${g.cn_total}</span>`;
}
/* IPv6 被墙：换不了地址，入口域名先撤下它的 AAAA，恢复后自动加回 */
function gfw6Cell(s) {
  const g = s.online && s.ipv6 && s.gfw6 && s.gfw6.ip === s.ipv6 ? s.gfw6 : null;
  if (!g) return '';
  return html`<div class="srv-gfw">${gfwState(g, '；已从入口域名撤下，恢复后自动加回')}${g.blocked ? html`<div class="subtle">已撤下解析</div>` : ''}</div>`;
}
/* IPv4 被墙：撤下 A 记录（入口域名里最后一个 IPv4 暂时保留），换 IP 需要管理员手动操作 */
const v4Blocked = (s) => !!(s.online && s.ipv4 && s.gfw && s.gfw.blocked && s.gfw.ip === s.ipv4);
function gfwCell(s) {
  const kept = '；它是入口域名里最后一个 IPv4，暂时保留，需要手动更换 IP';
  const off = '；已从入口域名撤下，需要手动更换 IP，恢复后自动加回';
  const st = gfwState(s.online ? s.gfw : null, !v4Blocked(s) ? '' : s.v4_kept ? kept : off);
  if (!st) return '';
  const note = v4Blocked(s) ? html`<div class="subtle">${s.v4_kept ? '最后一个 IPv4，暂留解析' : '已撤下解析'}，需手动换 IP</div>` : '';
  return html`<div class="srv-gfw">${st}${note}</div>`;
}
/* CPU 和 steal（宿主机没分给这台的 CPU 时间）。宿主机超售或限制这台的 CPU 时，steal 会持续升高 */
const STEAL_WARN = 10, STEAL_BAD = 20;
function cpuCell(s) {
  const c = s.online ? s.cpu : null;
  if (!c) return '';
  const p = (v) => `${trimNum(Number(v) || 0, 1)}%`;
  const span = c.minutes >= 1 ? `最近 ${Math.round(c.minutes)} 分钟` : '最近不到 1 分钟';
  if (c.steal_avg == null) {
    return html`<div class="srv-cpu subtle" title="CPU：现在 ${p(c.cpu_pct)}，${span}平均 ${p(c.cpu_avg)}。steal 暂无数据">CPU ${p(c.cpu_pct)}</div>`;
  }
  const avg = Number(c.steal_avg) || 0;
  const title = `CPU：现在 ${p(c.cpu_pct)}，${span}平均 ${p(c.cpu_avg)}。steal：现在 ${p(c.steal_pct)}，${span}平均 ${p(avg)}、最高 ${p(c.steal_max)}。steal 是宿主机没分给这台的 CPU 时间；宿主机超售或限制这台的 CPU 时会持续升高（平均 ${STEAL_WARN}% 以上提醒，${STEAL_BAD}% 以上多半 CPU 不够用）`;
  const text = `CPU ${p(c.cpu_pct)} · steal ${p(avg)}`;
  if (avg >= STEAL_BAD) return html`<div class="srv-cpu" title="${title}"><span class="status status-danger">${icon('alert')}${text}</span><div class="subtle">宿主机 CPU 严重不足，多半被限速或超售</div></div>`;
  if (avg >= STEAL_WARN) return html`<div class="srv-cpu" title="${title}"><span class="status status-warn">${icon('alert')}${text}</span><div class="subtle">宿主机 CPU 偏紧</div></div>`;
  return html`<div class="srv-cpu subtle" title="${title}">${text}</div>`;
}
/* 解析开关：关掉后入口域名不再解析到这台，但它照常转发所有规则（用来把新连接导向性能更好的服务器）。
   只有同组同地区还有别的在线、开着解析且 IPv4 没被墙的服务器时才能关 */
function dnsSwitch(s, list) {
  /* 迁移中：已从原组的入口域名撤下，开关跟着显示「不解析」；切到新组后按开关恢复 */
  if (s.move) {
    const after = s.dns_off ? `切到「${s.move_to_name}」后仍不解析（开关之前已关）` : `切到「${s.move_to_name}」后自动加入解析`;
    return html`<label class="switch switch-inline" title="迁移中：已从「${s.group_name || '默认组'}」的入口域名撤下，照常转发。${after}"><input class="vh-input" type="checkbox" role="switch" data-focus-key="dns-${s.id}" aria-label="${s.name} 的入口域名解析" disabled><span class="switch-track" aria-hidden="true"></span><span class="switch-text"><strong>不解析</strong></span></label><span class="cell-sub">迁移中，${s.dns_off ? '切换后仍关' : '切换后加回'}</span>`;
  }
  const on = !s.dns_off;
  const peers = list.filter((x) => x.id !== s.id && !x.removed && String(x.group) === String(s.group) && x.region === s.region);
  const othersOn = peers.filter((x) => x.online && !x.dns_off && !x.move && !v4Blocked(x)).length;
  const why = !on ? '' : !peers.length ? '同组同地区只有这一台服务器，不能关闭解析' : !othersOn ? '同组同地区没有别的在线、开着解析且 IPv4 没被墙的服务器，不能关闭' : '';
  const title = why || (on ? '入口域名解析到这台。关闭后不再解析到它，但照常转发，已有连接不断' : '入口域名不解析到这台，但照常转发。打开后重新加入解析');
  return html`<label class="switch switch-inline" title="${title}"><input class="vh-input" type="checkbox" role="switch" data-change="server-dns" data-id="${s.id}" data-focus-key="dns-${s.id}" aria-label="${s.name} 的入口域名解析"${on ? raw(' checked') : ''}${why ? raw(' disabled') : ''}><span class="switch-track" aria-hidden="true"></span><span class="switch-text"><strong>${on ? '解析中' : '不解析'}</strong></span></label>`;
}
/* 负载自动撤解析：同组同地区 2 台以上时，60 分钟内超过带宽上限 75% 累计超过 15 分钟，暂停解析 2 小时（照常转发）；
   至少留一台在解析 */
const SHED_RULE = '同组同地区有 2 台以上服务器时，60 分钟内带宽超过它设置的带宽上限的 75% 累计超过 15 分钟，就暂停解析到它 2 小时（照常转发），之后自动加回、重新计时。至少留一台在解析。没设置带宽上限的服务器不会暂停。';
function shedNote(s) {
  if (s.shed) {
    const fam = s.shed === 'v4' ? '（IPv4）' : s.shed === 'v6' ? '（IPv6）' : '';
    const until = s.shed_until ? `，${fmtDateTime(s.shed_until).slice(5)} 加回` : '';
    return html`<span class="cell-sub" title="${SHED_RULE}">负载过高，暂停解析${fam}${until}</span>`;
  }
  if (s.shed_held) return html`<span class="cell-sub" title="${SHED_RULE}">负载过高，但同组同地区只剩它在解析，保留</span>`;
  return '';
}
function drawServerRows() {
  const body = $('#admin-body');
  if (!body) return;
  const list = state.adminServers;
  if (!$('#srv-panel', body)) {
    setHTML(body, html`<section class="panel" id="srv-panel" aria-labelledby="srv-h">
      <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="srv-h">服务器</h2><p class="panel-desc" id="srv-meta"></p></div><div class="srv-today" id="srv-today" aria-live="off"></div><div class="srv-head-acts"><button type="button" class="btn btn-sm btn-primary" data-action="server-add" data-focus-key="server-add">${icon('plus')}添加服务器</button><button type="button" class="btn btn-sm" data-action="admin-servers-refresh">${icon('refresh')}刷新</button></div></div>
      <div id="srv-rows"></div>
    </section>`);
  }
  const online = list.filter((s) => s.online).length;
  const removed = list.filter((s) => s.removed).length;
  setHTML($('#srv-meta', body), html`${online} / ${list.length - removed} 台在线${removed ? ` · ${removed} 台已移除` : ''} · 带宽实时更新 · 更新于 <span class="num">${fmtClock(new Date())}</span>`);
  const rowsBox = $('#srv-rows', body);
  keepScrollX(rowsBox, () => setHTML(rowsBox, list.length ? html`<div class="table-wrap"><table class="table">
    <thead><tr><th scope="col">名称</th><th scope="col">状态</th><th scope="col">地区</th><th scope="col">分组</th><th scope="col">解析</th><th scope="col">IPv4</th><th scope="col">IPv6</th><th scope="col" class="t-right">入站</th><th scope="col" class="t-right">出站</th><th scope="col">临时端口占用</th><th scope="col">最后心跳</th><th scope="col" class="t-right">操作</th></tr></thead>
    <tbody>${list.map((s) => {
      const pct = Number(s.ephemeral_pct) || 0;
      if (s.removed) {
        /* 已移除：宽限期内用现有规则转发（让 DNS 缓存过期），之后清空转发、在服务器上待机，直到允许重新接入 */
        const fwd = new Date(s.removed).getTime() > Date.now() ? `用现有规则转发到 ${fmtShortTime(s.removed)}，之后停止转发、待机` : '已停止转发，在服务器上待机';
        return html`<tr data-srv-id="${s.id}" class="is-dim">
          <td class="t-head" data-label="名称"><span class="cell-port"><span class="num">${s.name}</span></span></td>
          <td data-label="状态" colspan="10"><span class="status status-warn">${icon('ban')}已移除</span> <span class="subtle">已删除解析，面板拒收它的上报；${fwd}</span> <span class="mono subtle">${s.ipv4 || ''}</span></td>
          <td class="t-actions"><span class="t-actions-inner"><button type="button" class="btn btn-sm" data-action="server-allow" data-id="${s.id}" data-focus-key="allow-${s.id}">允许重新接入</button></span></td>
        </tr>`;
      }
      return html`<tr data-srv-id="${s.id}"${s.online ? '' : raw(' class="is-dim"')}>
        <td class="t-head t-nowrap" data-label="名称"><span class="cell-port"><span class="num">${s.name}</span></span></td>
        <td data-label="状态">${s.online ? html`<span class="status status-ok">${icon('okCircle')}在线</span>` : html`<span class="status status-danger">${icon('ban')}离线</span>`}${gfwCell(s)}${cpuCell(s)}${s.problem ? html`<div class="srv-gfw"><span class="status status-warn">${icon('alert')}设置有问题</span><div class="subtle">${s.problem}</div></div>` : ''}</td>
        <td data-label="地区" class="t-nowrap"><span class="tag">${s.region_name || s.region}</span> <span class="subtle">${s.region_set ? '手动' : s.config_region ? '服务器配置' : '默认'}</span> <button type="button" class="btn btn-ghost btn-sm" data-action="server-region" data-id="${s.id}" data-focus-key="region-${s.id}">${icon('edit')}修改</button></td>
        <td data-label="分组" class="t-nowrap"><span class="tag">${s.group_name || '默认组'}</span>${s.move ? html` <span class="tag tag-accent" title="已从「${s.group_name}」的入口域名撤下，仍转发「${s.group_name}」的规则；到时间后切到「${s.move_to_name}」">→ ${s.move_to_name} · <span class="num">${fmtShortTime(s.move.switch_at)}</span> 切换</span>
          <div class="srv-move-acts"><button type="button" class="btn btn-ghost btn-sm" data-action="server-move" data-move="now" data-id="${s.id}" data-focus-key="move-now-${s.id}">立即切换</button><button type="button" class="btn btn-ghost btn-sm" data-action="server-move" data-move="cancel" data-id="${s.id}" data-focus-key="move-cancel-${s.id}">取消迁移</button></div>`
          : html` <button type="button" class="btn btn-ghost btn-sm" data-action="server-group" data-id="${s.id}" data-focus-key="group-${s.id}">${icon('edit')}修改</button>`}</td>
        <td data-label="解析">${dnsSwitch(s, list)}${shedNote(s)}</td>
        <td data-label="IPv4"><span class="mono">${s.ipv4 || '—'}</span></td>
        <td data-label="IPv6"><span class="mono cell-trunc" title="${s.ipv6 || ''}">${s.ipv6 || '—'}</span>${gfw6Cell(s)}</td>
        <td data-label="入站" class="t-right num t-nowrap" data-k="rx">${s.online ? fmtBps(s.rx_bps) : '—'}</td>
        <td data-label="出站" class="t-right num t-nowrap" data-k="tx">${s.online ? fmtBps(s.tx_bps) : '—'}</td>
        <td data-label="临时端口占用"><div class="cell-meter">${meter(pct, pct >= 85 ? 'is-danger' : pct >= 70 ? 'is-warn' : '', `${s.name} 临时端口占用`)}<span class="cell-meter-text num">${trimNum(pct, 1)}%</span></div></td>
        <td data-label="最后心跳" class="t-nowrap"><span title="${fmtDateTime(s.last_seen)}">${fmtAgo(s.last_seen)}</span></td>
        <td class="t-actions"><span class="t-actions-inner"><button type="button" class="btn btn-sm btn-ghost-danger" data-action="server-remove" data-id="${s.id}" data-focus-key="remove-${s.id}">移除服务器</button></span></td>
      </tr>`;
    })}</tbody></table></div>` : emptyBlock({ ic: 'server', title: '还没有服务器', text: '在服务器上运行安装命令，上线并上报心跳后会出现在这里。', actions: html`<button type="button" class="btn btn-primary" data-action="server-add" data-focus-key="server-add-empty">${icon('plus')}添加服务器</button>` })));
}

/* 在服务器上运行的安装脚本（面板自己提供，tools/install-agent.sh） */
function agentCmd(args) {
  return `curl -fsSL ${location.origin}/dl/install-agent.sh | bash -s -- ${args}`;
}

/* 入口域名 */
async function adminDomains(ctx) {
  adminFrame('domains');
  const [list] = await Promise.all([api('GET', '/api/admin/domains'), loadRegions(), loadGroups()]);
  if (ctx.stale()) return;
  state.adminDomains = list || [];
  drawDomains();
}
function domainPreview(name) {
  const n = String(name || '').trim().toLowerCase();
  if (!n) return html`添加后自动生成三个入口：<span class="mono">域名</span>（双栈）、<span class="mono">v4-域名</span>（仅 IPv4）、<span class="mono">v6-域名</span>（仅 IPv6）。用户的专属域名 CNAME 到双栈的那个，用户另外添加的仅 IPv4 / 仅 IPv6 专属域名 CNAME 到对应的 v4- / v6- 入口。默认地区以外的专属域名带地区代码（如 <span class="mono">abc234-sg</span>），用户有规则开在该地区后才生成。`;
  return html`将生成：<span class="mono">${n}</span>（双栈）<span class="mono">v4-${n}</span>（仅 IPv4）<span class="mono">v6-${n}</span>（仅 IPv6）`;
}
function regionSelect({ id, name, value, change, label }) {
  const all = (state.regions && state.regions.all) || [];
  return html`<span class="select-wrap"><select class="select"${attrs({ id, name, 'data-change': change, 'aria-label': label })}>${all.map((x) => html`<option value="${x.code}"${x.code === value ? raw(' selected') : ''}>${x.name}</option>`)}</select>${icon('chevronDown')}</span>`;
}
function drawDomains() {
  const body = $('#admin-body');
  if (!body) return;
  const list = state.adminDomains;
  // A group has one entry domain per region: offer the first group and
  // region without one.
  const has = (g, r) => list.some((d) => String(d.grp) === String(g) && d.region === r);
  const regions = ((state.regions && state.regions.all) || []).map((x) => x.code);
  let free = null;
  for (const g of state.adminGroups || []) {
    const r = regions.find((c) => !has(g.id, c));
    if (r) { free = { id: g.id, region: r }; break; }
  }
  setHTML(body, html`<div class="stack-lg">
    <section class="panel" aria-labelledby="dom-add-h">
      <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="dom-add-h">添加入口域名</h2><p class="panel-desc">用户在规则页看到的入口地址来自这里。每个分组在每个地区可以有一个入口域名，它只解析到这个组在所选地区的服务器，也只有这个组的用户看得到。${free ? '' : html`<strong>所有分组在所有地区都已经有入口域名了</strong>，要换域名请先删掉旧的。`}</p></div></div>
      <div class="panel-body">
        <form class="domain-form" id="domain-form" data-form="domain" novalidate>
          ${formErrorBox()}
          <div class="field"><label class="label" for="dom-group">分组</label>${groupSelect({ id: 'dom-group', name: 'group', value: free ? free.id : 1 })}</div>
          <div class="field"><label class="label" for="dom-region">地区</label>${regionSelect({ id: 'dom-region', name: 'region', value: free ? free.region : 'hk' })}</div>
          ${field({ id: 'dom-name', name: 'name', label: '域名', req: true, mono: true, validate: 'domain', placeholder: '例如 hk2.example.com', button: submitBtn(html`${icon('plus')}添加`, null) })}
          <p class="domain-preview" id="dom-preview" aria-live="polite">${domainPreview('')}</p>
        </form>
      </div>
    </section>
    <section class="panel" aria-labelledby="dom-list-h">
      <div class="panel-head"><h2 class="panel-title" id="dom-list-h">已添加的入口</h2><span class="subtle">${list.length} 组</span></div>
      ${list.length ? html`<div class="table-wrap"><table class="table">
        <thead><tr><th scope="col">双栈入口</th><th scope="col">分组</th><th scope="col">地区</th><th scope="col">仅 IPv4</th><th scope="col">仅 IPv6</th><th scope="col" class="t-right">操作</th></tr></thead>
        <tbody>${list.map((d) => html`<tr>
          <td class="t-head" data-label="双栈入口"><span class="mono">${d.name}</span></td>
          <td data-label="分组">${groupSelect({ id: `dom-g-${d.id}`, value: d.grp, change: 'domain-group', label: `${d.name} 的分组` })}</td>
          <td data-label="地区">${regionSelect({ id: `dom-r-${d.id}`, value: d.region, change: 'domain-region', label: `${d.name} 的地区` })}</td>
          <td data-label="仅 IPv4"><span class="mono">${d.v4}</span></td>
          <td data-label="仅 IPv6"><span class="mono">${d.v6}</span></td>
          <td class="t-actions"><span class="t-actions-inner"><button type="button" class="btn btn-ghost-danger btn-sm" data-action="domain-delete" data-id="${d.id}" data-focus-key="dom-${d.id}">${icon('trash')}删除</button></span></td>
        </tr>`)}</tbody></table></div>`
      : emptyBlock({ ic: 'globe', title: '还没有入口域名', text: '没有入口时，用户在规则页看不到可连接的地址。先在上面添加一个域名。' })}
    </section>
  </div>`);
}

/* 套餐 */
async function adminPlans(ctx) {
  adminFrame('plans');
  const [plans, settings] = await Promise.all([api('GET', '/api/admin/plans'), api('GET', '/api/admin/settings')]);
  if (ctx.stale()) return;
  state.adminPlans = (plans || []).slice().sort((a, b) => a.sort - b.sort);
  state.adminSettings = settings;
  drawPlans();
}
/** 「设置」里的每 TB 价格（分）；0 = 还没有设置 */
const perTBSet = () => Number(state.adminSettings && state.adminSettings.traffic_reset_fen_per_tb) || 0;
function resetPrice(gb) { return tbCeil(gb) * perTBSet(); }
/** 套餐的流量重置价：单独设置的固定价，否则按 TB 数 × 每 TB 价格；不限流量的没有 */
const planResetFen = (p) => (!(p.traffic_gb > 0) ? 0 : p.reset_fen > 0 ? p.reset_fen : resetPrice(p.traffic_gb));
const fmtCap = (mbps) => (mbps > 0 ? `${mbps} Mbps` : '不限');
function drawPlans() {
  const body = $('#admin-body');
  if (!body) return;
  const list = state.adminPlans;
  setHTML(body, html`<section class="panel" aria-labelledby="plans-h">
    <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="plans-h">套餐</h2><p class="panel-desc">流量重置价没有单独设置时 = 向上取整(每月流量 TB) × 每 TB 价格；按流量套餐也按这个每 TB 价格卖流量，批量价在「设置」里修改。限速是账号下所有规则在每台服务器上的合计上限。</p></div><button type="button" class="btn btn-primary btn-sm" data-action="plan-add" data-focus-key="plan-add">${icon('plus')}新增套餐</button></div>
    ${list.length ? html`<div class="table-wrap"><table class="table">
      <thead><tr><th scope="col">名称</th><th scope="col" class="t-right">排序</th><th scope="col" class="t-right">端口</th><th scope="col" class="t-right">月价</th><th scope="col" class="t-right">每月流量</th><th scope="col" class="t-right">限速</th><th scope="col" class="t-right">流量重置价</th><th scope="col">状态</th><th scope="col" class="t-right">操作</th></tr></thead>
      <tbody>${list.map((p) => html`<tr${p.active ? '' : raw(' class="is-dim"')}>
        <td class="t-head" data-label="名称"><strong>${p.name}</strong></td>
        <td data-label="排序" class="t-right num">${p.sort}</td>
        <td data-label="端口" class="t-right num">${p.ports}</td>
        ${p.metered ? html`<td data-label="月价" class="t-right num t-nowrap">${perTBSet() ? `${fmtYuan(perTBSet())}/TB` : '每 TB 价格未设置'}</td>
        <td data-label="每月流量" class="t-right t-nowrap">按 TB 买</td>
        <td data-label="限速" class="t-right num t-nowrap">${fmtCap(p.rate_cap_mbps)}</td>
        <td data-label="流量重置价" class="t-right">—</td>` : html`<td data-label="月价" class="t-right num t-nowrap">${fmtYuan(p.price_fen)}</td>
        <td data-label="每月流量" class="t-right num t-nowrap">${fmtGB(p.traffic_gb)}</td>
        <td data-label="限速" class="t-right num t-nowrap">${fmtCap(p.rate_cap_mbps)}</td>
        <td data-label="流量重置价" class="t-right num t-nowrap">${planResetFen(p) ? html`${fmtYuan(planResetFen(p))}${p.reset_fen > 0 ? html` <span class="subtle">固定</span>` : ''}` : '—'}</td>`}
        <td data-label="状态">${p.active ? html`<span class="status status-ok">${icon('okCircle')}上架</span>` : html`<span class="status status-muted">${icon('pauseCircle')}下架</span>`}</td>
        <td class="t-actions"><span class="t-actions-inner"><button type="button" class="btn btn-ghost btn-sm" data-action="plan-edit" data-id="${p.id}" data-focus-key="plan-${p.id}">${icon('edit')}修改</button></span></td>
      </tr>`)}</tbody></table></div>`
    : emptyBlock({ ic: 'cart', title: '还没有套餐', text: '新增套餐后，用户才能在购买页下单。', actions: html`<button type="button" class="btn btn-primary" data-action="plan-add">${icon('plus')}新增套餐</button>` })}
  </section>`);
}
function planResetHint(tbValue, resetYuan) {
  if (tbValue === '' || tbValue == null) return '填写后显示流量重置价。0 表示不限流量。';
  const tb = Number(tbValue);
  if (!(tb >= 0)) return '填写后显示流量重置价。0 表示不限流量。';
  if (tb === 0) return '不限流量，没有流量重置。建议同时设置限速，否则一个用户就能占满服务器带宽。';
  const fixed = parseFloat(resetYuan);
  if (fixed > 0) return `流量重置价：${fmtYuan(Math.round(fixed * 100))}（单独设置）`;
  const per = perTBSet();
  if (!per) return '每 TB 价格还没有设置（设置 → 流量价格），设置前这个套餐不能买流量重置；也可以在下面单独设置重置价。';
  return `流量重置价：${Math.ceil(tb)} TB × ${fmtYuan2(per)} = ${fmtYuan(Math.ceil(tb) * per)}`;
}
const planHintUpdate = () => { const h = $('#pf-tb-help'), t = $('#pf-tb'), r = $('#pf-reset'); if (h && t) h.textContent = planResetHint(t.value.trim(), r ? r.value.trim() : ''); };
function openPlanModal(plan) {
  const isEdit = !!plan;
  const nextSort = (state.adminPlans.reduce((m, p) => Math.max(m, p.sort || 0), 0) || 0) + 10;
  const p = plan || { name: '', ports: '', price_fen: '', traffic_gb: '', sort: nextSort, active: true, rate_cap_mbps: 0, reset_fen: 0 };
  const tb = p.traffic_gb === '' ? '' : trimNum(p.traffic_gb / 1024, 3);
  const resetYuan = p.reset_fen > 0 ? trimNum(p.reset_fen / 100, 2) : '';
  openModal({
    title: isEdit ? `修改套餐 · ${plan.name}` : '新增套餐',
    persistent: true,
    body: html`<form class="form" id="plan-form" data-form="plan"${attrs({ 'data-id': isEdit ? plan.id : '', 'data-metered': p.metered ? '1' : '' })} novalidate>
      ${formErrorBox()}
      ${field({ id: 'pf-name', name: 'name', label: '名称', req: true, value: p.name, validate: 'name', maxlength: 16, placeholder: '例如 包月' })}
      ${p.metered ? html`<p class="modal-text">按流量套餐：没有月费，用户按 TB 买流量，价格是「设置」里的每 TB 价格。</p>` : ''}
      <div class="settings-grid">
        ${field({ id: 'pf-ports', name: 'ports', label: '端口数', req: true, mono: true, inputmode: 'numeric', value: p.ports, validate: 'ports', affix: '个' })}
        ${p.metered ? '' : field({ id: 'pf-price', name: 'price', label: '每月价格', req: true, mono: true, inputmode: 'decimal', value: p.price_fen === '' ? '' : trimNum(p.price_fen / 100, 2), validate: 'money', affix: '元' })}
        ${p.metered ? '' : field({ id: 'pf-tb', name: 'traffic_tb', label: '每月流量', req: true, mono: true, inputmode: 'decimal', value: tb, validate: 'tbz', affix: 'TB', help: planResetHint(tb, resetYuan) })}
        ${p.metered ? '' : field({ id: 'pf-reset', name: 'reset_yuan', label: '流量重置价', opt: true, mono: true, inputmode: 'decimal', value: resetYuan, validate: 'moneyopt', affix: '元', placeholder: '自动', help: '留空 = 每月流量 TB 数 × 每 TB 价格。' })}
        ${field({ id: 'pf-cap', name: 'rate_cap', label: '限速', opt: true, mono: true, inputmode: 'numeric', value: p.rate_cap_mbps > 0 ? p.rate_cap_mbps : '', validate: 'capm', affix: 'Mbps', placeholder: '不限', help: '账号下所有规则在每台服务器上合计不超过这个速度，用户自己设的单条限速不再起作用。留空 = 不限。' })}
        ${field({ id: 'pf-sort', name: 'sort', label: '排序', req: true, mono: true, inputmode: 'numeric', value: p.sort, validate: 'int', help: '数字小的排在前面。' })}
      </div>
      ${switchField({ name: 'active', checked: p.active, label: '上架', help: p.metered ? '下架后不在首页和购买页显示，也不能再买流量；已经买过的用户继续用剩下的流量。' : '下架后不在首页和购买页显示，可以在用户管理里手动分配；正在用这个套餐的用户仍能续费。' })}
    </form>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn(isEdit ? '保存修改' : '新增套餐', 'plan-form')}`,
  });
}

/* 用户 */
let usersSeq = 0, usersDebounce = 0;
async function adminUsers(ctx) {
  const body = adminFrame('users');
  state.usersSel = new Set();
  await loadGroups();
  if (ctx.stale()) return;
  setHTML(body, html`<div class="toolbar">
      <div class="toolbar-left">
        <form class="search-form" id="user-search" data-form="user-search" role="search" novalidate>
          <label class="sr-only" for="us-q">按账号搜索用户</label>
          <span class="input-affix"><span class="search-icon">${icon('search')}</span><input class="input" type="search" id="us-q" name="q" placeholder="按邮箱或用户名搜索" value="${state.usersQuery}" autocomplete="off" spellcheck="false"></span>
          ${submitBtn('搜索', null, 'btn')}
        </form>
        <label class="sr-only" for="us-group">按分组筛选</label>
        ${groupSelect({ id: 'us-group', value: state.usersGroup, change: 'users-group', label: '按分组筛选', all: '全部分组' })}
        <label class="sr-only" for="us-sort">排序</label>
        <span class="select-wrap"><select class="select" id="us-sort" data-change="users-sort" aria-label="排序">
          <option value="new"${state.usersSort === 'bw' ? '' : raw(' selected')}>最新注册在前</option>
          <option value="bw"${state.usersSort === 'bw' ? raw(' selected') : ''}>实时带宽从高到低</option>
        </select>${icon('chevronDown')}</span>
      </div>
      <div class="toolbar-right">
        <label class="switch switch-inline" title="关闭后注册页只显示「请联系管理员开通账号」"><input class="vh-input" type="checkbox" role="switch" id="us-reg" data-change="register-open" disabled><span class="switch-track" aria-hidden="true"></span><span class="switch-text"><strong>开放注册</strong></span></label>
        <button type="button" class="btn btn-primary" data-action="user-add" data-focus-key="user-add">${icon('plus')}添加用户</button>
      </div>
    </div>
    <p class="subtle users-count" id="users-count" aria-live="polite"></p>
    <div class="users-selbar" id="users-selbar" role="region" aria-label="批量操作" hidden>
      <span class="rsel">已选 <span class="num" id="users-sel-n">0</span> 个用户</span>
      <button type="button" class="btn btn-sm btn-primary" data-action="users-move" data-focus-key="users-move">${icon('user')}调整分组</button>
      <button type="button" class="btn-link rsel-clear" data-action="users-clear-sel">取消选择</button>
    </div>
    <section class="panel" id="users-result" aria-label="用户列表">${skeletonRows(5)}</section>`);
  try { state.adminPlans = (await api('GET', '/api/admin/plans')) || []; } catch (e) { if (e.status === 401) throw e; state.adminPlans = state.adminPlans || []; }
  if (ctx.stale()) return;
  api('GET', '/api/register').then((v) => { const sw = $('#us-reg'); if (sw) { sw.checked = v.open !== false; sw.disabled = false; } }).catch(() => {});
  await loadUsers();
  ctx.onCleanup(() => clearTimeout(usersDebounce));
  // Live bandwidth: every 2 seconds while the page is open and visible.
  await pollUsersBW();
  const timer = setInterval(() => { if (!document.hidden) pollUsersBW(); }, 2000);
  ctx.onCleanup(() => clearInterval(timer));
}
/* 用户实时带宽：各台服务器上这个用户所有规则的带宽相加 */
let usersBWBusy = false;
async function pollUsersBW() {
  if (usersBWBusy) return;
  usersBWBusy = true;
  try {
    const v = await api('GET', '/api/admin/users/live');
    state.usersBW = (v && v.users) || {};
    state.usersBWTotal = (v && v.total) || [0, 0];
  } catch (e) {
    if (e.status === 401) { onUnauthorized(); return; }
    return; // keep the last numbers; the next poll tries again
  } finally { usersBWBusy = false; }
  if (!$('#users-result')) return;
  const order = () => sortedUsers().map((u) => u.id).join(',');
  if (state.usersSort === 'bw' && order() !== state.usersOrder) { drawUsers(); return; }
  document.querySelectorAll('[data-bw]').forEach((td) => setHTML(td, bwCell(td.dataset.bw)));
  usersCount();
}
const userBW = (id) => (state.usersBW || {})[String(id)] || [0, 0];
function bwCell(id) {
  const [i, o] = userBW(id);
  if (!i && !o) return html`<span class="subtle">—</span>`;
  return html`<span class="bw-line"><span class="bw-k">入</span>${fmtBps(i)}</span><span class="bw-line"><span class="bw-k">出</span>${fmtBps(o)}</span>`;
}
function sortedUsers() {
  const list = state.adminUsers || [];
  if (state.usersSort !== 'bw') return list;
  const sum = (u) => { const [i, o] = userBW(u.id); return i + o; };
  return list.slice().sort((a, b) => sum(b) - sum(a) || b.id - a.id);
}
function usersCount() {
  const count = $('#users-count');
  if (!count) return;
  const list = state.adminUsers || [], q = state.usersQuery, g = state.usersGroup;
  const [ti, to] = state.usersBWTotal || [0, 0];
  const active = list.filter((u) => { const [i, o] = userBW(u.id); return i + o > 0; }).length;
  count.textContent = (q || g ? `找到 ${list.length} 个用户` : `共 ${list.length} 个用户`)
    + (ti || to ? ` · ${active} 个在用，全站合计 入 ${fmtBps(ti)} 出 ${fmtBps(to)}` : '');
}
async function loadUsers() {
  const box = $('#users-result');
  if (!box) return;
  const seq = ++usersSeq;
  box.setAttribute('aria-busy', 'true');
  try {
    const list = await api('GET', `/api/admin/users?q=${encodeURIComponent(state.usersQuery)}&group=${encodeURIComponent(state.usersGroup || '')}`);
    if (seq !== usersSeq || !box.isConnected) return;
    state.adminUsers = list || [];
    drawUsers();
  } catch (e) {
    if (seq !== usersSeq) return;
    if (e.status === 401) { onUnauthorized(); return; }
    setHTML(box, errorBlock(e.message, 'users-retry'));
  } finally {
    box.removeAttribute('aria-busy');
  }
}
function drawUsers() {
  const box = $('#users-result'), count = $('#users-count');
  if (!box) return;
  const list = sortedUsers(), q = state.usersQuery, g = state.usersGroup;
  state.usersOrder = list.map((u) => u.id).join(',');
  const ids = new Set(list.map((u) => String(u.id)));
  Array.from(state.usersSel).forEach((id) => { if (!ids.has(id)) state.usersSel.delete(id); });
  if (count) usersCount();
  if (!list.length) {
    syncUsersSelection();
    const where = g ? `「${groupLabel(g)}」里` : '';
    setHTML(box, emptyBlock({ ic: 'search', title: q ? `${where}没有找到包含「${q}」的用户` : g ? `「${groupLabel(g)}」里还没有用户` : '还没有用户', text: q ? '检查一下拼写，或者只输入邮箱的一部分。' : g ? '在「全部分组」里勾选用户，用「调整分组」把他们调进来。' : '用户注册后会出现在这里。', actions: q || g ? html`<button type="button" class="btn" data-action="users-clear">清空筛选</button>` : '' }));
    return;
  }
  const allOn = list.every((u) => state.usersSel.has(String(u.id)));
  keepScrollX(box, () => setHTML(box, html`<div class="table-wrap"><table class="table users-table">
    <thead><tr><th scope="col" class="t-check"><label class="rcheck-hit"><input type="checkbox" class="rcheck" data-change="user-select-all" id="users-all" aria-label="全选列表中的用户"${allOn ? raw(' checked') : ''}></label></th><th scope="col">账号</th><th scope="col">分组</th><th scope="col">套餐</th><th scope="col">到期</th><th scope="col" class="t-right">规则 / 端口</th><th scope="col">本月流量</th><th scope="col">实时带宽</th><th scope="col">状态</th><th scope="col" class="t-right">操作</th></tr></thead>
    <tbody>${list.map((u) => {
      const expired = u.plan_id && u.plan_expires && toDate(u.plan_expires) < new Date();
      const quota = Number(u.traffic_quota) || 0, used = Number(u.traffic_used) || 0;
      const pct = quota ? (used / quota) * 100 : 0;
      const sel = state.usersSel.has(String(u.id));
      const cls = [u.disabled ? 'is-dim' : '', sel ? 'is-selected' : ''].filter(Boolean).join(' ');
      return html`<tr${attrs({ class: cls })} data-user-row="${u.id}">
        <td class="t-check"><label class="rcheck-hit"><input type="checkbox" class="rcheck" data-change="user-select" data-id="${u.id}" aria-label="选择 ${u.email}"${sel ? raw(' checked') : ''}></label></td>
        <td class="t-head" data-label="账号"><span class="cell-trunc" title="${u.email}">${u.email}</span>${u.entry_name ? html`<span class="cell-sub mono cell-trunc" title="专属入口域名：${u.entry_name}（CNAME 到所在分组入口域名的${u.entry_mode === 'v4' ? '仅 IPv4' : u.entry_mode === 'v6' ? '仅 IPv6' : '双栈'}名字）">${u.entry_name}${u.entry_mode ? ` · ${u.entry_mode === 'v4' ? '仅 IPv4' : '仅 IPv6'}` : ''}</span>` : ''}</td>
        <td data-label="分组"><span class="tag">${u.group_name || '默认组'}</span></td>
        <td data-label="套餐">${u.metered ? meteredName() : u.plan_name || '免费'}${expired && !u.metered ? html` <span class="status status-danger">已到期</span>` : ''}${u.rate_cap > 0 ? html`<span class="cell-sub num" title="${u.rate_cap_override != null ? '限速由管理员设置' : '套餐限速'}">限速 ${u.rate_cap} Mbps${u.rate_cap_override != null ? '*' : ''}</span>` : ''}</td>
        <td data-label="到期" class="num t-nowrap">${u.plan_expires && !u.metered ? fmtDate(u.plan_expires) : '—'}</td>
        <td data-label="规则" class="t-right num t-nowrap" title="${u.ports_override != null ? '端口数由管理员设置' : '端口数跟随套餐'}">${u.rules} / ${u.ports < 0 ? '不限' : u.ports}${u.ports_override != null ? '*' : ''}</td>
        <td data-label="本月流量"><div class="cell-meter">${quota ? meter(pct, meterCls(pct), `${u.email} 本月流量`) : ''}<span class="cell-meter-text num">${fmtBytes(used)} / ${quota ? fmtBytes(quota) : '—'}</span>${Number(u.traffic_bought) > 0 ? html`<span class="cell-meter-text num${u.metered && Number(u.traffic_left) <= 0 ? ' text-danger' : ''}">已购剩余 ${fmtBytes(Math.max(0, Number(u.traffic_left) || 0))}</span>` : ''}</div></td>
        <td data-label="实时带宽" class="num t-nowrap" data-bw="${u.id}">${bwCell(u.id)}</td>
        <td data-label="状态">${u.disabled ? html`<span class="status status-danger">${icon('ban')}已停用</span>` : html`<span class="status status-ok">${icon('okCircle')}正常</span>`}</td>
        <td class="t-actions"><span class="t-actions-inner"><button type="button" class="btn btn-sm" data-action="user-edit" data-id="${u.id}" data-focus-key="user-${u.id}">管理</button></span></td>
      </tr>`;
    })}</tbody></table></div>`));
  syncUsersSelection();
}
function syncUsersSelection() {
  const list = state.adminUsers || [], sel = state.usersSel, n = sel.size;
  const all = document.getElementById('users-all');
  if (all) { const on = list.length > 0 && list.every((u) => sel.has(String(u.id))); all.checked = on; all.indeterminate = n > 0 && !on; }
  $$('#users-result tr[data-user-row]').forEach((tr) => {
    const on = sel.has(tr.dataset.userRow);
    tr.classList.toggle('is-selected', on);
    const cb = tr.querySelector('input[data-change="user-select"]');
    if (cb) cb.checked = on;
  });
  const bar = document.getElementById('users-selbar');
  if (bar) bar.hidden = !n;
  const num = document.getElementById('users-sel-n');
  if (num) num.textContent = String(n);
}
function openMoveUsers() {
  const ids = Array.from(state.usersSel);
  if (!ids.length) return;
  const users = (state.adminUsers || []).filter((u) => state.usersSel.has(String(u.id)));
  const groups = state.adminGroups || [];
  const first = groups.find((g) => !groupBlocked(g) && !users.every((u) => String(u.group) === String(g.id)));
  openModal({
    title: `调整 ${ids.length} 个用户的分组`,
    returnFocus: () => $('[data-focus-key="users-move"]'),
    body: html`<form class="form" id="move-form" data-form="moveUsers" novalidate>
      ${formErrorBox()}
      <div class="field"><label class="label" for="mv-group">调到</label>
        <span class="select-wrap"><select class="select" id="mv-group" name="group">${groups.map((g) => {
          const why = groupBlocked(g);
          return html`<option value="${g.id}"${why ? raw(' disabled') : ''}${first && g.id === first.id ? raw(' selected') : ''}>${g.name}${why ? `（${why}，不能调入）` : `（${g.servers} 台服务器）`}</option>`;
        })}</select>${icon('chevronDown')}</span></div>
      <ul class="list-dots modal-note">
        <li>用户的规则马上在新组的服务器上运行，入口地址换成新组的域名。</li>
        <li>原组的服务器继续转发这些规则 2 小时，之后停止，留给用户改客户端的时间。用户的规则页会提示入口已更换。</li>
        <li>新组里已经被别人用了的端口，这条规则会暂停并提示用户换端口；端口空出来后自动恢复。</li>
      </ul>
    </form>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn('调整分组', 'move-form')}`,
  });
}
function openUserAdd() {
  openModal({
    title: '添加用户', size: 'sm', persistent: true, returnFocus: () => $('[data-focus-key="user-add"]'),
    body: html`<form class="form" id="user-add-form" data-form="userAdd" novalidate>
      ${formErrorBox()}
      ${field({ id: 'ua-name', name: 'username', label: '用户名', req: true, mono: true, validate: 'username', autocomplete: 'off', placeholder: '例如 zhangsan', help: '用户用它登录。字母、数字和 _ . -，2 到 32 位，大写会转成小写；也可以填邮箱。密码自动生成。' })}
    </form>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn('添加', 'user-add-form')}`,
  });
}
function openUserCreated(v) {
  const text = `用户名：${v.username}\n密码：${v.password}`;
  openModal({
    title: '用户已创建', size: 'sm', persistent: true, returnFocus: () => $(`[data-focus-key="user-${v.id}"]`) || $('[data-focus-key="user-add"]'),
    body: html`<dl class="cred">
        <div class="cred-row"><dt>用户名</dt><dd class="mono">${v.username}</dd></div>
        <div class="cred-row"><dt>密码</dt><dd class="mono">${v.password}</dd></div>
      </dl>
      <p class="help">密码只显示这一次，关掉窗口后就看不到了；忘了可以在「管理用户」里重置。</p>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">关闭</button><button type="button" class="btn btn-primary" data-action="copy" data-copy="${text}" data-copy-label="用户名和密码" data-autofocus>${icon('copy')}复制用户名和密码</button>`,
  });
}
const meteredName = () => ((state.adminPlans || []).find((p) => p.metered) || { name: '按流量' }).name;
function openUserModal(u) {
  const plans = (state.adminPlans || []).filter((p) => !p.metered);
  const hasPlan = !!u.plan_id;
  const quota = Number(u.traffic_quota) || 0;
  openModal({
    title: '管理用户', size: 'lg', persistent: true,
    body: html`<form class="form" id="user-form" data-form="user" data-id="${u.id}" novalidate>
      ${formErrorBox()}
      <p class="modal-text"><strong class="mono">${u.email}</strong> · 规则 ${u.rules} 条 · 本月已用 <span class="num">${fmtBytes(u.traffic_used)}</span>${quota ? html` / <span class="num">${fmtBytes(quota)}</span>` : ''}</p>
      <div class="settings-grid">
        <div class="field">
          <label class="label" for="uf-plan">包月套餐</label>
          <span class="select-wrap"><select class="select" id="uf-plan" name="plan_id" data-change="uf-plan">
            <option value=""${hasPlan ? '' : raw(' selected')}>无（免费或按流量）</option>
            ${plans.map((p) => html`<option value="${p.id}"${String(p.id) === String(u.plan_id) ? raw(' selected') : ''}>${p.name} · ${p.ports} 端口 · ${fmtGB(p.traffic_gb)}${p.active ? '' : '（已下架）'}</option>`)}
          </select>${icon('chevronDown')}</span>
        </div>
        ${field({ id: 'uf-exp', name: 'plan_expires', type: 'date', label: '到期日', mono: true, value: hasPlan ? hkDateInput(u.plan_expires) : '', disabled: !hasPlan, help: '按香港时间当天 23:59 到期。选择免费时会清空。' })}
        ${field({ id: 'uf-cap', name: 'rate_cap', label: '限速', mono: true, inputmode: 'numeric', value: u.rate_cap_override != null ? u.rate_cap_override : '', placeholder: '跟随套餐', affix: 'Mbps', help: `填了就用这个速度，代替套餐的限速：这个用户所有规则在每台服务器上合计不超过它；0 = 不限；留空跟随套餐。现在 ${u.rate_cap > 0 ? u.rate_cap + ' Mbps' : '不限'}。` })}
        ${field({ id: 'uf-ports', name: 'ports', label: '端口数', mono: true, inputmode: 'numeric', value: u.ports_override != null ? u.ports_override : '', placeholder: '跟随套餐', affix: '个', help: `填了就用这个数，代替套餐的端口数（有套餐时才生效）；留空跟随套餐。现在可用 ${u.ports < 0 ? '不限' : u.ports + ' 个'}，已用 ${u.rules} 条。` })}
        ${field({ id: 'uf-pw', name: 'new_password', label: '重置密码', mono: true, validate: 'optpass', autocomplete: 'new-password', placeholder: '留空则不修改', help: '保存后新密码立即生效，请把它告诉用户。', cls: 'span-2', button: html`<button type="button" class="btn" data-action="gen-password">生成</button><button type="button" class="icon-btn" data-action="copy-field" data-target="uf-pw" aria-label="复制新密码" title="复制">${icon('copy')}</button>` })}
      </div>
      ${field({ id: 'uf-add-gb', name: 'add_traffic_gb', label: `给「${meteredName()}」加流量`, mono: true, inputmode: 'numeric', placeholder: '留空则不修改', affix: 'GB', help: Number(u.traffic_bought) > 0 ? `已购 ${fmtBytes(u.traffic_bought)}，剩余 ${fmtBytes(Math.max(0, Number(u.traffic_left) || 0))}。填负数可以扣掉（先扣快到期的）。加的流量和用户自己买的一样，${validDays()} 天内有效。1 TB = 1024 GB。` : `这个用户还没买过流量。加了以后，没有包月套餐时就按流量套餐使用，${validDays()} 天内有效。1 TB = 1024 GB。` })}
      ${switchField({ name: 'reset_traffic', label: '重置本月流量', help: `保存时把本月已用流量（${fmtBytes(u.traffic_used)}）清零，因流量用完暂停的规则 1 分钟内恢复。` })}
      ${switchField({ name: 'disabled', checked: !!u.disabled, label: '停用账号', help: '停用后该用户无法登录，所有规则停止转发。' })}
    </form>`,
    foot: html`<button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn('保存', 'user-form')}`,
  });
}

/* 订单 */
async function adminOrders(ctx) {
  adminFrame('orders');
  const list = await api('GET', '/api/admin/orders');
  if (ctx.stale()) return;
  state.adminOrders = (list || []).slice().sort((a, b) => (toDate(b.created_at) || 0) - (toDate(a.created_at) || 0));
  drawAdminOrders();
}
function drawAdminOrders() {
  const body = $('#admin-body');
  if (!body) return;
  const all = state.adminOrders, f = state.adminOrdersFilter;
  const counts = { all: all.length, paid: all.filter((o) => o.status === 'paid').length, pending: all.filter((o) => o.status === 'pending').length, cancelled: all.filter((o) => o.status === 'cancelled').length };
  const list = f === 'all' ? all : all.filter((o) => o.status === f);
  const paidSum = list.filter((o) => o.status === 'paid').reduce((s, o) => s + (Number(o.amount_fen) || 0), 0);
  const filters = [['all', '全部'], ['paid', '已支付'], ['pending', '待支付'], ['cancelled', '已取消']];
  setHTML(body, html`<section class="panel" aria-labelledby="ao-h">
    <div class="panel-head">
      <div class="panel-head-text"><h2 class="panel-title" id="ao-h">订单</h2><p class="panel-desc">当前列表 ${list.length} 笔，其中已支付合计 <span class="num">${fmtYuan(paidSum)}</span>。下单 10 分钟没有支付的订单自动取消；用别的方式收到钱的，可以点「标记已支付」。</p></div>
      <div class="filters" role="group" aria-label="按状态筛选">${filters.map(([k, l]) => html`<button type="button" class="filter-btn" data-action="ao-filter" data-filter="${k}" aria-pressed="${f === k ? 'true' : 'false'}" data-focus-key="ao-${k}">${l}<span class="count">${counts[k]}</span></button>`)}</div>
    </div>
    ${list.length ? html`<div class="table-wrap"><table class="table ao-table">
      <thead><tr><th scope="col">订单号</th><th scope="col">用户</th><th scope="col">内容</th><th scope="col" class="t-right">金额</th><th scope="col">状态</th><th scope="col">交易号</th><th scope="col">创建时间</th><th scope="col" class="t-right">操作</th></tr></thead>
      <tbody>${list.map((o) => html`<tr>
        <td class="t-head" data-label="订单号"><span class="num">#${o.id}</span></td>
        <td data-label="用户"><span class="cell-trunc" title="${o.email}">${o.email}</span></td>
        <td data-label="内容" class="t-nowrap">${orderContent(o)}</td>
        <td data-label="金额" class="t-right num t-nowrap">${fmtYuan(o.amount_fen)}${o.usdt_amount ? html`<br><span class="help">${o.usdt_amount} USDT</span>` : ''}</td>
        <td data-label="状态">${orderStatus(o)}</td>
        <td data-label="交易号">${manualBy(o) ? html`<span class="cell-trunc cell-trunc-sm" title="管理员 ${manualBy(o)} 手动标记">手动标记 · ${manualBy(o)}</span>`
          : o.tx_url && safeUrl(o.tx_url, 'link') ? html`<a class="mono cell-trunc cell-trunc-sm" href="${safeUrl(o.tx_url, 'link')}" target="_blank" rel="noopener noreferrer" title="${payName(o.pay_type)} ${o.usdt_amount || ''} USDT">${o.trade_no}</a>` : html`<span class="mono cell-trunc cell-trunc-sm" title="${o.trade_no || ''}">${o.trade_no || '—'}</span>`}</td>
        <td data-label="创建时间" class="num t-nowrap">${fmtDateTime(o.created_at)}</td>
        <td class="t-actions">${o.status !== 'paid' ? html`<span class="t-actions-inner"><button type="button" class="btn btn-sm" data-action="ao-paid" data-id="${o.id}" data-focus-key="ao-paid-${o.id}">标记已支付</button></span>` : ''}</td>
      </tr>`)}</tbody></table></div>`
    : emptyBlock({ ic: 'receipt', title: f === 'all' ? '还没有订单' : `没有「${(filters.find(([k]) => k === f) || [])[1]}」的订单`, text: f === 'all' ? '用户下单后会出现在这里。' : '换个筛选条件看看。', actions: f === 'all' ? '' : html`<button type="button" class="btn" data-action="ao-filter" data-filter="all">查看全部订单</button>` })}
  </section>`);
}

/* 设置：新用户分组、支付 */
async function adminSettings(ctx) {
  adminFrame('settings');
  const [s, pay, plans, probe] = await Promise.all([api('GET', '/api/admin/settings'), api('GET', '/api/pay/types'), api('GET', '/api/admin/plans'), api('GET', '/api/admin/probe'), loadGroups()]);
  if (ctx.stale()) return;
  state.adminSettings = s;
  state.adminProbe = probe;
  state.probePwEdit = false;
  state.adminPlans = (plans || []).slice().sort((a, b) => a.sort - b.sort);
  drawSettings(pay);
}
/** 每 TB 价格：没有内置价格。设置前可以留空（不卖按流量、没有单独重置价的包月套餐不能重置），设置后不能清空 */
function perTBField(fen) {
  const yuan = fen > 0 ? trimNum(fen / 100, 2) : '';
  return field({ id: 'st-tb', name: 'traffic_reset_yuan', label: '每 TB 价格', req: fen > 0, opt: !(fen > 0), mono: true, inputmode: 'decimal', value: yuan, validate: fen > 0 ? 'money' : 'moneyunset', affix: '元/TB', placeholder: fen > 0 ? '' : '尚未设置', help: resetTable(yuan) });
}
function resetTable(perYuan) {
  if (perYuan === '' && !perTBSet()) return '尚未设置：按流量套餐不能上架，没有单独设置重置价的包月套餐不能买流量重置。';
  const per = Math.round(parseFloat(perYuan) * 100);
  if (!Number.isFinite(per)) return '填写后显示各套餐的流量重置价。';
  const resets = state.adminPlans.filter((p) => p.active && !p.metered && p.traffic_gb > 0).map((p) => `${p.name} 重置 ${fmtYuan(p.reset_fen > 0 ? p.reset_fen : tbCeil(p.traffic_gb) * per)}`);
  if (state.adminPlans.some((p) => p.active && p.metered)) resets.unshift(`按流量 ${fmtYuan(per)}/TB`);
  return resets.join(' · ') || '暂无上架套餐。';
}
const RATE_NAMES = { okx: 'OKX', binance: '币安', htx: '火币', coingecko: 'CoinGecko', 'usd-cny': '美元汇率', fallback: '备用汇率' };
function usdtSettings(s) {
  const v = s.usdt || {};
  const srcName = (k) => String(k || '').split('+').map((x) => RATE_NAMES[x] || x).join(' + ');
  const sources = Object.entries(v.sources || {}).map(([k, r]) => `${RATE_NAMES[k] || k} ${trimNum(r, 4)}`).join(' · ');
  const rateLine = v.charged
    ? html`当前收款汇率 <strong class="num">1 USDT = ¥${trimNum(v.charged, 4)}</strong>（${srcName(v.charge_by === 'fallback' ? 'fallback' : v.source)}${v.at && v.charge_by !== 'fallback' ? `，${fmtDateTime(v.at)} 更新` : ''}）${sources ? html`<br><span class="help">各来源：${sources}</span>` : ''}`
    : html`还没有拿到汇率：填好收款地址后约 1 分钟内获取；都取不到时用下面的备用汇率。`;
  const errs = Object.entries(v.errors || {}).map(([k, e]) => `${CHAIN_NAMES[k] || k}：${e}`);
  const pays = v.payments || [];
  return html`<section class="panel" aria-labelledby="usdt-h">
    <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="usdt-h">USDT 收款</h2><p class="panel-desc">填了地址的网络就会出现在支付方式里。金额按实时汇率换算（OKX、币安、火币 C2C 卖价的中位数，10 分钟更新一次），每个订单的金额末几位不同，面板读链上转账自动到账。只填你自己能控制的钱包地址；交易所的充值地址可能收不到或不入账。</p></div></div>
    <div class="panel-body settings-grid">
      <div class="span-2 usdt-rate">${rateLine}</div>
      ${errs.length ? html`<div class="alert alert-warn span-2">${icon('alert')}<div class="alert-body">读取区块链出错：${errs.join('；')}</div></div>` : ''}
      ${field({ id: 'st-ut', name: 'usdt_trx_addr', label: 'TRON（TRC20）收款地址', mono: true, opt: true, value: s.usdt_trx_addr, validate: 'tron', placeholder: 'T…', cls: 'span-2' })}
      ${field({ id: 'st-ub', name: 'usdt_bsc_addr', label: 'BSC（BEP20）收款地址', mono: true, opt: true, value: s.usdt_bsc_addr, validate: 'evm', placeholder: '0x…', cls: 'span-2' })}
      ${field({ id: 'st-up', name: 'usdt_pol_addr', label: 'Polygon 收款地址', mono: true, opt: true, value: s.usdt_pol_addr, validate: 'evm', placeholder: '0x…', cls: 'span-2' })}
      ${field({ id: 'st-um', name: 'usdt_markup', label: '加价', mono: true, opt: true, inputmode: 'decimal', value: s.usdt_markup, validate: 'pct', affix: '%', placeholder: '0', help: '正数让 USDT 付款多付一点（抵手续费和汇率波动），负数是优惠。' })}
      ${field({ id: 'st-uf', name: 'usdt_rate_fallback', label: '备用汇率', mono: true, opt: true, inputmode: 'decimal', value: s.usdt_rate_fallback, validate: 'fxrate', affix: '元/USDT', placeholder: '例如 7.2', help: '实时汇率 2 小时都取不到时才用；不填则那时暂停 USDT 收款。' })}
    </div>
    ${pays.length ? html`<div class="table-wrap"><table class="table">
      <thead><tr><th scope="col">时间</th><th scope="col">网络</th><th scope="col" class="t-right">金额</th><th scope="col">付款地址</th><th scope="col">订单</th><th scope="col">交易</th></tr></thead>
      <tbody>${pays.map((p) => html`<tr>
        <td data-label="时间" class="num t-nowrap">${fmtDateTime(p.time)}</td>
        <td data-label="网络">${CHAIN_NAMES[p.chain] || p.chain}</td>
        <td data-label="金额" class="t-right num">${p.amount}</td>
        <td data-label="付款地址"><span class="mono cell-trunc cell-trunc-sm" title="${p.from}">${p.from}</span></td>
        <td data-label="订单">${p.order_id ? html`<span class="num">#${p.order_id}</span>${p.how === 'claim' ? html` <span class="help">（凭哈希核对）</span>` : ''}` : html`<span class="status status-warn">未匹配</span>`}</td>
        <td data-label="交易">${safeUrl(p.tx_url, 'link') ? html`<a class="mono cell-trunc cell-trunc-sm" href="${safeUrl(p.tx_url, 'link')}" target="_blank" rel="noopener noreferrer">${p.tx_hash}</a>` : p.tx_hash}</td>
      </tr>`)}</tbody></table></div>` : ''}
  </section>`;
}
function tgSettings(s) {
  const t = s.tg || {};
  const line = !t.bot
    ? html`<div class="alert alert-info">${icon('info')}<div class="alert-body">还没有设置机器人。设置后，用户可以在「账号」页绑定 Telegram，然后在登录页用 Telegram 登录。</div></div>`
    : t.error
      ? html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body">机器人 <strong>@${t.bot}</strong>：${t.error}${t.error_at ? `（${fmtDateTime(t.error_at)}）` : ''}</div></div>`
      : html`<div class="alert alert-info">${icon('okCircle')}<div class="alert-body">已连接机器人 <a href="https://t.me/${t.bot}" target="_blank" rel="noopener noreferrer">@${t.bot}</a>${t.polling ? '，正在接收消息。' : '。'}</div></div>`;
  return html`<form class="panel" id="tg-form" data-form="tgbot" novalidate aria-labelledby="tgs-h">
    <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="tgs-h">Telegram 登录</h2><p class="panel-desc">在 Telegram 里找 @BotFather，发送 /newbot 建一个新机器人，把它给的 token 填到这里，保存时会先向 Telegram 核对。请用专门给面板建的机器人：面板会接管它收到的所有消息。</p></div></div>
    <div class="panel-body stack-md">
      ${line}
      ${formErrorBox()}
      ${field({ id: 'st-tg', name: 'tg_token', type: 'password', label: '机器人 token', mono: true, autocomplete: 'new-password', placeholder: t.bot ? '已设置，填新的 token 可更换机器人' : '123456789:AA…', help: '只写字段：保存后不会再显示。更换机器人后，用户已有的绑定照样能用。', pwToggle: true })}
    </div>
    <div class="panel-foot tg-foot">${submitBtn(t.bot ? '更换机器人' : '保存并检查', null)}${t.bot ? html`<button type="button" class="btn" data-action="tg-clear">停用 Telegram 登录</button>` : ''}</div>
  </form>`;
}
/* 探针：独立的只读状态页（/probe），有自己的访问密码。改动立即保存。 */
function probeSettings() {
  const p = state.adminProbe;
  if (!p) return '';
  const on = !!p.enabled, set = !!p.pass_set, edit = state.probePwEdit || !set;
  const groups = p.groups || [];
  const none = groups.length > 0 && !groups.some((g) => g.shown);
  const badge = p.active
    ? html`<span class="status status-ok">${icon('check')}已开启</span>`
    : html`<span class="status status-muted">${icon('pauseCircle')}${on ? '等待设置密码' : '已关闭'}</span>`;
  const pwView = html`<div class="probe-pw">
      <span class="status status-ok">${icon('check')}已设置</span>
      <span class="help">上次修改：${p.pass_at ? fmtDateTime(p.pass_at * 1000) : '—'}。密码不会在这里显示。</span>
      <button type="button" class="btn btn-sm" data-action="probe-pw-edit">修改密码</button>
    </div>`;
  const pwEdit = html`<div class="stack-md">
      <div class="input-group">
        <input class="input mono" id="pb-pw" type="password" autocomplete="new-password" aria-labelledby="pb-pw-label" aria-describedby="pb-pw-help" placeholder="${set ? '新密码，至少 8 位' : '设置访问密码，至少 8 位'}" maxlength="72" data-enter="probe-pw-save">
        <button type="button" class="btn btn-primary" data-action="probe-pw-save">保存</button>
        ${set ? html`<button type="button" class="btn btn-ghost" data-action="probe-pw-cancel">取消</button>` : ''}
      </div>
      <p class="field-error" id="pb-pw-err" role="alert" hidden></p>
      <span class="help" id="pb-pw-help">${set ? '保存后，已经输过旧密码的设备需要重新输入。' : '探针要先有访问密码才能开启。把它和探针地址一起发给要看的人。'}</span>
    </div>`;
  return html`<section class="panel" id="probe-panel" aria-labelledby="pb-h">
    <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="pb-h">探针</h2><p class="panel-desc">一个独立的只读状态页。知道访问密码的人不用面板账号就能看所有转发服务器的状态。</p></div>${badge}</div>
    <div class="panel-body stack-lg">
      <label class="switch"><input class="vh-input" type="checkbox" role="switch" id="pb-on" data-change="probe-on"${attrs({ checked: on, disabled: !set })}><span class="switch-track" aria-hidden="true"></span><span class="switch-text"><strong>开启探针</strong><span class="help">${set ? '关闭后，打开探针地址只会看到「探针未开启」。' : '先在下面设置访问密码，才能开启。'}</span></span></label>
      ${set && !on ? html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body">探针已关闭。下面的设置会保留，重新开启后继续生效。</div></div>` : ''}
      <hr class="probe-sep">
      <div class="field"><span class="label" id="pb-pw-label">访问密码</span>${edit ? pwEdit : pwView}</div>
      ${field({ id: 'pb-url', name: 'probe_url', label: '探针地址', mono: true, value: p.url, readonly: true, help: '把地址和访问密码一起发给要看的人。', button: html`<button type="button" class="btn" data-action="copy-field" data-target="pb-url">${icon('copy')}复制</button>` })}
      <hr class="probe-sep">
      <label class="switch"><input class="vh-input" type="checkbox" role="switch" id="pb-ip" data-change="probe-ip"${attrs({ checked: !!p.show_ip })}><span class="switch-track" aria-hidden="true"></span><span class="switch-text"><strong>显示服务器 IP 和入口域名</strong><span class="help">关闭时，探针里的 IP 打码成 <code>203.0.•••.•••</code>，入口域名不显示（域名能解析出同样的 IP）。</span></span></label>
      <div class="field" role="group" aria-labelledby="pb-g-label">
        <span class="label" id="pb-g-label">显示哪些分组</span>
        <div class="seg">${groups.map((g) => html`<label class="seg-item"><input class="vh-input" type="checkbox"${attrs({ value: g.id, checked: g.shown, 'data-change': 'probe-group', 'data-focus-key': `pbg-${g.id}` })}><span class="seg-chip">${g.name} · ${g.servers} 台</span></label>`)}</div>
        <span class="help">${none ? '一个分组都没选，探针里不会显示任何服务器。' : '没选中的分组不会出现在探针里。以后新建的分组默认显示。'}</span>
      </div>
      <hr class="probe-sep">
      <div class="probe-row">
        <div class="field"><span class="label">让所有人重新输入密码</span><span class="help">所有记住了密码的设备都会回到密码页，包括你自己的。密码本身不变。</span></div>
        <button type="button" class="btn" data-action="probe-revoke"${attrs({ disabled: !set })}>让所有人重新输入</button>
      </div>
    </div>
    <div class="panel-foot probe-foot"><span class="help">改动会立即保存并生效。</span><a class="btn btn-sm" href="/probe" target="_blank" rel="noopener">${icon('external')}去看探针</a></div>
  </section>`;
}
function drawProbe(focusSel) {
  const old = $('#probe-panel');
  if (!old) return;
  const tmp = document.createElement('div');
  setHTML(tmp, probeSettings());
  if (tmp.firstElementChild) old.replaceWith(tmp.firstElementChild);
  if (focusSel) { const el = $(focusSel); if (el) el.focus(); }
}
async function probeSave(body, done, focusSel) {
  state.adminProbe = await api('PUT', '/api/admin/probe', body);
  drawProbe(focusSel);
  if (done) toast(done);
}
function drawSettings(pay) {
  const body = $('#admin-body');
  if (!body) return;
  if (pay === undefined) pay = state.adminPay; else state.adminPay = pay;
  const s = state.adminSettings || {};
  const types = [['', html`${payLogo('alipay')}${payLogo('wxpay')}支付宝和微信`], ['alipay', html`${payLogo('alipay')}仅支付宝`], ['wxpay', html`${payLogo('wxpay')}仅微信支付`]];
  const readyNames = pay && pay.types ? pay.types.map(payName).join('、') : '';
  setHTML(body, html`<div class="stack-lg"><form class="stack-lg" id="settings-form" data-form="settings" novalidate>
    <section class="panel" aria-labelledby="nug-h">
      <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="nug-h">新用户</h2><p class="panel-desc">自助注册的用户和在「用户」里添加的用户进入哪个分组，选了就生效。已有用户不受影响，要调整请在「用户」里调组。</p></div></div>
      <div class="panel-body settings-grid">
        <div class="field"><label class="label" for="st-nug">新用户分组</label>${groupSelect({ id: 'st-nug', value: s.new_user_group, change: 'new-user-group' })}<p class="help">分组里要有服务器和入口域名才能选。</p></div>
      </div>
    </section>
    ${pay && pay.ready
      ? html`<div class="alert alert-info">${icon('okCircle')}<div class="alert-body">在线支付已就绪：${readyNames}。</div></div>`
      : html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body">在线支付未就绪：请填写网关地址、商户 ID 和商户密钥。未就绪时用户无法下单。</div></div>`}
    ${formErrorBox()}
    <section class="panel" aria-labelledby="epay-h">
      <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="epay-h">易支付</h2><p class="panel-desc">二维码直接显示在面板里，用户也可以改用收银台页面付款。</p></div></div>
      <div class="panel-body settings-grid">
        ${field({ id: 'st-gw', name: 'epay_gateway', label: '网关地址', req: true, mono: true, value: s.epay_gateway, validate: 'url', placeholder: 'https://pay.example.com/', cls: 'span-2' })}
        ${field({ id: 'st-pid', name: 'epay_pid', label: '商户 ID', req: true, mono: true, value: s.epay_pid, validate: 'required' })}
        ${field({ id: 'st-key', name: 'epay_key', type: 'password', label: '商户密钥', mono: true, autocomplete: 'new-password', placeholder: s.epay_key_set ? '已设置，留空则不修改' : '尚未设置', help: s.epay_key_set ? '只写字段：已保存的密钥不会再显示。' : '首次配置必填。保存后不会再显示。', pwToggle: true })}
        <div class="field span-2">
          <span class="label" id="st-types-label">启用的支付方式</span>
          <div class="seg" role="radiogroup" aria-labelledby="st-types-label">${types.map(([v, l]) => html`<label class="seg-item"><input class="vh-input" type="radio"${attrs({ name: 'epay_types', value: v, checked: (s.epay_types || '') === v })}><span class="seg-chip">${l}</span></label>`)}</div>
        </div>
        ${field({ id: 'st-notify', name: 'notify_url', label: '异步通知地址', mono: true, value: s.notify_url, readonly: true, help: '系统生成，只读。', cls: 'span-2', button: html`<button type="button" class="btn" data-action="copy-field" data-target="st-notify">${icon('copy')}复制</button>` })}
      </div>
    </section>
    <section class="panel" aria-labelledby="reset-h">
      <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="reset-h">流量价格</h2><p class="panel-desc">按流量套餐每 TB 卖这个价，一次买得多可以用批量价；包月套餐没有单独设置重置价的，流量重置价 = 套餐流量 TB 数（向上取整）× 这个价。修改后对新订单立即生效。</p></div></div>
      <div class="panel-body settings-grid">
        ${perTBField(Number(s.traffic_reset_fen_per_tb) || 0)}
        ${field({ id: 'st-tiers', name: 'traffic_tiers', label: '批量价', opt: true, mono: true, value: tiersText(s.traffic_tiers), validate: 'tiers', placeholder: '数量=每TB价格, …', help: '只用于按流量套餐。「数量=价格」表示一次买够这个 TB 数时每 TB 按这个价格算；可写多档，用逗号隔开；留空 = 不打折。' })}
      </div>
    </section>
    ${usdtSettings(s)}
    <section class="panel" aria-labelledby="seo-h">
      <div class="panel-head"><div class="panel-head-text"><h2 class="panel-title" id="seo-h">搜索引擎站点验证</h2><p class="panel-desc">在 Google Search Console、Bing 网站管理员工具、百度搜索资源平台添加网站时，选「HTML 标签」验证方式，把 content 里的那串字符填到这里（整段标签粘贴进来也行）。保存后首页就会带上验证标签，然后在各平台点验证，并提交站点地图 https://${location.host}/sitemap.xml。</p></div></div>
      <div class="panel-body settings-grid">
        ${field({ id: 'st-g', name: 'seo_google', label: 'Google', mono: true, opt: true, value: s.seo_google, placeholder: 'google-site-verification 的 content' })}
        ${field({ id: 'st-b', name: 'seo_bing', label: 'Bing', mono: true, opt: true, value: s.seo_bing, placeholder: 'msvalidate.01 的 content' })}
        ${field({ id: 'st-bd', name: 'seo_baidu', label: '百度', mono: true, opt: true, value: s.seo_baidu, placeholder: 'baidu-site-verification 的 content' })}
      </div>
    </section>
    <div class="form-actions">${submitBtn('保存设置', null)}</div>
  </form>${tgSettings(s)}${probeSettings()}</div>`);
}

/* ---------- 19. 点击动作 ---------- */
const ACTIONS = {
  skip: () => { const m = mainEl(); if (m) m.focus(); },
  retry: () => render(state.route),
  'modal-close': (el) => closeModal(el.closest('dialog')),
  'drawer-open': () => openDrawer(),
  'drawer-close': () => closeDrawer(),
  submit: (el) => {
    const form = el.dataset.formId ? document.getElementById(el.dataset.formId) : el.closest('form');
    triggerSubmit(form, el);
  },
  copy: (el) => copyText(el.dataset.copy || '', el, el.dataset.copyLabel),
  'tg-login': (el) => tgOpen('login', el),
  'tg-bind': (el) => tgOpen('bind', el),
  'tg-restart': () => tgRequest(),
  'tg-unbind': (el) => {
    const name = (state.me && state.me.tg && state.me.tg.name) || 'Telegram 账号';
    confirmDialog({
      title: '解绑 Telegram', confirmText: '解绑', danger: true, focusAfter: () => $('[data-action="tg-bind"]') || $('#main .page-title'),
      message: html`解绑后不能再用 <strong>${name}</strong> 登录这个账号，用密码照常可以。以后可以随时重新绑定。`,
      onConfirm: async () => {
        await api('DELETE', '/api/tg/bind');
        toast('已解绑 Telegram');
        setTimeout(() => render('/account'), 0);
      },
    });
  },
  'tg-clear': () => {
    confirmDialog({
      title: '停用 Telegram 登录', confirmText: '停用', danger: true, focusAfter: () => $('#st-tg'),
      message: '停用后，用户不能再用 Telegram 登录和绑定（用密码照常可以）。用户已有的绑定会保留，重新设置机器人后就能接着用。',
      onConfirm: async () => {
        await api('PUT', '/api/admin/tg', { clear: true });
        state.adminSettings = await api('GET', '/api/admin/settings');
        setTimeout(() => { drawSettings(); toast('已停用 Telegram 登录'); }, 0);
      },
    });
  },
  'probe-pw-edit': () => { state.probePwEdit = true; drawProbe('#pb-pw'); },
  'probe-pw-cancel': () => { state.probePwEdit = false; drawProbe('[data-action="probe-pw-edit"]'); },
  'probe-pw-save': async (el) => {
    const inp = $('#pb-pw'), err = $('#pb-pw-err');
    if (!inp) return;
    const v = inp.value;
    const bad = (msg) => { err.textContent = msg; err.hidden = false; inp.setAttribute('aria-invalid', 'true'); inp.focus(); };
    if (v.length < 8) { bad('密码至少 8 位，请再加几位。'); return; }
    if (v.length > 72) { bad('密码最长 72 位。'); return; }
    const first = !(state.adminProbe || {}).pass_set;
    const btn = el && el.tagName === 'BUTTON' ? el : $('[data-action="probe-pw-save"]');
    try {
      await withBusy(btn, '保存中…', async () => {
        state.adminProbe = await api('PUT', '/api/admin/probe', first ? { password: v, enabled: true } : { password: v });
      });
      state.probePwEdit = false;
      drawProbe('[data-action="probe-pw-edit"]');
      toast(first ? '访问密码已设置，探针已开启' : '密码已更新，旧设备需要重新输入');
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      bad(e.message || '没有保存，请稍后再试。');
    }
  },
  'probe-revoke': () => {
    confirmDialog({
      title: '让所有人重新输入密码？', confirmText: '让所有人重新输入', danger: true, focusAfter: () => $('[data-action="probe-revoke"]'),
      message: '所有记住了密码的设备会立刻回到密码页，包括你自己的。访问密码不变，再输一次就能进。',
      onConfirm: async () => {
        await api('POST', '/api/admin/probe/revoke');
        setTimeout(() => toast('已让所有设备重新输入密码'), 0);
      },
    });
  },
  'copy-field': (el) => {
    const inp = document.getElementById(el.dataset.target);
    if (!inp || !inp.value) { toast('没有可复制的内容', 'info'); return; }
    const label = el.dataset.copyLabel;
    copyText(inp.value, el.classList.contains('icon-btn') || label ? el : null, label);
  },
  'toggle-pw': (el) => {
    const inp = el.closest('.input-affix').querySelector('input');
    const show = inp.type === 'password';
    inp.type = show ? 'text' : 'password';
    el.setAttribute('aria-pressed', show ? 'true' : 'false');
    el.setAttribute('aria-label', show ? '隐藏密码' : '显示密码');
    setHTML(el, icon(show ? 'eyeOff' : 'eye'));
  },
  logout: async (el) => {
    try { await withBusy(el, '退出中…', () => api('POST', '/api/logout')); } catch (_) { /* 服务器失败也清掉本地状态 */ }
    state.me = null;
    closeDrawer(true);
    go('/login');
    toast('已退出登录', 'info');
  },

  /* 规则 */
  'rule-add': () => openRuleModal(null),
  'rules-import': () => openImportModal(),
  'rules-export': (el) => {
    const how = el.dataset.scope;
    const fromMenu = !!state.rulesMenu;
    const trigger = fromMenu ? state.rulesMenu.trigger : el;
    closeRulesMenu(fromMenu);
    if (how === 'list') exportRules(trigger, (state.rulesList || []).map((r) => r.port));
    else if (how === 'sel') exportRules(trigger, selectedRules().map((r) => r.port));
    else exportRules(trigger);
  },
  'rules-copy-entries': (el) => {
    const m = state.rulesMenu;
    closeRulesMenu(!!m);
    copySelectedEntries(m ? null : el);
  },
  'rule-edit': (el) => { const r = findRule(el.dataset.id); if (r) openRuleModal(r); },
  'rule-dup': (el) => { const r = findRule(el.dataset.id); if (r) openRuleModal(null, r); },
  'rule-test': (el) => openRuleTest([el.dataset.id], el),
  'rules-batch-test': (el) => openRuleTest(selectedRules().map((r) => String(r.id)), el),
  'rule-test-again': (el) => {
    const ids = (el.dataset.ids || '').split(',').filter(Boolean);
    closeModal(el.closest('dialog'), { noFocus: true });
    openRuleTest(ids, rulesMobile() ? $('[data-focus-key="rules-test-m"]') : ($('#rules-test-btn') || $('#add-rule-btn')));
  },
  'entry-mode': (el) => {
    state.entryMode = el.dataset.mode === 'ip' ? 'ip' : 'domain';
    try { localStorage.setItem(ENTRY_MODE_KEY, state.entryMode); } catch (_) {}
    renderRules();
    focusKey(`entry-mode-${state.entryMode}`);
  },
  'entry-add': async (el) => {
    const kind = el.dataset.kind === 'v4' ? 'v4' : 'v6';
    const label = kind === 'v4' ? '仅 IPv4' : '仅 IPv6';
    const region = el.dataset.region || '';
    try {
      await withBusy(el, '添加中…', async () => {
        await api('POST', '/api/entry-names', { kind, region });
        state.entries = (await api('GET', '/api/entries')) || [];
      });
      renderRules();
      const e = state.entries.find((x) => x.region === region) || state.entries[0];
      const name = e && e[kind];
      toast(name ? `已添加${label} 域名 ${name}` : `已添加${label} 域名`);
      focusKey('entry-help');
    } catch (e) { handleActionError(e); }
  },
  'entry-help': (el) => {
    state.entryHelp = !state.entryHelp;
    const p = document.getElementById('entry-help');
    if (p) p.hidden = !state.entryHelp;
    el.setAttribute('aria-expanded', state.entryHelp ? 'true' : 'false');
  },
  'rules-refresh': async (el) => {
    let ok = false;
    await withBusy(el, '刷新中…', async () => { ok = await refreshRules(); });
    if (ok) { toast('已刷新'); focusKey('rules-refresh'); }
  },
  'rules-sort': (el) => {
    const k = el.dataset.key, s = state.rulesSort;
    if (s.key === k) s.dir = s.dir === 'asc' ? 'desc' : 'asc';
    else { s.key = k; s.dir = k === 'bytes' ? 'desc' : 'asc'; }
    saveRulesView();
    drawRulesBody();
    focusKey(`sort-${k}`);
  },
  'rules-menu': (el) => {
    const m = state.rulesMenu;
    if (m && m.trigger === el) { closeRulesMenu(true); return; }
    openRulesMenu(el.dataset.menu, el);
  },
  'rules-status': (el) => {
    closeRulesMenu(false);
    state.rulesFilter = RULE_FILTERS.some(([k]) => k === el.dataset.filter) ? el.dataset.filter : 'all';
    saveRulesView();
    drawRulesBody();
  },
  'rules-region': (el) => {
    const c = el.dataset.region;
    const on = state.rulesRegions.includes(c);
    state.rulesRegions = on ? state.rulesRegions.filter((x) => x !== c) : [...state.rulesRegions, c];
    saveRulesView();
    drawRulesBody();
  },
  'rules-filter-clear': (el) => {
    const k = el.dataset.k;
    if (k === 'status') state.rulesFilter = 'all';
    else if (k === 'region') state.rulesRegions = [];
    else if (k === 'port') { state.rulesPortFrom = ''; state.rulesPortTo = ''; setRulesInputs(); }
    saveRulesView();
    drawRulesBody();
    const next = $('#rules-filter [data-action="rules-filter-clear"]') || document.getElementById('rf-q-d');
    if (next) next.focus();
  },
  'rules-filter-open': () => openRulesFilterSheet(),
  'rules-clear-all': () => {
    state.rulesFilter = 'all';
    state.rulesRegions = [];
    state.rulesPortFrom = ''; state.rulesPortTo = '';
    state.rulesQuery = '';
    setRulesInputs();
    saveRulesView();
    drawRulesBody();
    const inp = document.getElementById(topDialog() ? 'rf-q-m' : 'rf-q-d');
    if (inp && inp.offsetParent) inp.focus(); else focusKey('rules-filter-m');
  },
  'rules-clear-sel': () => { state.rulesSel.clear(); syncRulesSelection(); focusSelectAll(); },
  'rules-batch': async (el) => {
    const op = el.dataset.op === 'enable' ? 'enable' : 'disable';
    const btn = (state.rulesMenu && state.rulesMenu.trigger) || document.getElementById('rules-batch-btn');
    const key = (btn && btn.dataset.focusKey) || 'rules-batch';
    closeRulesMenu(false);
    try {
      await withBusy(btn, op === 'enable' ? '启用中…' : '暂停中…', () => rulesBatch(op));
      focusKey(key, '#add-rule-btn');
    } catch (e) { handleActionError(e); }
  },
  'rules-batch-edit': (el) => {
    const k = el.dataset.field;
    closeRulesMenu(false);
    openBatchEditModal(k);
  },
  'rules-stats': (el) => openTrafficStats(el),
  'rules-stats-clear-all': (el) => {
    const rs = state.rules || [];
    if (!rs.length) return;
    closeModal(el.closest('dialog'), { noFocus: true });
    confirmClearStats(rs);
  },
  'rules-batch-clear-stats': () => {
    closeRulesMenu(false);
    const rs = selectedRules();
    if (rs.length) confirmClearStats(rs);
  },
  'rules-batch-delete': () => {
    const rs = selectedRules();
    if (!rs.length) return;
    const names = rs.slice(0, 5).map((r) => (r.remark ? `${r.remark}（${r.port}）` : `端口 ${r.port}`)).join('、');
    confirmDialog({
      title: `删除选中的 ${rs.length} 条规则？`,
      message: html`将删除 <strong>${names}</strong>${rs.length > 5 ? ` 等 ${rs.length} 条规则` : ''}。删除后这些端口会在 1 分钟内停止转发，并释放给其他用户。此操作无法撤销。`,
      confirmText: `删除 ${rs.length} 条`, danger: true,
      onConfirm: () => rulesBatch('delete'),
      focusAfter: () => $('#add-rule-btn') || $('#main .page-title'),
    });
  },
  'rule-toggle': async (el) => {
    const r = findRule(el.dataset.id);
    if (!r) return;
    try {
      await withBusy(el, r.enabled ? '暂停中…' : '启用中…', () => api('PUT', `/api/rules/${r.id}`, ruleBody(r, { enabled: !r.enabled })));
      toast(r.enabled ? `端口 ${r.port} 已暂停，1 分钟内生效` : `端口 ${r.port} 已启用，1 分钟内生效`);
      await refreshRules();
      focusKey(`toggle-${r.id}`, '#add-rule-btn');
    } catch (e) { handleActionError(e); }
  },
  'rule-delete': (el) => {
    const r = findRule(el.dataset.id);
    if (!r) return;
    const dual = state.entries[0] && state.entries[0].dual;
    confirmDialog({
      title: `删除端口 ${r.port} 的规则？`,
      message: html`删除后${dual ? html` <strong class="mono">${dual}:${r.port}</strong>` : '这条规则'}会在 1 分钟内停止转发，端口会释放给其他用户。此操作无法撤销。`,
      confirmText: '删除规则', danger: true,
      onConfirm: async () => { await api('DELETE', `/api/rules/${r.id}`); await refreshRules(); toast(`端口 ${r.port} 的规则已删除`); },
      focusAfter: () => $('#add-rule-btn') || $('#main .page-title'),
    });
  },
  'random-port': (el) => {
    const form = el.closest('form');
    const inp = form && form.elements.namedItem('port');
    if (!inp) return;
    const used = new Set(state.rules.map((r) => r.port));
    let p = 0;
    const [lo, hi] = portRange();
    for (let i = 0; i < 100; i++) { p = lo + Math.floor(Math.random() * (hi - lo + 1)); if (!used.has(p)) break; }
    inp.value = p;
    inp.dataset.dirty = '1';
    validateInput(inp);
    inp.focus();
  },

  /* 流量重置 / 购买 / 支付 */
  'reset-open': (el) => openResetModal(el),
  'reset-pay': async (el) => {
    const dlg = el.closest('dialog');
    const checked = $('input[name="reset-paytype"]:checked', dlg);
    if (!checked) { showFormError(dlg, '请选择支付方式'); return; }
    try {
      const order = await withBusy(el, '正在创建订单…', () => api('POST', '/api/orders/reset', { pay_type: checked.value }));
      const trigger = dlg._trigger;
      closeModal(dlg, { noFocus: true });
      openPayModal(order, { kind: 'reset', label: '流量重置', returnFocus: () => (trigger && trigger.isConnected ? trigger : $('[data-focus-key="reset"]')) });
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(dlg, e.message);
    }
  },
  'quote-retry': () => requestQuote(),
  'buy-traffic': () => { state.buy.planId = 'metered'; go('/buy'); },
  'buy-pay': async (el) => {
    const b = state.buy, plan = planById(b.planId);
    if (!state.quote || !b.payType || !plan) return;
    if (plan.metered) {
      const tb = state.quote.tb;
      try {
        const order = await withBusy(el, '正在创建订单…', () => api('POST', '/api/orders/traffic', { gb: Math.round(tb * 1024), pay_type: b.payType }));
        openPayModal(order, { kind: 'traffic', tb, label: `流量 ${tb} TB`, returnFocus: () => $('#buy-pay-btn') });
      } catch (e) { handleActionError(e); }
      return;
    }
    try {
      const order = await withBusy(el, '正在创建订单…', () => api('POST', '/api/orders', { plan_id: b.planId, months: b.months, pay_type: b.payType }));
      openPayModal(order, { kind: 'plan', label: `${plan.name} · ${b.months} 个月`, returnFocus: () => $('#buy-pay-btn') });
    } catch (e) { handleActionError(e); }
  },
  'pay-refresh': () => { if (state.pay) reloadQR(state.pay, state.pay.payType, '.pay-qr img'); },
  'usdt-claim': async (el) => {
    const s = state.pay;
    if (!s || s.paid) return;
    const inp = $('[data-usdt-hash]', s.dlg);
    const v = inp ? inp.value.trim() : '';
    if (!v) { toast('请先粘贴交易哈希', 'info'); if (inp) inp.focus(); return; }
    try {
      const o = await withBusy(el, '核对中…', () => api('POST', `/api/orders/${encodeURIComponent(s.id)}/usdt-claim`, { tx_hash: v }));
      if (s.closed) return;
      if (o && o.status === 'paid') await payDone(s);
      else toast('还没有核对到这笔付款，请稍后再试', 'info');
    } catch (e) { handleActionError(e); }
  },
  'pay-go-rules': (el) => { closeModal(el.closest('dialog'), { noFocus: true }); go('/rules'); },
  'order-pay': async (el) => {
    const o = state.orders.find((x) => String(x.id) === String(el.dataset.id));
    if (!o) return;
    try {
      const res = await withBusy(el, '加载中…', async () => { await ensurePayTypes(); return api('POST', `/api/orders/${o.id}/qrcode`, { pay_type: o.pay_type }); });
      openPayModal({ ...res, order_id: res.order_id || o.id }, { kind: o.kind, tb: trimNum(o.gb / 1024, 2), label: orderContent(o), returnFocus: () => $(`[data-focus-key="pay-${o.id}"]`) });
    } catch (e) { handleActionError(e); }
  },

  /* 监控 */
  'chart-server': (el) => { state.monitorServer = el.dataset.name; drawChartTabs(); drawChart(); const b = $(`#chart-tabs [data-name="${CSS.escape(state.monitorServer)}"]`); if (b) b.focus(); },

  /* 管理 */
  'admin-servers-refresh': async (el) => {
    try {
      await withBusy(el, '刷新中…', async () => {
        state.adminServers = (await api('GET', '/api/admin/servers')) || [];
      });
      drawServerRows();
      toast('已刷新');
    } catch (e) { handleActionError(e); }
  },
  'server-region': (el) => {
    const sv = state.adminServers.find((x) => x.id === el.dataset.id);
    if (!sv) return;
    const auto = sv.config_region ? `按服务器配置（${regionLabel(sv.config_region)}）` : '默认地区（服务器配置里没写地区）';
    const all = (state.regions && state.regions.all) || [];
    openModal({
      title: `服务器 ${sv.name} 的地区`,
      returnFocus: () => $(`[data-focus-key="region-${sv.id}"]`),
      body: html`<form class="form" id="srv-region-form" data-form="serverRegion" data-id="${sv.id}" novalidate>
        ${formErrorBox()}
        <div class="field"><label class="label" for="sr-region">地区</label>
          <span class="select-wrap"><select class="select" id="sr-region" name="region">
            <option value=""${sv.region_set ? '' : raw(' selected')}>${auto}</option>
            ${all.map((x) => html`<option value="${x.code}"${sv.region_set && x.code === sv.region ? raw(' selected') : ''}>${x.name}</option>`)}
          </select>${icon('chevronDown')}</span>
          <p class="help">这台服务器只转发开在这个地区的规则，并且只加进这个地区的入口域名。改完 1 分钟内生效。</p></div>
      </form>`,
      foot: html`<button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn('保存', 'srv-region-form')}`,
    });
  },
  'server-move': (el) => {
    const sv = state.adminServers.find((x) => x.id === el.dataset.id);
    if (!sv || !sv.move) return;
    const now = el.dataset.move === 'now';
    confirmDialog({
      title: now ? `现在把 ${sv.name} 切到「${sv.move_to_name}」？` : `取消 ${sv.name} 的迁移？`,
      message: now
        ? `它马上改为转发「${sv.move_to_name}」的规则并加进「${sv.move_to_name}」的入口域名。还按旧 DNS 缓存或 IP 连过来的「${sv.group_name}」用户，会连到「${sv.move_to_name}」同端口的规则上。`
        : `它留在「${sv.group_name}」，1 分钟内重新加回「${sv.group_name}」的入口域名。`,
      confirmText: now ? '立即切换' : '取消迁移',
      danger: now,
      focusAfter: () => $(`[data-focus-key="group-${sv.id}"]`) || $(`[data-focus-key="move-now-${sv.id}"]`),
      onConfirm: async () => {
        await api('POST', `/api/admin/servers/${encodeURIComponent(sv.id)}/move`, { action: now ? 'now' : 'cancel' });
        state.adminServers = (await api('GET', '/api/admin/servers')) || [];
        drawServerRows();
        toast(now ? `${sv.name} 已切到「${sv.move_to_name}」` : `已取消，${sv.name} 留在「${sv.group_name}」`);
      },
    });
  },
  'server-group': (el) => {
    const sv = state.adminServers.find((x) => x.id === el.dataset.id);
    if (!sv) return;
    openModal({
      title: `服务器 ${sv.name} 的分组`,
      returnFocus: () => $(`[data-focus-key="group-${sv.id}"]`),
      body: html`<form class="form" id="srv-group-form" data-form="serverGroup" data-id="${sv.id}" novalidate>
        ${formErrorBox()}
        <div class="field"><label class="label" for="sg-group">分组</label>${groupSelect({ id: 'sg-group', name: 'group', value: sv.group || 1 })}
          <p class="help">这台服务器只转发这个组用户的规则，只加进这个组的入口域名，也只有这个组的用户在监控页看得到。一台服务器只能属于一个组。</p>
          <p class="help">换组分两步：先马上从原组的入口域名撤下（继续转发原组的规则，让 DNS 缓存过期），45 分钟后再切到新组的规则和入口域名。期间可以立即切换或取消。</p></div>
      </form>`,
      foot: html`<button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn('保存', 'srv-group-form')}`,
    });
  },
  'server-add': () => {
    /* 面板的端口设置不是默认值时，安装命令带上它们（agent 要和面板一致） */
    const me = state.me || {};
    const ports = [['--port-min', me.port_min, 10001], ['--port-max', me.port_max, 55000], ['--health-port', me.health_port, 9999]]
      .filter(([, v, def]) => Number(v) && Number(v) !== def).map(([k, v]) => ` ${k} ${Number(v)}`).join('');
    const install = agentCmd(`--panel ${location.origin} --token <AGENT_TOKEN> --name hk-1 --region hk${ports}`);
    const upgrade = agentCmd('--upgrade');
    const codes = ((state.regions && state.regions.all) || []).map((x) => `${x.code}（${x.name}）`).join('、');
    openModal({
      title: '添加服务器',
      returnFocus: () => $('[data-focus-key="server-add"]'),
      body: html`<div class="stack-md">
        <p>在新服务器上用 root 运行下面的命令（Debian / Ubuntu、RHEL 系，需要 systemd）。它会安装 gost 和 agent，写好配置和 systemd 服务，约 10 秒后服务器就会出现在列表里。</p>
        <div class="field"><label class="label" for="srv-add-cmd">安装命令</label>
          <textarea class="input mono textarea" id="srv-add-cmd" rows="4" readonly spellcheck="false" aria-describedby="srv-add-help">${install}</textarea>
          <div id="srv-add-help" class="help"><ul class="help-list">
            <li>把 <code>&lt;AGENT_TOKEN&gt;</code> 换成面板配置文件里的 <code>agent_token</code>（页面上不显示它）。</li>
            <li><code>--name</code> 服务器名称，不填用主机名；<code>--region</code> 地区代码：${codes}，不填则在这里手动指定，或用默认地区。</li>
            <li>可选：<code>--capacity</code> 带宽上限（Mbps，负载过高时暂停解析到它，不填不暂停）；<code>--public-ip4</code> / <code>--public-ip6</code> 固定公网地址（默认自动查询，没有 IPv6 填 <code>none</code>）。</li>
            ${ports ? html`<li>面板改过规则端口范围或健康检查端口，命令里已经带上 <code>--port-min</code> / <code>--port-max</code> / <code>--health-port</code>，agent 要和面板一致。</li>` : ''}
            <li>面板只提供和它自己相同架构的程序；服务器架构不同时，用 <code>--binary-url</code> 指定程序的下载地址或本机文件。</li>
            <li>脚本最后会列出要在云服务商防火墙里放行的端口：转发端口（TCP + UDP）和健康检查端口。</li>
          </ul></div></div>
        <div class="field"><label class="label" for="srv-add-up">升级（面板升级后在每台服务器上运行，配置不变）</label>
          <textarea class="input mono textarea" id="srv-add-up" rows="2" readonly spellcheck="false">${upgrade}</textarea></div>
      </div>`,
      foot: html`<button type="button" class="btn" data-action="modal-close">关闭</button><button type="button" class="btn btn-primary" data-action="copy" data-copy="${install}" data-copy-label="安装命令">${icon('copy')}复制安装命令</button>`,
    });
  },
  'server-remove': (el) => {
    const sv = state.adminServers.find((x) => x.id === el.dataset.id);
    if (!sv) return;
    /* 入口域名按分组 + 地区划分：同组同地区要有别的在线、开着解析且 IPv4 没被墙的服务器（和解析开关的判断一致） */
    const peers = state.adminServers.filter((x) => x.id !== sv.id && x.online && !x.removed && !x.dns_off && !x.move && !v4Blocked(x)
      && String(x.group) === String(sv.group) && x.region === sv.region);
    const warn = [];
    if (sv.online && !peers.length) warn.push(html`<li><strong>「${sv.group_name || '默认组'}」在${sv.region_name || sv.region}没有别的在线、开着解析且 IPv4 没被墙的服务器</strong>：它的入口域名会没有可用的解析，这个组在这个地区的规则都会断。</li>`);
    confirmDialog({
      title: `移除服务器 ${sv.name}？`,
      message: html`<div class="stack-md">
        <p>点了之后：</p>
        <ul class="list-dots">
          <li>马上删除 <span class="mono">${sv.ipv4 || ''}</span>${sv.ipv6 ? html` / <span class="mono">${sv.ipv6}</span>` : ''} 的入口解析，它的分组、地区和解析开关设置一并清除。</li>
          <li>面板拒收它的上报（这段时间的流量不计入用户统计）。它用现有规则再转发 10 分钟，让还缓存着旧地址的用户不断线，之后清空所有转发，在服务器上待机。</li>
          <li>服务器上的程序不会被卸载；这台机器不再使用时，登录服务器用 root 运行 <span class="mono">${agentCmd('--uninstall')}</span> 卸载。</li>
          <li>它会留在列表里，标为「已移除」。点「允许重新接入」后，它一般在 10 分钟内重新连上面板，按新服务器处理。</li>
        </ul>
        ${warn.length ? html`<div class="alert alert-warn">${icon('alert')}<div class="alert-body"><ul class="list-dots">${warn}</ul></div></div>` : ''}
      </div>`,
      confirmText: '移除服务器', danger: true,
      onConfirm: async () => {
        await api('POST', `/api/admin/servers/${encodeURIComponent(sv.id)}/remove`);
        state.adminServers = (await api('GET', '/api/admin/servers')) || [];
        drawServerRows();
        toast(`${sv.name} 已移除，10 分钟后停止转发`);
      },
      focusAfter: () => $('#srv-h'),
    });
  },
  'server-allow': (el) => {
    const sv = state.adminServers.find((x) => x.id === el.dataset.id);
    if (!sv) return;
    confirmDialog({
      title: `允许 ${sv.name} 重新接入？`,
      message: html`它一般在 10 分钟内重新连上面板，按新服务器处理：进默认组，地区按它的配置，入口解析打开。之后可以再修改分组和地区。`,
      confirmText: '允许重新接入',
      onConfirm: async () => {
        await api('POST', `/api/admin/servers/${encodeURIComponent(sv.id)}/allow`);
        state.adminServers = (await api('GET', '/api/admin/servers')) || [];
        drawServerRows();
        toast(`已允许 ${sv.name} 重新接入，它一般在 10 分钟内上线`);
      },
      focusAfter: () => $('#srv-h'),
    });
  },
  'domain-delete': (el) => {
    const d = state.adminDomains.find((x) => String(x.id) === String(el.dataset.id));
    if (!d) return;
    confirmDialog({
      title: `删除入口域名 ${d.name}？`,
      message: html`删除后，<strong class="mono">${d.name}</strong>、<strong class="mono">${d.v4}</strong>、<strong class="mono">${d.v6}</strong> 这组入口的解析会被删除，指向它们的用户专属域名也会失效。请先确认没有用户在用它们。`,
      confirmText: '删除', danger: true,
      onConfirm: async () => {
        await api('DELETE', `/api/admin/domains/${d.id}`);
        state.adminDomains = (await api('GET', '/api/admin/domains')) || [];
        drawDomains();
        toast(`已删除 ${d.name}`);
      },
      focusAfter: () => $('#dom-name'),
    });
  },
  'plan-add': () => openPlanModal(null),
  'plan-edit': (el) => { const p = state.adminPlans.find((x) => String(x.id) === String(el.dataset.id)); if (p) openPlanModal(p); },
  'user-add': () => openUserAdd(),
  'user-edit': (el) => { const u = state.adminUsers.find((x) => String(x.id) === String(el.dataset.id)); if (u) openUserModal(u); },
  'users-retry': () => loadUsers(),
  'users-clear': () => { state.usersQuery = ''; state.usersGroup = ''; const q = $('#us-q'); if (q) { q.value = ''; q.focus(); } const g = $('#us-group'); if (g) g.value = ''; loadUsers(); },
  'users-move': () => openMoveUsers(),
  'users-clear-sel': () => { state.usersSel.clear(); syncUsersSelection(); const q = $('#us-q'); if (q) q.focus(); },
  'group-users': (el, ev) => { if (ev) ev.preventDefault(); state.usersGroup = String(el.dataset.id); state.usersQuery = ''; go('/admin/users'); },
  'group-rename': (el) => {
    const g = (state.adminGroups || []).find((x) => String(x.id) === String(el.dataset.id));
    if (!g) return;
    openModal({
      title: `给「${g.name}」改名`,
      returnFocus: () => $(`[data-focus-key="grp-ren-${g.id}"]`),
      body: html`<form class="form" id="group-rename-form" data-form="groupRename" data-id="${g.id}" novalidate>
        ${formErrorBox()}
        ${field({ id: 'gr-name', name: 'name', label: '组名', req: true, maxlength: 32, value: g.name })}
      </form>`,
      foot: html`<button type="button" class="btn" data-action="modal-close">取消</button>${submitBtn('保存', 'group-rename-form')}`,
    });
  },
  'group-delete': (el) => {
    const g = (state.adminGroups || []).find((x) => String(x.id) === String(el.dataset.id));
    if (!g) return;
    const left = [g.users ? `${g.users} 个用户` : '', g.servers ? `${g.servers} 台服务器` : '', g.domains ? `${g.domains} 个入口域名` : ''].filter(Boolean);
    if (left.length) { toast(`「${g.name}」里还有${left.join('、')}，先把它们移到其他组才能删除`, 'error'); return; }
    confirmDialog({
      title: `删除分组「${g.name}」？`,
      message: '这个组已经没有用户、服务器和入口域名了。删除后不能恢复。',
      confirmText: '删除', danger: true,
      onConfirm: async () => {
        await api('DELETE', `/api/admin/groups/${g.id}`);
        await loadGroups();
        drawGroups();
        toast(`已删除「${g.name}」`);
      },
      focusAfter: () => $('#grp-name'),
    });
  },
  'gen-password': (el) => {
    const inp = el.closest('.input-group').querySelector('input');
    inp.value = genPassword(12);
    inp.dataset.dirty = '1';
    validateInput(inp);
    inp.focus();
    inp.select();
  },
  'ao-paid': (el) => {
    const o = (state.adminOrders || []).find((x) => String(x.id) === el.dataset.id);
    if (!o) return;
    confirmDialog({
      title: '标记为已支付', confirmText: '标记已支付',
      focusAfter: () => $(`[data-focus-key="ao-paid-${o.id}"]`) || $(`[data-focus-key="ao-${state.adminOrdersFilter || 'all'}"]`),
      message: html`确认已经收到 <strong>${o.email}</strong> 的 <strong class="num">${fmtYuan(o.amount_fen)}</strong>（${orderContent(o)}，订单 <span class="num">#${o.id}</span>）？<br><br>标记后马上按已支付处理，给这个用户开通或续费，不能撤销。${o.status === 'cancelled' ? html`<br><br>这个订单已经超时取消，标记后照样生效。` : ''}`,
      onConfirm: async () => {
        const res = await api('POST', `/api/admin/orders/${encodeURIComponent(o.id)}/paid`);
        state.adminOrders = state.adminOrders.map((x) => (x.id === o.id ? { ...x, ...res, email: x.email } : x));
        setTimeout(() => { drawAdminOrders(); toast(`订单 #${o.id} 已标记为已支付`); }, 0);
      },
    });
  },
  'ao-filter': (el) => { state.adminOrdersFilter = el.dataset.filter; drawAdminOrders(); focusKey(`ao-${state.adminOrdersFilter}`); },
};

/* ---------- 20. 选项变化 ---------- */
const CHANGES = {
  'batch-pick': (el) => {
    const sec = document.getElementById(`be-sec-${el.value}`);
    if (sec) sec.hidden = !el.checked;
    el.closest('.batch-sec').classList.toggle('is-on', el.checked);
  },
  'rule-select': (el) => {
    if (el.checked) state.rulesSel.add(el.dataset.id); else state.rulesSel.delete(el.dataset.id);
    syncRulesSelection();
  },
  'rule-select-all': (el) => {
    if (el.checked) (state.rulesList || []).forEach((r) => state.rulesSel.add(String(r.id)));
    else state.rulesSel.clear();
    syncRulesSelection();
  },
  'rules-sort-select': (el) => {
    const [key, dir] = String(el.value).split(':');
    state.rulesSort = { key: key || 'port', dir: dir === 'desc' ? 'desc' : 'asc' };
    saveRulesView();
    drawRulesBody();
  },
  'domain-group': async (el) => {
    const id = el.id.replace('dom-g-', '');
    const d = state.adminDomains.find((x) => String(x.id) === id);
    try {
      await api('PUT', `/api/admin/domains/${id}`, { group: Number(el.value) });
      if (d) d.grp = Number(el.value);
      toast(`${d ? d.name : '入口'} 已归入「${groupLabel(el.value)}」，DNS 1 分钟内跟着调整`);
    } catch (e) {
      if (d) el.value = d.grp;
      handleActionError(e);
    }
  },
  'probe-on': async (el) => {
    const on = el.checked;
    el.disabled = true;
    try { await probeSave({ enabled: on }, on ? '已保存：探针已开启' : '已保存：探针已关闭', '#pb-on'); }
    catch (e) { el.checked = !on; el.disabled = false; handleActionError(e); }
  },
  'probe-ip': async (el) => {
    const on = el.checked;
    el.disabled = true;
    try { await probeSave({ show_ip: on }, on ? '已保存：探针里显示完整 IP 和入口域名' : '已保存：探针里的 IP 已打码，入口域名不显示', '#pb-ip'); }
    catch (e) { el.checked = !on; el.disabled = false; handleActionError(e); }
  },
  'probe-group': async (el) => {
    const boxes = Array.from(document.querySelectorAll('#probe-panel [data-change="probe-group"]'));
    const hide = boxes.filter((b) => !b.checked).map((b) => Number(b.value));
    const g = ((state.adminProbe || {}).groups || []).find((x) => String(x.id) === el.value);
    boxes.forEach((b) => { b.disabled = true; });
    try { await probeSave({ hide_groups: hide }, `已保存：${g ? g.name : '这个分组'}${el.checked ? ' 会显示在探针里' : ' 不再显示在探针里'}`, `#probe-panel [data-change="probe-group"][value="${el.value}"]`); }
    catch (e) { el.checked = !el.checked; boxes.forEach((b) => { b.disabled = false; }); handleActionError(e); }
  },
  'new-user-group': async (el) => {
    const s = state.adminSettings || {};
    const prev = s.new_user_group;
    el.disabled = true;
    try {
      await api('PUT', '/api/admin/new-user-group', { group: Number(el.value) });
      s.new_user_group = Number(el.value);
      toast(`新用户之后会进入「${groupLabel(el.value)}」`);
    } catch (e) { el.value = String(prev || 1); handleActionError(e); } finally { el.disabled = false; }
  },
  'server-dns': async (el) => {
    const on = el.checked;
    const sv = (state.adminServers || []).find((x) => x.id === el.dataset.id);
    el.disabled = true;
    try {
      await api('PUT', `/api/admin/servers/${encodeURIComponent(el.dataset.id)}/dns`, { on });
      state.adminServers = (await api('GET', '/api/admin/servers')) || [];
      drawServerRows();
      toast(on ? `${sv ? sv.name : '这台服务器'} 已重新加入入口域名解析，1 分钟内生效` : `${sv ? sv.name : '这台服务器'} 已停止解析，照常转发；1 分钟内从入口域名撤下，新连接会去同地区的其他服务器`);
      focusKey(`dns-${el.dataset.id}`);
    } catch (e) { el.checked = !on; el.disabled = false; handleActionError(e); }
  },
  'register-open': async (el) => {
    const open = el.checked;
    el.disabled = true;
    try {
      await api('PUT', '/api/admin/register', { open });
      toast(open ? '已开放注册' : '已关闭注册，注册页现在显示「请联系管理员开通账号」');
    } catch (e) { el.checked = !open; handleActionError(e); } finally { el.disabled = false; }
  },
  'users-sort': (el) => { state.usersSort = el.value === 'bw' ? 'bw' : 'new'; drawUsers(); },
  'users-group': (el) => { state.usersGroup = el.value; state.usersSel.clear(); loadUsers(); },
  'user-select': (el) => {
    if (el.checked) state.usersSel.add(el.dataset.id); else state.usersSel.delete(el.dataset.id);
    syncUsersSelection();
  },
  'user-select-all': (el) => {
    if (el.checked) (state.adminUsers || []).forEach((u) => state.usersSel.add(String(u.id)));
    else state.usersSel.clear();
    syncUsersSelection();
  },
  'domain-region': async (el) => {
    const id = el.id.replace('dom-r-', '');
    const d = state.adminDomains.find((x) => String(x.id) === id);
    try {
      await api('PUT', `/api/admin/domains/${id}`, { region: el.value });
      if (d) d.region = el.value;
      toast(`${d ? d.name : '入口'} 已改为${regionLabel(el.value)}，DNS 1 分钟内跟着调整`);
    } catch (e) {
      if (d) el.value = d.region;
      handleActionError(e);
    }
  },
  'buy-plan': (el) => {
    state.buy.planId = isNaN(Number(el.value)) ? el.value : Number(el.value);
    const box = $('#buy-amount');
    if (box) setHTML(box, buyAmount(planById(state.buy.planId) || {}));
    requestQuote();
  },
  'buy-tb': (el) => {
    state.buy.tb = Number(el.value);
    const inp = $('#buy-tb');
    if (inp) inp.value = String(state.buy.tb);
    requestQuote();
  },
  'buy-months': (el) => { state.buy.months = Number(el.value); requestQuote(); },
  'buy-paytype': (el) => {
    state.buy.payType = el.value;
    const btn = $('#buy-pay-btn');
    if (btn) btn.disabled = !state.quote;
  },
  'uf-plan': (el) => {
    const exp = document.getElementById('uf-exp');
    if (!exp) return;
    if (!el.value) { exp.value = ''; exp.disabled = true; setFieldError(exp, ''); return; }
    exp.disabled = false;
    if (!exp.value) exp.value = hkDateInput(Date.now() + 30 * 86400000);
  },
};

/* ---------- 21. 表单提交 ---------- */
const FORMS = {
  async login(form, btn) {
    if (!validateForm(form)) return;
    try {
      await withBusy(btn, '登录中…', async () => {
        await api('POST', '/api/login', { email: fv(form, 'email'), password: form.elements.namedItem('password').value });
        await afterAuth('已登录');
      });
    } catch (e) { showFormError(form, e.message); }
  },
  async register(form, btn) {
    if (!validateForm(form)) return;
    try {
      await withBusy(btn, '注册中…', async () => {
        await api('POST', '/api/register', { email: fv(form, 'email'), password: form.elements.namedItem('password').value });
        await afterAuth('注册成功。购买套餐后即可添加转发规则');
      });
    } catch (e) { showFormError(form, e.message); }
  },
  async rulesImport(form, btn) {
    const text = form.elements.namedItem('text').value;
    const box = $('#imp-result', form);
    showFormError(form, '');
    if (!text.trim()) { showFormError(form, '请先粘贴要导入的规则'); return; }
    try {
      const res = await withBusy(btn, '导入中…', () => api('POST', '/api/rules/import', { text }));
      const bad = (res.results || []).filter((r) => r.error);
      setHTML(box, html`<div class="alert ${bad.length ? 'alert-warn' : 'alert-info'}">${icon(bad.length ? 'alert' : 'okCircle')}<div class="alert-body"><p><strong>导入了 ${res.created} 条${bad.length ? `，${bad.length} 条没导入` : ''}。</strong>1 分钟内生效。</p>${bad.length ? html`<ul class="help-list">${bad.slice(0, 50).map((r) => html`<li>第 ${r.line} 行：${r.error}</li>`)}</ul>` : ''}</div></div>`);
      if (res.created) {
        // Keep only what failed, so importing again cannot add a rule twice.
        const ta = form.elements.namedItem('text');
        if (!bad.length) ta.value = '';
        else if (!text.trim().startsWith('[')) {
          const failed = new Set(bad.map((r) => r.line));
          ta.value = text.replace(/\r/g, '').split('\n').filter((_, i) => failed.has(i + 1)).join('\n');
        }
        await refreshRules();
      }
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async rulesBatchEdit(form, btn) {
    const picks = $$('input[name="pick"]', form).filter((i) => i.checked).map((i) => i.value);
    if (!picks.length) { showFormError(form, '请至少打开一项要修改的内容'); return; }
    const body = { ids: selectedRules().map((r) => r.id), action: 'update' };
    if (picks.includes('targets')) {
      body.targets = form.elements.namedItem('targets').value;
      if (!body.targets.trim()) { showFormError(form, '请填写目标地址'); return; }
    }
    if (picks.includes('regions')) {
      body.regions = $$('input[name="regions"]', form).filter((i) => i.checked).map((i) => i.value);
      if (!body.regions.length) { showFormError(form, '至少选择一个地区'); return; }
    }
    if (picks.includes('balance')) body.balance = fv(form, 'balance') || 'rand';
    if (picks.includes('pp')) body.proxy_protocol = Number(fv(form, 'proxy_protocol')) || 0;
    if (picks.includes('rate')) {
      body.rate_mbps = Number(fv(form, 'rate_mbps'));
      if (!(body.rate_mbps >= 1 && body.rate_mbps <= MAX_RATE)) { showFormError(form, `限速要在 1–${MAX_RATE} Mbps 之间`); return; }
    }
    try {
      const res = await withBusy(btn, '修改中…', () => api('POST', '/api/rules/batch', body));
      const dlg = form.closest('dialog');
      await refreshRules();
      closeModal(dlg, { focus: () => $('#rules-batch-btn') || $('#add-rule-btn') });
      toast(`已修改 ${(res && res.done) || body.ids.length} 条规则，1 分钟内生效`);
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async rule(form, btn) {
    if (!validateForm(form)) return;
    const id = form.dataset.id;
    const body = {
      port: Number(fv(form, 'port')),
      targets: form.elements.namedItem('targets').value,
      balance: fv(form, 'balance') || 'rand',
      proxy_protocol: Number(fv(form, 'proxy_protocol')) || 0,
      rate_mbps: Number(fv(form, 'rate_mbps')),
      remark: fv(form, 'remark'),
      enabled: form.elements.namedItem('enabled').checked,
    };
    const regionBoxes = $$('input[name="regions"]', form);
    if (regionBoxes.length) {
      body.regions = regionBoxes.filter((i) => i.checked).map((i) => i.value);
      if (!body.regions.length) { showFormError(form, '至少选择一个地区'); regionBoxes[0].focus(); return; }
    }
    try {
      const saved = await withBusy(btn, id ? '保存中…' : '添加中…', () => (id ? api('PUT', `/api/rules/${id}`, body) : api('POST', '/api/rules', body)));
      const dlg = form.closest('dialog');
      await refreshRules();
      const newId = id || (saved && saved.id) || (state.rules.find((r) => r.port === body.port) || {}).id;
      closeModal(dlg, { focus: () => (newId && $(`[data-focus-key="edit-${newId}"]`)) || $('#add-rule-btn') });
      toast(id ? `端口 ${body.port} 已保存，1 分钟内生效` : `端口 ${body.port} 已添加，1 分钟内生效`);
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
      if (/端口/.test(e.message) && !/目标端口/.test(e.message)) setFieldError(form.elements.namedItem('port'), e.message);
    }
  },
  async password(form, btn) {
    if (!validateForm(form)) return;
    try {
      await withBusy(btn, '提交中…', () => api('POST', '/api/password', { old: form.elements.namedItem('old').value, new: form.elements.namedItem('new').value }));
      form.reset();
      $$('[data-validate]', form).forEach((i) => { delete i.dataset.dirty; setFieldError(i, ''); });
      toast('密码已修改，下次登录请使用新密码');
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async 'user-search'(form) {
    state.usersQuery = fv(form, 'q');
    await loadUsers();
  },
  async serverGroup(form, btn) {
    const id = form.dataset.id;
    const group = Number(form.elements.namedItem('group').value);
    try {
      const sv = state.adminServers.find((x) => x.id === id) || {};
      const res = await withBusy(btn, '保存中…', () => api('PUT', `/api/admin/servers/${encodeURIComponent(id)}/group`, { group }));
      const [list] = await Promise.all([api('GET', '/api/admin/servers'), loadGroups()]);
      state.adminServers = list || [];
      closeModal(form.closest('dialog'), { focus: () => $(`[data-focus-key="move-now-${id}"]`) || $(`[data-focus-key="group-${id}"]`) });
      drawServerRows();
      if (res && res.switch_at) toast(`已从「${sv.group_name || '默认组'}」的入口域名撤下，${fmtShortTime(res.switch_at)} 切到「${groupLabel(group)}」`);
      else if (res && res.cancelled) toast('已取消迁移，1 分钟内回到原组的入口域名');
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async group(form, btn) {
    if (!validateForm(form)) return;
    const name = fv(form, 'name');
    try {
      await withBusy(btn, '新建中…', () => api('POST', '/api/admin/groups', { name }));
      await loadGroups();
      drawGroups();
      toast(`已新建「${name}」。接下来把服务器分进这个组，再给它加入口域名`);
      const inp = $('#grp-name'); if (inp) inp.focus();
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async groupRename(form, btn) {
    if (!validateForm(form)) return;
    const id = form.dataset.id, name = fv(form, 'name');
    try {
      await withBusy(btn, '保存中…', () => api('PUT', `/api/admin/groups/${id}`, { name }));
      await loadGroups();
      closeModal(form.closest('dialog'), { focus: () => $(`[data-focus-key="grp-ren-${id}"]`) });
      drawGroups();
      toast(`已改名为「${name}」`);
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async moveUsers(form, btn) {
    const group = Number(form.elements.namedItem('group').value);
    const ids = Array.from(state.usersSel).map(Number);
    if (!group) { showFormError(form, '没有可以调入的分组：先给分组分进服务器、加上入口域名'); return; }
    try {
      const res = await withBusy(btn, '调整中…', () => api('POST', '/api/admin/users/group', { ids, group }));
      state.usersSel.clear();
      await Promise.all([loadGroups(), loadUsers()]);
      const name = groupLabel(group);
      const conflicts = (res && res.conflicts) || [];
      if (conflicts.length) {
        closeModal(form.closest('dialog'), { noFocus: true });
        openModal({
          title: `已调到「${name}」，${conflicts.length} 条规则端口冲突`,
          returnFocus: () => $('#us-q'),
          body: html`<div class="stack-md">
            <p>已调整 ${res.moved} 个用户、${res.rules} 条规则。下面这些规则的端口在「${name}」里已经有人用了，暂停中，用户换一个端口就能恢复，端口空出来后也会自动恢复：</p>
            <div class="table-wrap"><table class="table"><thead><tr><th scope="col">用户</th><th scope="col" class="t-right">端口</th></tr></thead>
              <tbody>${conflicts.map((c) => html`<tr><td class="t-head" data-label="用户"><span class="cell-trunc" title="${c.email}">${c.email}</span></td><td class="t-right num" data-label="端口">${c.port}</td></tr>`)}</tbody></table></div>
          </div>`,
          foot: html`<button type="button" class="btn btn-primary" data-action="modal-close">知道了</button>`,
        });
      } else {
        closeModal(form.closest('dialog'), { focus: () => $('#us-q') });
        toast(res && res.moved ? `已把 ${res.moved} 个用户调到「${name}」，${res.rules} 条规则跟着迁移，旧入口 2 小时后停用` : `这些用户已经在「${name}」了`);
      }
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async serverRegion(form, btn) {
    const id = form.dataset.id;
    const region = form.elements.namedItem('region').value;
    try {
      await withBusy(btn, '保存中…', () => api('PUT', `/api/admin/servers/${encodeURIComponent(id)}/region`, { region }));
      state.adminServers = (await api('GET', '/api/admin/servers')) || [];
      closeModal(form.closest('dialog'), { focus: () => $(`[data-focus-key="region-${id}"]`) });
      drawServerRows();
      const sv = state.adminServers.find((x) => x.id === id);
      toast(region ? `已改为${regionLabel(region)}，1 分钟内生效`
        : sv && sv.config_region ? `已改回服务器配置的地区（${regionLabel(sv.config_region)}），1 分钟内生效` : '已改回默认地区，1 分钟内生效');
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async domain(form, btn) {
    if (!validateForm(form)) return;
    const name = fv(form, 'name').toLowerCase();
    const region = form.elements.namedItem('region').value;
    const group = Number(form.elements.namedItem('group').value) || 1;
    try {
      await withBusy(btn, '添加中…', () => api('POST', '/api/admin/domains', { name, region, group }));
      state.adminDomains = (await api('GET', '/api/admin/domains')) || [];
      drawDomains();
      toast(`已添加 ${name} 及 v6- 入口`);
      const inp = $('#dom-name');
      if (inp) inp.focus();
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async plan(form, btn) {
    if (!validateForm(form)) return;
    const id = form.dataset.id;
    const metered = form.dataset.metered === '1';
    const body = {
      name: fv(form, 'name'),
      ports: Number(fv(form, 'ports')),
      price_fen: metered ? 0 : Math.round(parseFloat(fv(form, 'price')) * 100),
      traffic_gb: metered ? 0 : Math.round(parseFloat(fv(form, 'traffic_tb')) * 1024),
      rate_cap_mbps: Number(fv(form, 'rate_cap')) || 0,
      reset_fen: metered || !fv(form, 'reset_yuan') ? 0 : Math.round(parseFloat(fv(form, 'reset_yuan')) * 100),
      sort: Number(fv(form, 'sort')),
      active: form.elements.namedItem('active').checked,
      metered,
    };
    try {
      const saved = await withBusy(btn, '保存中…', () => (id ? api('PUT', `/api/admin/plans/${id}`, body) : api('POST', '/api/admin/plans', body)));
      state.adminPlans = ((await api('GET', '/api/admin/plans')) || []).slice().sort((a, b) => a.sort - b.sort);
      drawPlans();
      const pid = id || (saved && saved.id) || (state.adminPlans.find((p) => p.name === body.name) || {}).id;
      closeModal(form.closest('dialog'), { focus: () => $(`[data-focus-key="plan-${pid}"]`) || $('[data-focus-key="plan-add"]') });
      toast(id ? `套餐「${body.name}」已保存` : `套餐「${body.name}」已新增`);
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async userAdd(form, btn) {
    if (!validateForm(form)) return;
    try {
      const v = await withBusy(btn, '添加中…', () => api('POST', '/api/admin/users', { username: fv(form, 'username') }));
      closeModal(form.closest('dialog'), { noFocus: true });
      openUserCreated(v);
      loadUsers().catch(() => {});
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async user(form, btn) {
    if (!validateForm(form)) return;
    const planVal = fv(form, 'plan_id');
    const exp = form.elements.namedItem('plan_expires');
    if (planVal && !exp.value) { setFieldError(exp, '选择套餐时需要设置到期日'); exp.focus(); return; }
    setFieldError(exp, '');
    const pw = fv(form, 'new_password');
    const addEl = form.elements.namedItem('add_traffic_gb'), addRaw = fv(form, 'add_traffic_gb');
    if (addRaw && (!/^-?\d+$/.test(addRaw) || Math.abs(Number(addRaw)) > 102400)) { setFieldError(addEl, '填一个整数，最多加减 102400 GB'); addEl.focus(); return; }
    setFieldError(addEl, '');
    const capEl = form.elements.namedItem('rate_cap'), capRaw = fv(form, 'rate_cap');
    if (capRaw && !intIn(capRaw, 0, MAX_RATE)) { setFieldError(capEl, `填 0–${MAX_RATE} 的整数（0 = 不限），留空跟随套餐`); capEl.focus(); return; }
    setFieldError(capEl, '');
    const portsEl = form.elements.namedItem('ports'), portsRaw = fv(form, 'ports');
    if (portsRaw && !intIn(portsRaw, 0, 1000)) { setFieldError(portsEl, '填 0–1000 的整数，留空跟随套餐'); portsEl.focus(); return; }
    setFieldError(portsEl, '');
    const body = {
      ports: portsRaw,
      rate_cap: capRaw,
      add_traffic_gb: addRaw ? Number(addRaw) : 0,
      plan_id: planVal ? Number(planVal) : 0,
      plan_expires: planVal ? `${exp.value}T23:59:59+08:00` : '',
      disabled: form.elements.namedItem('disabled').checked,
      new_password: pw,
      reset_traffic: form.elements.namedItem('reset_traffic').checked,
    };
    const id = form.dataset.id;
    const u = state.adminUsers.find((x) => String(x.id) === String(id));
    try {
      await withBusy(btn, '保存中…', () => api('PUT', `/api/admin/users/${id}`, body));
      await loadUsers();
      closeModal(form.closest('dialog'), { focus: () => $(`[data-focus-key="user-${id}"]`) || $('#us-q') });
      toast(`已保存 ${u ? u.email : '用户'} 的设置${pw ? '，新密码已生效' : ''}`);
      if (state.me && u && u.email === state.me.email) { try { state.me = await api('GET', '/api/me'); renderShell(); } catch (_) { /* 忽略 */ } }
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async tgbot(form, btn) {
    const inp = form.elements.namedItem('tg_token');
    const v = inp.value.trim();
    showFormError(form, '');
    if (!v) { setFieldError(inp, '请填写机器人 token'); inp.focus(); return; }
    if (!/^[0-9]{5,16}:[A-Za-z0-9_-]{30,64}$/.test(v)) { setFieldError(inp, 'token 格式不对：应该像 123456789:AA… 这样，从 @BotFather 复制完整'); inp.focus(); return; }
    setFieldError(inp, '');
    try {
      const r = await withBusy(btn, '正在核对…', () => api('PUT', '/api/admin/tg', { token: v }));
      state.adminSettings = await api('GET', '/api/admin/settings');
      drawSettings();
      toast(`已连接机器人 @${r.bot}`);
      const b2 = $('#tg-form [data-action="submit"]');
      if (b2) b2.focus();
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
  async settings(form, btn) {
    if (!validateForm(form)) return;
    const key = form.elements.namedItem('epay_key').value;
    const s = state.adminSettings || {};
    if (!s.epay_key_set && !key) {
      const k = form.elements.namedItem('epay_key');
      setFieldError(k, '首次配置需要填写商户密钥'); k.focus(); return;
    }
    const checked = form.querySelector('input[name="epay_types"]:checked');
    const body = {
      epay_gateway: fv(form, 'epay_gateway'),
      epay_pid: fv(form, 'epay_pid'),
      epay_types: checked ? checked.value : '',
      traffic_reset_fen_per_tb: fv(form, 'traffic_reset_yuan') ? Math.round(parseFloat(fv(form, 'traffic_reset_yuan')) * 100) : 0,
      traffic_tiers: parseTiers(fv(form, 'traffic_tiers')).tiers,
      seo_google: fv(form, 'seo_google'),
      seo_bing: fv(form, 'seo_bing'),
      seo_baidu: fv(form, 'seo_baidu'),
      usdt_trx_addr: fv(form, 'usdt_trx_addr'),
      usdt_bsc_addr: fv(form, 'usdt_bsc_addr'),
      usdt_pol_addr: fv(form, 'usdt_pol_addr'),
      usdt_markup: fv(form, 'usdt_markup'),
      usdt_rate_fallback: fv(form, 'usdt_rate_fallback'),
    };
    if (key) body.epay_key = key;
    try {
      await withBusy(btn, '保存中…', () => api('PUT', '/api/admin/settings', body));
      const [s2, pay] = await Promise.all([api('GET', '/api/admin/settings'), api('GET', '/api/pay/types')]);
      state.adminSettings = s2;
      state.payTypes = null;
      drawSettings(pay);
      toast('设置已保存');
      const b2 = $('#settings-form [data-action="submit"]');
      if (b2) b2.focus();
    } catch (e) {
      if (e.status === 401) { onUnauthorized(); return; }
      showFormError(form, e.message);
    }
  },
};

/* ---------- 22. 全局事件 + 启动 ---------- */
function bindGlobal() {
  document.addEventListener('click', (e) => {
    const el = e.target.closest('[data-action]');
    if (!el || el.disabled) return;
    if (el.getAttribute('aria-disabled') === 'true') {
      e.preventDefault();
      if (el.dataset.why) toast(el.dataset.why, 'info');
      return;
    }
    const fn = ACTIONS[el.dataset.action];
    if (!fn) return;
    if (el.tagName === 'A') e.preventDefault();
    fn(el, e);
  });
  document.addEventListener('change', (e) => {
    const el = e.target.closest && e.target.closest('[data-change]');
    if (!el) return;
    const fn = CHANGES[el.dataset.change];
    if (fn) fn(el, e);
  });
  document.addEventListener('submit', (e) => {
    const f = e.target;
    if (!(f instanceof HTMLFormElement) || !f.dataset.form) return;
    e.preventDefault();
    triggerSubmit(f, f.querySelector('[data-action="submit"]') || (f.id && $(`[data-action="submit"][data-form-id="${f.id}"]`)));
  });
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || e.isComposing || e.keyCode === 229) return;
    const t = e.target;
    if (!(t instanceof HTMLInputElement) || ['checkbox', 'radio', 'button', 'submit', 'file', 'reset'].includes(t.type)) return;
    if (t.dataset.enter && ACTIONS[t.dataset.enter]) { e.preventDefault(); ACTIONS[t.dataset.enter](t, e); return; }   // 不在表单里的输入框：回车 = 它旁边的按钮
    const form = t.closest('form[data-form]');
    if (!form) return;
    e.preventDefault();
    triggerSubmit(form, form.querySelector('[data-action="submit"]') || (form.id && $(`[data-action="submit"][data-form-id="${form.id}"]`)));
  });
  document.addEventListener('focusout', (e) => {
    const t = e.target;
    if (t && t.dataset && t.dataset.validate && t.dataset.dirty) validateInput(t);
  });
  document.addEventListener('input', (e) => {
    const t = e.target;
    if (!t || !t.dataset) return;
    if (t.dataset.validate) {
      t.dataset.dirty = '1';
      if (t.getAttribute('aria-invalid') === 'true') validateInput(t);
    }
    if (t.id === 'dom-name') setHTML($('#dom-preview'), domainPreview(t.value));
    if (t.id === 'buy-tb') {
      const v = t.value.trim();
      state.buy.tb = /^\d+(\.\d+)?$/.test(v) ? Number(v) : NaN;
      $$('input[name="buy-tb"]').forEach((r) => { r.checked = Number(r.value) === state.buy.tb; });
      requestQuote();
    }
    if (t.id === 'pf-tb' || t.id === 'pf-reset') planHintUpdate();
    if (t.id === 'st-tb') { const h = $('#st-tb-help'); if (h) h.textContent = resetTable(t.value.trim()); }
    if (t.id === 'us-q') {
      clearTimeout(usersDebounce);
      usersDebounce = setTimeout(() => { state.usersQuery = t.value.trim(); loadUsers(); }, 300);
    }
  });
  window.addEventListener('hashchange', () => {
    if (state.expectHash && location.hash === state.expectHash) { state.expectHash = null; return; }
    state.expectHash = null;
    const p = normalizePath(location.hash);
    if (p === state.route && !$('dialog[open]')) return;
    state.navFocus = true;
    render(p);
  });
  const drawer = $('#drawer');
  if (drawer) {
    drawer.addEventListener('cancel', (e) => { e.preventDefault(); closeDrawer(); });
    drawer.addEventListener('click', (e) => { if (e.target === drawer) closeDrawer(); });
  }
  window.matchMedia('(min-width: 960px)').addEventListener('change', (e) => { if (e.matches) closeDrawer(true); });
}
function boot() {
  bindGlobal();
  render(normalizePath(location.hash));
}
if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot);
else setTimeout(boot, 0);
