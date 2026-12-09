/* Realm 探针（/probe）
   - 密码页 → /api/probe/login；主页的数据来自 /api/probe/data（全量，含 24 小时图），
     之后跟随 /api/probe/stream（每秒一帧）。
   - 页面只读。服务器名等来自接口的文字一律转义后再放进页面。
   - 面板的 CSP 不允许内联样式：条形图的填充比例用 CSSOM 设置。 */
(function () {
'use strict';

/* ---------------- 小工具 ---------------- */
const $ = (s, r) => (r || document).querySelector(s);
const $$ = (s, r) => Array.from((r || document).querySelectorAll(s));
const clamp = (v, a, b) => Math.min(b, Math.max(a, v));
const pad2 = n => String(n).padStart(2, '0');
const ESC = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
const esc = v => String(v == null ? '' : v).replace(/[&<>"']/g, c => ESC[c]);
const reducedMotion = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
const pref = {
  get(k, d) { try { return localStorage.getItem('probe.' + k) || d; } catch (_) { return d; } },
  set(k, v) { try { localStorage.setItem('probe.' + k, v); } catch (_) { /* 无痕模式等：不记也行 */ } }
};
async function api(method, path, body) {
  const opt = { method, headers: { 'X-Requested-With': 'realm-panel' }, credentials: 'same-origin', cache: 'no-store' };
  if (body) { opt.headers['Content-Type'] = 'application/json'; opt.body = JSON.stringify(body); }
  try {
    const r = await fetch(path, opt);
    let data = {};
    try { data = await r.json(); } catch (_) { /* 不是 JSON */ }
    return { status: r.status, ok: r.ok, data: data || {} };
  } catch (_) {
    return { status: 0, ok: false, data: {} };
  }
}

/* ---------------- 状态 ---------------- */
const S = {
  screen: 'login', login: 'default', tries: 0, limitLeft: 0, showPw: false,
  mode: 'loading', staleSec: 0, at: 0,
  view: pref.get('view', 'table') === 'cards' ? 'cards' : 'table',
  region: 'all', status: 'all', sort: 'group', q: '', sel: null, chartTarget: 'ALL',
  phosphor: pref.get('ph', 'green') === 'amber' ? 'amber' : 'green', crt: pref.get('crt', 'on') !== 'off'
};
const WORD = { ok: '正常', busy: '繁忙', warn: '注意', fail: '被墙', down: '离线' };
const TAG = { ok: '[ OK ]', busy: '[BUSY]', warn: '[WARN]', fail: '[FAIL]', down: '[DOWN]' };
const SORTS = { group: '分组和地区', bw: '带宽', load: '负载', cpu: 'CPU' };
const STATS = { all: '全部', ok: '正常', busy: '繁忙', bad: '异常', down: '离线' };
const NETS = ['电信', '联通', '移动'], CITIES = ['北京', '上海', '广东'];
const HOST = location.host;

let DATA = [], BYID = {}, SUM = {}, HIST = {}, SER = null, lastSig = '', lastFrameAt = 0;

/* ---------------- 格式化 ---------------- */
const GB = 1073741824, TB = GB * 1024;
function rate(bps) {
  const m = (bps || 0) / 1e6;
  if (m >= 1000) return [(m / 1000).toFixed(2), 'Gbps'];
  if (m >= 100) return [m.toFixed(0), 'Mbps'];
  return [m.toFixed(1), 'Mbps'];
}
function rateStr(bps) { const r = rate(bps); return r[0] + ' ' + r[1]; }
const baseStr = b => (!b ? '未设置' : b >= 1000 ? (b / 1000) + ' Gbps' : b + ' Mbps');
function vol(n) {
  n = n || 0;
  if (n >= TB) return (n / TB).toFixed(2) + ' TB';
  if (n >= 10 * GB) return Math.round(n / GB) + ' GB';
  if (n >= GB) return (n / GB).toFixed(1) + ' GB';
  return Math.round(n / 1048576) + ' MB';
}
const inOut = v => '↓ ' + vol(v && v[0]) + ' · ↑ ' + vol(v && v[1]);
const isDown = s => s.st === 'down';
const loadOf = s => (s.base > 0 ? Math.max(s.rx, s.tx) / (s.base * 1e6) : 0);
const comma = n => Number(n || 0).toLocaleString('en-US');
function ago(sec) { sec = Math.max(0, sec || 0); return sec >= 3600 ? Math.floor(sec / 3600) + ' 小时 ' + pad2(Math.floor(sec / 60) % 60) + ' 分前' : Math.floor(sec / 60) + ' 分 ' + pad2(sec % 60) + ' 秒前'; }
function upStr(s) {
  if (!s.boot || !S.at) return '—';
  const sec = Math.max(0, Math.floor(S.at / 1000) - s.boot), d = Math.floor(sec / 86400), h = Math.floor(sec / 3600) % 24, m = Math.floor(sec / 60) % 60;
  if (d > 0) return d + ' 天' + (h ? ' ' + h + ' 小时' : '');
  if (h > 0) return h + ' 小时' + (m ? ' ' + m + ' 分' : '');
  return m + ' 分钟';
}
/* 香港时间（UTC+8，没有夏令时） */
const hk = sec => new Date((sec + 8 * 3600) * 1000);
const hkHM = sec => { const d = hk(sec); return pad2(d.getUTCHours()) + ':' + pad2(d.getUTCMinutes()); };
const hkDay = sec => Math.floor((sec + 8 * 3600) / 86400);
function dayWord(sec) {
  const d = hkDay(Math.floor((S.at || Date.now()) / 1000)) - hkDay(sec);
  return d === 0 ? '今天' : d === 1 ? '昨天' : d + ' 天前';
}
const ip = (s, k) => (s[k] ? esc(s[k]) : '—');
const noteOf = s => s.note || '';
function entryT(s, long) {
  const until = s.entry_until ? hkHM(s.entry_until) : '';
  switch (s.entry) {
    case 'in': return long ? '在解析中' : '在';
    case 'load': return long ? '因负载摘下' + (until ? '，' + until + ' 恢复' : '') : (until ? '摘下至 ' + until : '负载摘下');
    case 'keep': return long ? '繁忙但保留' : '繁忙保留';
    case 'gfw': return '被墙摘下';
    case 'gfwkeep': return long ? '被墙，最后一个 IPv4 暂时保留' : '被墙保留';
    case 'gfw6': return long ? 'IPv6 被墙摘下，IPv4 仍在' : 'v6 被墙摘下';
    case 'off': return long ? '管理员关闭' : '已关闭';
    case 'move': return long ? '正在迁到别的分组' : '迁移中';
    case 'down': return '离线摘下';
    default: return '—';
  }
}
const D = (s, f) => (isDown(s) ? '—' : f(s));
const F = {
  rxn: s => D(s, x => rate(x.rx)[0]), rxu: s => (isDown(s) ? '' : rate(s.rx)[1]),
  txn: s => D(s, x => rate(x.tx)[0]), txu: s => (isDown(s) ? '' : rate(s.tx)[1]),
  load: s => D(s, x => (x.base > 0 ? Math.round(loadOf(x) * 100) + '%' : '—')),
  cpu: s => D(s, x => (x.cores ? x.cpu.toFixed(1) + '%' : '—')),
  mem: s => D(s, x => (x.mt ? (x.mu / GB).toFixed(2) + '/' + (x.mt / GB).toFixed(1) + ' GB' : '—')),
  port: s => D(s, x => Math.round(x.port) + '%'),
  last: s => (isDown(s) ? ago(s.off_sec) : (s.last || 0) + ' 秒前'),
  tcp: s => D(s, x => comma(x.tcp)), udp: s => D(s, x => comma(x.udp)),
  la: s => D(s, x => x.la.map(v => v.toFixed(2)).join(' / ')),
  disk: s => D(s, x => (x.dt ? (x.du / GB).toFixed(1) + '/' + Math.round(x.dt / GB) + ' GB' : '—')),
  up: s => D(s, upStr),
  avg1h: s => D(s, x => (x.avg1h ? rateStr(x.avg1h) : '—')), avg12h: s => (s.avg12h ? rateStr(s.avg12h) : '—'),
  busiest: s => (s.busiest ? s.busiest + '（过去 12 小时）' : '—'),
  today: s => inOut(s.today), week: s => inOut(s.week),
  cum: s => D(s, x => inOut(x.cum) + '（开机以来）'),
  note: s => noteOf(s)
};
const FA = {
  on: t => String(t.on), n: t => String(t.n), onp: t => (t.n ? Math.round(t.on / t.n * 100) + '%' : '—'),
  rxn: t => rate(t.rx)[0], rxu: t => rate(t.rx)[1], txn: t => rate(t.tx)[0], txu: t => rate(t.tx)[1],
  rxp: t => (t.cap ? Math.round(t.crx / t.cap * 100) + '%' : '—'), txp: t => (t.cap ? Math.round(t.ctx / t.cap * 100) + '%' : '—'),
  capnote: t => (t.cap ? '条形 = 设了带宽上限的在线服务器，占它们的上限合计 ' + rateStr(t.cap) + ' 的比例' + (t.unset ? '（' + t.unset + ' 台没设上限，不计入）' : '') + '；竖线是 75% 繁忙线' : '在线服务器都没设带宽上限，不显示比例'),
  att: t => String(t.att), attw: t => (t.att ? '见「需要注意」' : '全部正常'),
  today: () => vol(SUM.today), month: () => vol(SUM.month),
  peak: () => (SUM.peak ? rateStr(SUM.peak) : '—'), peakat: () => (SUM.peak ? dayWord(SUM.peak_at) + ' ' + hkHM(SUM.peak_at) : '还没有记录')
};
const BARV = {
  load: s => (isDown(s) ? 0 : loadOf(s)), cpu: s => (isDown(s) ? 0 : s.cpu / 100),
  mem: s => (isDown(s) || !s.mt ? 0 : s.mu / s.mt), port: s => (isDown(s) ? 0 : s.port / 100)
};
const needsAttention = s => ['busy', 'warn', 'fail', 'down'].indexOf(s.st) >= 0;
/* rx/tx：全部在线服务器的速率；crx/ctx/cap：只算设了带宽上限的，比例的分子分母口径一致 */
function totals() {
  const on = DATA.filter(s => !isDown(s)), capped = on.filter(s => s.base > 0);
  return {
    n: DATA.length, on: on.length,
    rx: on.reduce((a, s) => a + s.rx, 0), tx: on.reduce((a, s) => a + s.tx, 0),
    crx: capped.reduce((a, s) => a + s.rx, 0), ctx: capped.reduce((a, s) => a + s.tx, 0),
    cap: capped.reduce((a, s) => a + s.base * 1e6, 0), unset: on.length - capped.length, att: DATA.filter(needsAttention).length
  };
}

/* ---------------- HTML 片段 ---------------- */
const tagH = s => '<span class="st st-' + s.st + '">' + TAG[s.st] + '</span>';
const rateH = (id, k) => '<span class="num" data-b="' + id + '|' + k + 'n"></span><span class="unit" data-b="' + id + '|' + k + 'u"></span>';
const barH = (id, k, mark) => '<span class="barw" aria-hidden="true"><span class="br">[</span><span class="bar" data-bar="' + id + '|' + k + '"><i class="bar-f"></i>' + (mark ? '<i class="bar-m"></i>' : '') + '</span><span class="br">]</span></span>';
const sparkH = (id, k) => '<svg class="sp" viewBox="0 0 60 8" preserveAspectRatio="none" aria-hidden="true" data-sp="' + id + '|' + k + '"><path d=""/></svg>';
const toneOf = s => (needsAttention(s) && s.st !== 'down' ? 'pb' : (isDown(s) ? 'off' : ''));
function reachOne(label, r) {
  if (!r) return label + ' —';
  return r.blocked ? '<span class="red">' + label + ' 被墙 ' + r.n + '/' + r.of + '</span>' : label + ' ' + r.n + '/' + r.of;
}
const reachH = s => (isDown(s) ? '—' : reachOne('v4', s.v4 && s.r4) + ' · ' + reachOne('v6', s.v6 && s.r6));
function reachS(s, k) {
  if (isDown(s)) return '离线，没有数据';
  const r = s[k];
  if (!r) return '还没有检测结果';
  return r.blocked ? '<span class="red">被墙 ' + r.n + '/' + r.of + '</span>' : '大陆可达 ' + r.n + '/' + r.of;
}
const addrLine = (s, k, rk) => (s[k] ? ip(s, k) + ' · ' + reachS(s, rk) : '没有');
const rulesH = s => (s.rules || 0) + ' 条' + (s.bad ? ' · <span class="hi">' + s.bad + ' 条有问题</span>' : '');
const entryH = s => (s.dom ? esc(s.dom) + ' · ' : '') + entryT(s, true);
const nameB = (s, cls) => '<button type="button" class="row-open" data-open="' + s.id + '" aria-label="' + esc(s.name) + '，' + WORD[s.st] + '，打开详情">' + esc(s.name) + '</button>';

/* 表格 / 手机条目：三网各自最好的一个数；这一网有地址超时就带 ! */
function latBestInner(s) {
  if (isDown(s) || !s.lat) return '—';
  let any = false;
  const items = s.lat.map((row, i) => {
    const ok = row.filter(v => v != null), miss = ok.length < row.length;
    let v;
    if (!ok.length) v = '<span class="lb-v to">超时</span><span class="lb-f"></span>';
    else {
      any = true;
      v = '<span class="lb-v">' + Math.min.apply(null, ok) + '</span><span class="lb-f">' +
        (miss ? '<span class="to" aria-hidden="true">!</span><span class="sr-only">，有地址超时</span>' : '') + '</span>';
    }
    return '<span class="lb-i"><span class="lb-k">' + NETS[i] + '</span>' + v + '</span>';
  }).join('');
  return '<span class="lb">' + items + '<span class="lb-u' + (any ? '' : ' hid') + '">ms</span></span>';
}
const latBestH = s => '<span data-latb="' + s.id + '"></span>';
/* 卡片 / 详情：完整 3 × 3 矩阵；详情里每格带一小段字符块条（满格 100 ms） */
function latCellInner(s, i, j, detail) {
  const dn = isDown(s) || !s.lat, v = dn ? null : s.lat[i][j];
  const num = dn ? '<span class="lm-v">—</span>' : v == null ? '<span class="lm-v to">超时</span>' : '<span class="lm-v">' + v + '</span>';
  if (!detail) return num;
  const q = dn || v == null ? 0 : clamp(Math.round(v / 100 * 8), 1, 8);
  return '<div class="lm-c">' + num + '<span class="bar bar-8" aria-hidden="true" data-p="' + (q / 8 * 100) + '"><i class="bar-f"></i></span></div>';
}
function latMatrixH(s, detail) {
  const head = '<tr><td class="lm-u">ms</td>' + CITIES.map(c => '<th scope="col">' + c + '</th>').join('') + '</tr>';
  const rows = NETS.map((n, i) => '<tr><th scope="row">' + n + '</th>' + CITIES.map((c, j) =>
    '<td data-lat="' + s.id + '|' + i + '|' + j + '|' + (detail ? 1 : 0) + '"></td>').join('') + '</tr>').join('');
  return '<table class="lm' + (detail ? ' lm-d' : '') + '"><caption class="sr-only">到大陆的延迟，单位毫秒。行是电信、联通、移动，列是北京、上海、广东。</caption>' +
    '<thead>' + head + '</thead><tbody>' + rows + '</tbody></table>';
}

function rowHTML(s) {
  const id = s.id;
  return '<tr class="row ' + toneOf(s) + '" data-id="' + id + '">' +
    '<td class="c-st">' + tagH(s) + ' <span class="st-word">' + WORD[s.st] + '</span></td>' +
    '<td class="c-name"><span class="nm">' + nameB(s) +
      '<span class="rg">' + esc(s.r) + '</span><span class="g">' + esc(s.g) + '</span></span></td>' +
    '<td class="c-rx r" data-l="↓">' + rateH(id, 'rx') + '</td>' +
    '<td class="c-tx r" data-l="↑">' + rateH(id, 'tx') + '</td>' +
    '<td class="c-sp">' + sparkH(id, 'mx') + '</td>' +
    '<td class="c-load"><div class="loadc">' + barH(id, 'load', true) + '<span class="pct" data-b="' + id + '|load"></span></div></td>' +
    '<td class="c-cpu r" data-l="CPU"><span data-b="' + id + '|cpu"></span></td>' +
    '<td class="c-mem r" data-l="内存"><span data-b="' + id + '|mem"></span></td>' +
    '<td class="c-port r" data-l="端口"><span data-b="' + id + '|port"></span></td>' +
    '<td class="c-cn" data-l="大陆">' + reachH(s) + '</td>' +
    '<td class="c-entry">' + entryT(s, false) + '</td>' +
    '<td class="c-lat" data-l="延迟">' + latBestH(s) + '</td>' +
    '<td class="c-last r" data-l="上报"><span data-b="' + id + '|last"></span></td></tr>';
}
function ratesH(id) {
  return '<div class="rates"><span class="rk">↓ 入站 rx</span><span class="rv">' + rateH(id, 'rx') + '</span>' + sparkH(id, 'rx') +
    '<span class="rk">↑ 出站 tx</span><span class="rv">' + rateH(id, 'tx') + '</span>' + sparkH(id, 'tx') + '</div>';
}
function cardHTML(s) {
  const id = s.id;
  return '<article class="card ' + toneOf(s) + '" data-id="' + id + '">' +
    '<header class="card-h">' + tagH(s) + '<span>' + WORD[s.st] + '</span>' + nameB(s) +
      '<span class="rg">' + esc(s.r) + '</span><span class="grpn">' + esc(s.g) + '</span></header>' +
    '<div class="card-b">' +
      (noteOf(s) ? '<p class="card-note" data-b="' + id + '|note"></p>' : '') +
      ratesH(id) + '<p class="dim">小曲线：最近 60 秒</p>' +
      '<div class="mt">' +
        '<span>负载</span>' + barH(id, 'load', true) + '<span class="mv"><span class="pct" data-b="' + id + '|load"></span></span>' +
        '<span class="cap">竖线 = 75% 繁忙线 · 带宽上限 ' + baseStr(s.base) + '</span>' +
        '<span>CPU</span>' + barH(id, 'cpu') + '<span class="mv"><span data-b="' + id + '|cpu"></span>' + (s.cores ? ' · ' + s.cores + ' 核' : '') + '</span>' +
        '<span>内存</span>' + barH(id, 'mem') + '<span class="mv" data-b="' + id + '|mem"></span>' +
        '<span>端口</span>' + barH(id, 'port') + '<span class="mv" data-b="' + id + '|port"></span>' +
        '<span class="cap">端口 = 临时端口使用率，80% 起提醒</span>' +
      '</div><hr class="rule">' +
      '<dl class="kv">' +
        '<dt>IPv4</dt><dd>' + addrLine(s, 'v4', 'r4') + '</dd>' +
        '<dt>IPv6</dt><dd>' + addrLine(s, 'v6', 'r6') + '</dd>' +
        '<dt>入口</dt><dd>' + entryH(s) + '</dd>' +
        '<dt>规则</dt><dd>' + rulesH(s) + '</dd>' +
        '<dt>延迟</dt><dd>' + latMatrixH(s, false) + '</dd>' +
        '<dt>磁盘</dt><dd data-b="' + id + '|disk"></dd>' +
        '<dt>连接</dt><dd>TCP <span data-b="' + id + '|tcp"></span> · UDP <span data-b="' + id + '|udp"></span></dd>' +
        '<dt>运行</dt><dd data-b="' + id + '|up"></dd>' +
        '<dt>上报</dt><dd data-b="' + id + '|last"></dd>' +
      '</dl></div></article>';
}
function detailHTML(s) {
  const id = s.id, dn = isDown(s);
  const kv = rows => '<dl class="kv kv-wide">' + rows.map(r => '<dt>' + r[0] + '</dt><dd>' + r[1] + '</dd>').join('') + '</dl>';
  const b = k => '<span data-b="' + id + '|' + k + '"></span>';
  return (noteOf(s) ? '<p class="' + (s.st === 'down' || s.st === 'fail' ? 'red' : 'hi') + '" data-b="' + id + '|note"></p>' : '') +
    '<section class="dlg-sec"><h3>实时带宽 · 小曲线是最近 60 秒</h3>' + ratesH(id) + '</section>' +
    '<section class="dlg-sec"><h3>24 小时带宽 · 每格 15 分钟</h3><div id="chart-detail">' + chartHTML(id) + '</div></section>' +
    '<section class="dlg-sec"><h3>到大陆的延迟 · 三网 × 三地 · 单位 ms</h3>' + latMatrixH(s, true) +
      '<p class="dim small">测法：从这台服务器向各地址发起 TCP 连接，记下连上所花的时间；每分钟测一次，连不上或超过 3 秒记为「超时」，只测 IPv4。条形满格是 100 ms。地址来自 Zstatic CDN 节点目录（www.zstaticcdn.com）。延迟仅供参考。</p></section>' +
    '<div class="d-grid">' +
    '<section class="dlg-sec"><h3>带宽</h3>' + kv([
      ['带宽上限', baseStr(s.base)],
      ['负载', '<div class="loadc">' + barH(id, 'load', true) + '<span class="pct">' + b('load') + '</span></div>'],
      ['1 小时平均', b('avg1h')], ['12 小时平均', b('avg12h')], ['最忙时段', b('busiest')],
      ['今日流量', b('today')], ['近 7 天流量', b('week')], ['累计流量', b('cum')]
    ]) + '</section>' +
    '<section class="dlg-sec"><h3>系统</h3>' + kv([
      ['CPU', b('cpu') + (dn || !s.cores ? '' : ' · ' + s.cores + ' 核')], ['内存', b('mem')], ['磁盘', b('disk')],
      ['系统负载', b('la') + (dn ? '' : '（1 / 5 / 15 分钟）')], ['运行时间', b('up')],
      ['临时端口', b('port') + (s.port >= 80 && !dn ? ' <span class="hi">超过 80% 提醒线</span>' : '')],
      ['TCP 连接', b('tcp')], ['UDP 会话', b('udp')]
    ]) + '</section>' +
    '<section class="dlg-sec"><h3>网络</h3>' + kv([
      ['IPv4', ip(s, 'v4')], ['IPv4 可达', s.v4 ? reachS(s, 'r4') : '—'], ['IPv6', ip(s, 'v6')], ['IPv6 可达', s.v6 ? reachS(s, 'r6') : '—'],
      ['入口域名', entryH(s)]
    ]) + '</section>' +
    '<section class="dlg-sec"><h3>转发与版本</h3>' + kv([
      ['分组', esc(s.g)], ['地区', esc(s.rn) + ' ' + esc(s.r)], ['规则', rulesH(s)],
      ['版本', 'agent ' + (s.agent ? esc(s.agent) : '—') + ' · gost ' + (s.gost ? esc(s.gost) : '—')], ['最后上报', b('last')]
    ]) + '</section></div>';
}

/* ---------------- 24 小时图：字符格子 ---------------- */
function niceMax(v) {
  if (v <= 0) return 1e6;
  const k = Math.pow(10, Math.floor(Math.log10(v)));
  const steps = [1, 2, 2.5, 4, 5, 8, 10];
  for (let i = 0; i < steps.length; i++) if (steps[i] * k >= v) return steps[i] * k;
  return 10 * k;
}
const colAt = c => SER.t0 + c * SER.step;
const colTime = c => dayWord(colAt(c)) + ' ' + hkHM(colAt(c));
function peakOf(key, d) {
  if (key === 'ALL' && SUM.peak) return '峰值 ' + rateStr(SUM.peak) + ' · ' + dayWord(SUM.peak_at) + ' ' + hkHM(SUM.peak_at);
  let pc = -1, pv = 0;
  for (let c = 0; c < d.rx.length; c++) { const v = Math.max(d.rx[c], d.tx[c]); if (v > pv) { pv = v; pc = c; } }
  return pc < 0 ? '最近 24 小时还没有带宽记录' : '峰值 ' + rateStr(pv) + ' · ' + colTime(pc) + ' 前后';
}
function chartHTML(key) {
  if (!SER) return '<p class="dim">正在读取 24 小时数据 …</p>';
  const d = SER.series[key];
  if (!d) return '<p class="dim">这台服务器还没有 24 小时数据。</p>';
  const n = d.rx.length, max = niceMax(Math.max.apply(null, d.rx.concat(d.tx)));
  let a = '', b = '';
  for (let i = 0; i < n; i++) {
    const qr = Math.round(d.rx[i] / max * 16), qt = clamp(Math.round(d.tx[i] / max * 16), 1, 16);
    if (qr > 0) a += 'M' + i + ' 16v-' + qr + 'h1v' + qr + 'z';
    if (d.tx[i] > 0) b += 'M' + i + ' ' + (16 - qt) + 'h1v1h-1z';
  }
  const peak = peakOf(key, d), q = Math.floor(n / 4);
  let prevDay = -1;
  const xl = [0, q, 2 * q, 3 * q].map(c => {
    const t = colAt(c), day = hkDay(t), s = (day !== prevDay ? dayWord(t) + ' ' : '') + hkHM(t);
    prevDay = day; return '<span>' + s + '</span>';
  }).join('') + '<span>现在</span>';
  const name = key === 'ALL' ? '全部服务器' : esc(BYID[key] ? BYID[key].name : key);
  return '<div class="chart">' +
    '<div class="chart-y" aria-hidden="true"><span>' + rateStr(max) + '</span><span>' + rateStr(max / 2) + '</span><span>0</span></div>' +
    '<div class="chart-plot" tabindex="0" role="img" data-chart="' + key + '" aria-label="' + name + ' 24 小时带宽图，' + peak + '。按左右方向键逐格读数。">' +
      '<svg class="ch" viewBox="0 0 ' + n + ' 16" preserveAspectRatio="none" aria-hidden="true"><path class="ch-rx" d="' + a + '"/><path class="ch-tx" d="' + b + '"/>' +
      '<rect class="ch-cur" x="0" y="0" width="1" height="16" visibility="hidden"/></svg></div>' +
    '<div class="chart-x" aria-hidden="true">' + xl + '</div>' +
    '<p class="chart-read" data-read aria-live="polite">' + peak + '</p></div>';
}
function chartCursor(plot, c) {
  const d = SER && SER.series[plot.dataset.chart]; if (!d) return;
  c = clamp(c, 0, d.rx.length - 1); plot.dataset.cur = c;
  const r = $('.ch-cur', plot); r.setAttribute('x', c); r.setAttribute('visibility', 'visible');
  $('[data-read]', plot.parentElement).textContent = colTime(c) + ' 起 15 分钟 · ↓ rx ' + rateStr(d.rx[c]) + ' · ↑ tx ' + rateStr(d.tx[c]);
}
function chartReset(plot) {
  delete plot.dataset.cur;
  $('.ch-cur', plot).setAttribute('visibility', 'hidden');
  const d = SER && SER.series[plot.dataset.chart]; if (d) $('[data-read]', plot.parentElement).textContent = peakOf(plot.dataset.chart, d);
}
function bindChart(container) {
  const plot = $('.chart-plot', container); if (!plot) return;
  const cols = () => { const d = SER && SER.series[plot.dataset.chart]; return d ? d.rx.length : 96; };
  const at = e => { const r = plot.getBoundingClientRect(); return Math.floor((e.clientX - r.left) / r.width * cols()); };
  plot.addEventListener('pointermove', e => chartCursor(plot, at(e)));
  plot.addEventListener('pointerdown', e => chartCursor(plot, at(e)));
  plot.addEventListener('pointerleave', () => { if (document.activeElement !== plot) chartReset(plot); });
  plot.addEventListener('blur', () => chartReset(plot));
  plot.addEventListener('keydown', e => {
    const cur = plot.dataset.cur == null ? cols() : +plot.dataset.cur;
    if (e.key === 'ArrowLeft') { e.preventDefault(); chartCursor(plot, cur - 1); }
    else if (e.key === 'ArrowRight') { e.preventDefault(); chartCursor(plot, cur + 1); }
    else if (e.key === 'Home') { e.preventDefault(); chartCursor(plot, 0); }
    else if (e.key === 'End') { e.preventDefault(); chartCursor(plot, cols() - 1); }
  });
}
function drawChart(box, key) {
  const old = $('.chart-plot', box);
  if (old && (old.dataset.cur != null || document.activeElement === old)) return;   // 正在读数：下次再画
  box.innerHTML = chartHTML(key); bindChart(box);
}
function renderChart() {
  const sel = $('#chart-target');
  if (S.chartTarget !== 'ALL' && !BYID[S.chartTarget]) S.chartTarget = 'ALL';
  const opts = '<option value="ALL">全部服务器</option>' + DATA.map(s => '<option value="' + s.id + '">' + esc(s.name) + ' · ' + esc(s.rn) + '</option>').join('');
  if (sel.dataset.opts !== opts) { sel.innerHTML = opts; sel.dataset.opts = opts; }
  sel.value = S.chartTarget;
  drawChart($('#chart-main'), S.chartTarget);
  const cd = $('#chart-detail'), dlg = $('#dlg-detail');
  if (cd && dlg.open && dlg.dataset.id) drawChart(cd, dlg.dataset.id);
}

/* ---------------- 探针主页渲染 ---------------- */
function regions() {
  const seen = {}, out = [];
  DATA.forEach(s => { if (!seen[s.r]) { seen[s.r] = 1; out.push([s.r, s.rn]); } });
  return out;
}
const regionName = r => { const x = DATA.find(s => s.r === r); return x ? x.rn : r; };
function visible() {
  const q = S.q.trim().toLowerCase();
  let v = DATA.filter(s => {
    if (S.region !== 'all' && s.r !== S.region) return false;
    if (S.status === 'ok' && s.st !== 'ok') return false;
    if (S.status === 'busy' && s.st !== 'busy') return false;
    if (S.status === 'bad' && ['warn', 'fail'].indexOf(s.st) < 0) return false;
    if (S.status === 'down' && s.st !== 'down') return false;
    if (q && (s.name + ' ' + s.v4 + ' ' + s.v6).toLowerCase().indexOf(q) < 0) return false;
    return true;
  });
  if (S.sort !== 'group') {   // 「分组和地区」就是接口给的顺序
    const key = { bw: s => (isDown(s) ? -1 : Math.max(s.rx, s.tx)), load: s => (isDown(s) ? -1 : loadOf(s)), cpu: s => (isDown(s) ? -1 : s.cpu) }[S.sort];
    v = v.slice().sort((a, b) => key(b) - key(a));
  }
  return v;
}
function keepFocus(fn) {
  const ae = document.activeElement;
  let sel = '';
  if (ae && ae.dataset) {
    if (ae.dataset.open && ae.closest('#list')) sel = '#list [data-open="' + ae.dataset.open + '"]';
    else if (ae.dataset.open && ae.closest('#att-list')) sel = '#att-list [data-open="' + ae.dataset.open + '"]';
    else if (ae.dataset.set && ae.parentElement && ae.parentElement.id) sel = '#' + ae.parentElement.id + ' [data-set="' + ae.dataset.set + '"]';
  }
  fn();
  if (sel) { const el = $(sel); if (el) el.focus({ preventScroll: true }); }
}
function renderToolbar() {
  const rs = regions();
  if (S.region !== 'all' && !rs.some(r => r[0] === S.region)) S.region = 'all';
  const cnt = k => DATA.filter(s => k === 'all' || (k === 'bad' ? ['warn', 'fail'].indexOf(s.st) >= 0 : s.st === k)).length;
  const btn = (k, v, label, extra) => '<button class="tb" type="button" data-set="' + k + ':' + esc(v) + '" aria-pressed="' + (S[k] === v) + '">' + label + (extra || '') + '</button>';
  const regionBtns = short => btn('region', 'all', '全部') + rs.map(r => btn('region', r[0], short ? esc(r[0]) : esc(r[1]) + ' ' + esc(r[0]))).join('');
  const statusBtns = Object.keys(STATS).map(k => btn('status', k, STATS[k], ' <span class="cnt">' + cnt(k) + '</span>')).join('');
  $('#seg-region').innerHTML = regionBtns(true);
  $('#seg-status').innerHTML = statusBtns;
  $('#flt-region').innerHTML = regionBtns(false);
  $('#flt-status').innerHTML = statusBtns;
  $('#flt-sort').innerHTML = Object.keys(SORTS).map(k => btn('sort', k, SORTS[k])).join('');
  $('#sort').value = S.sort;
  $$('#screen-probe [data-set^="view:"]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.set === 'view:' + S.view)));
  $('#sum-line').textContent = '地区 ' + (S.region === 'all' ? '全部' : regionName(S.region)) + ' · 状态 ' + STATS[S.status] + ' · 排序 ' + SORTS[S.sort] + '（F4 筛选，F5 排序）';
}
function renderList() {
  const v = visible(), box = $('#list');
  $('#list-count').textContent = v.length === DATA.length ? DATA.length + ' 台' : v.length + ' / ' + DATA.length + ' 台';
  if (!DATA.length) {
    box.innerHTML = '<div class="empty"><p class="hi">没有可显示的服务器</p><p>现在没有服务器在线，或者管理员没有开放任何分组。</p></div>';
  } else if (!v.length) {
    box.innerHTML = '<div class="empty"><p class="hi">没有匹配的服务器</p><p>换个关键词，或者清除筛选。</p><button class="tb" type="button" data-clear>[清除搜索和筛选]</button></div>';
  } else {
    const grouped = S.sort === 'group';
    const head = (s, n) => '<b>' + esc(s.g) + '</b> · ' + esc(s.rn) + ' ' + esc(s.r) + ' · ' + n + ' 台';
    const sizeOf = s => v.filter(x => x.g === s.g && x.r === s.r).length;
    let html = '', lastKey = null;
    if (S.view === 'table') {
      html = '<div class="tbl-wrap"><table class="tbl' + (grouped ? '' : ' flat') + '"><thead><tr>' +
        '<th scope="col">状态</th><th scope="col">服务器</th><th scope="col" class="r">↓ 入站 rx</th><th scope="col" class="r">↑ 出站 tx</th>' +
        '<th scope="col" class="c-sp">最近 60 秒</th><th scope="col">负载 · 竖线 75%</th><th scope="col" class="r">CPU</th>' +
        '<th scope="col" class="c-mem r">内存</th><th scope="col" class="c-port r">端口</th><th scope="col" class="c-cn">大陆 v4 · v6</th>' +
        '<th scope="col" class="c-entry">入口域名</th><th scope="col" class="c-lat">三网最低延迟</th><th scope="col" class="r">上报</th></tr></thead><tbody>';
      v.forEach(s => {
        const key = s.g + '\n' + s.r;
        if (grouped && key !== lastKey) { html += '<tr class="grp"><td colspan="13">' + head(s, sizeOf(s)) + '</td></tr>'; lastKey = key; }
        html += rowHTML(s);
      });
      html += '</tbody></table></div>';
    } else {
      html = '<div class="cards">';
      v.forEach(s => {
        const key = s.g + '\n' + s.r;
        if (grouped && key !== lastKey) { html += '<p class="cards-grp">' + head(s, sizeOf(s)) + '</p>'; lastKey = key; }
        html += cardHTML(s);
      });
      html += '</div>';
    }
    box.innerHTML = html;
  }
  if (S.sel && !v.some(s => s.id === S.sel)) S.sel = null;
  applySel(); updateLive();
}
function renderAttention() {
  const list = DATA.filter(needsAttention), any = list.length > 0, has = DATA.length > 0;
  $('#att-box').hidden = !any; $('#ok-line').hidden = any || !has;
  $('#top-grid').classList.toggle('all-ok', !any);
  const order = { down: 0, fail: 1, busy: 2, warn: 3 };
  list.sort((a, b) => order[a.st] - order[b.st]);
  $('#att-list').innerHTML = list.map(s =>
    '<button class="att" type="button" data-open="' + s.id + '">' + tagH(s) +
    '<span class="att-t"><b>' + esc(s.name) + '</b> <span data-b="' + s.id + '|note"></span></span></button>').join('');
}
function renderLiveState() {
  const el = $('#live-state'), bar = $('#lost-bar');
  if (S.mode === 'lost') {
    el.innerHTML = '<span class="rev">连接断开，正在重连…</span>';
    bar.hidden = false;
    bar.textContent = '连接断开，正在重连（第 ' + (Math.floor(S.staleSec / 5) + 1) + ' 次）。下面是 ' + S.staleSec + ' 秒前的数据。';
  } else if (S.mode === 'loading') {
    el.textContent = '正在连接…'; bar.hidden = true;
  } else {
    el.innerHTML = '<i class="led" aria-hidden="true"></i><span>实时 · 每秒刷新</span>'; bar.hidden = true;
  }
  $('#probe-main').classList.toggle('stale', S.mode === 'lost');
}
function sparkD(a) {
  if (!a || !a.length) return '';
  const mx = Math.max.apply(null, a), mn = Math.min.apply(null, a);
  if (mx <= 0) return '';
  const lo = mn * 0.7, span = (mx - lo) || 1, off = 60 - a.length; let d = '';
  for (let i = 0; i < a.length; i++) { const q = clamp(Math.ceil((a[i] - lo) / span * 8), 1, 8); d += 'M' + (off + i) + ' 8v-' + q + 'h1v' + q + 'z'; }
  return d;
}
function setHTML(el, html) {   // 只在内容变了的时候动 DOM
  if (el.__h === html) return;
  el.__h = html; el.innerHTML = html;
  $$('[data-p]', el).forEach(b => b.style.setProperty('--p', b.dataset.p + '%'));
}
function updateLive() {
  const root = $('#screen-probe'), t = totals();
  $$('[data-b]', root).forEach(el => {
    const p = el.dataset.b.split('|'), all = p[0] === 'ALL', s = all ? t : BYID[p[0]], f = (all ? FA : F)[p[1]];
    if (!s || !f) return;
    const v = f(s); if (el.textContent !== v) el.textContent = v;
  });
  $$('[data-bar]', root).forEach(el => {
    const p = el.dataset.bar.split('|'); let v = 0;
    if (p[0] === 'ALL') v = p[1] === 'on' ? (t.n ? t.on / t.n : 0) : (t.cap ? t['c' + p[1]] / t.cap : 0);
    else if (BYID[p[0]] && BARV[p[1]]) v = BARV[p[1]](BYID[p[0]]);
    const n = el.classList.contains('bar-8') ? 8 : 16;
    let q = Math.round(clamp(v, 0, 1) * n); if (v > 0 && q === 0) q = 1;
    el.style.setProperty('--p', (q / n * 100) + '%');
  });
  $$('[data-sp]', root).forEach(el => {
    const p = el.dataset.sp.split('|'), h = HIST[p[0]]; if (!h) return;
    const a = p[1] === 'rx' ? h.r : p[1] === 'tx' ? h.t : h.r.map((x, i) => Math.max(x, h.t[i]));
    el.firstElementChild.setAttribute('d', sparkD(a));
  });
  $$('[data-latb]', root).forEach(el => { const s = BYID[el.dataset.latb]; if (s) setHTML(el, latBestInner(s)); });
  $$('[data-lat]', root).forEach(el => {
    const p = el.dataset.lat.split('|'), s = BYID[p[0]];
    if (s) setHTML(el, latCellInner(s, +p[1], +p[2], p[3] === '1'));
  });
  if (S.at) { const d = hk(Math.floor(S.at / 1000)); $('#clock').textContent = pad2(d.getUTCHours()) + ':' + pad2(d.getUTCMinutes()) + ':' + pad2(d.getUTCSeconds()); }
}
function renderStructure() {
  keepFocus(() => { renderAttention(); renderToolbar(); renderList(); });
  renderChart();
  const dlg = $('#dlg-detail');
  if (dlg.open && dlg.dataset.id) {
    const s = BYID[dlg.dataset.id];
    if (!s) dlg.close();
    else if (dlg.dataset.sig !== sigOf(s)) fillDetail(s, true);
  }
  renderLiveState(); updateLive();
}
function showProbe() {
  const loading = S.mode === 'loading';
  $('#probe-boot').hidden = !loading; $('#probe-main').hidden = loading; $('#t-foot').hidden = loading;
  renderLiveState();
  if (!loading) renderStructure();
}

/* ---------------- 数据：全量 + 每秒一帧 ---------------- */
/* 写进 HTML 的字段变了才重画列表；数字都走 data-b 每秒更新 */
function sigOf(s) {
  return [s.id, s.name, s.g, s.r, s.st, s.base, s.v4, s.v6, s.dom, s.entry, s.entry_until || 0, s.rules, s.bad,
    s.r4 ? s.r4.n + '/' + s.r4.of + (s.r4.blocked ? 'b' : '') : '-', s.r6 ? s.r6.n + '/' + s.r6.of + (s.r6.blocked ? 'b' : '') : '-',
    s.cores, s.agent || '', s.gost || '', noteOf(s) ? 1 : 0, s.port >= 80 ? 1 : 0].join('\u0001');
}
function applyFrame(f, spark) {
  const list = Array.isArray(f.servers) ? f.servers : [];
  lastFrameAt = Date.now();
  S.at = f.at || Date.now(); SUM = f.sum || {};
  const by = {}, hist = {};
  list.forEach(s => {
    by[s.id] = s;
    let h = HIST[s.id] || { r: [], t: [] };
    if (spark && spark[s.id]) h = { r: spark[s.id].rx.slice(-60), t: spark[s.id].tx.slice(-60) };
    else if (isDown(s)) h = { r: [], t: [] };
    else { h.r.push(s.rx); h.t.push(s.tx); if (h.r.length > 60) { h.r.shift(); h.t.shift(); } }
    hist[s.id] = h;
  });
  DATA = list; BYID = by; HIST = hist;
  const sig = list.map(sigOf).join('\u0002');
  const was = S.mode; S.mode = 'live'; S.staleSec = 0;
  if (S.screen !== 'probe') return;
  if (was === 'loading') { lastSig = sig; showProbe(); return; }
  if (sig !== lastSig) { lastSig = sig; renderStructure(); }
  else { if (was !== 'live') renderLiveState(); updateLive(); }
}
let es = null, esRetry = 0, dataTimer = 0;
function closeStream() { if (es) { es.close(); es = null; } clearTimeout(esRetry); }
function openStream() {
  closeStream();
  if (S.screen !== 'probe') return;
  es = new EventSource('/api/probe/stream');
  es.onmessage = e => { let f = null; try { f = JSON.parse(e.data); } catch (_) { return; } applyFrame(f); };
  es.addEventListener('bye', () => { closeStream(); recheck(); });
  es.onerror = () => {
    // 网络断了浏览器会自己重连；接口拒绝（密码失效、探针关闭、连接太多）时连接是关掉的，这时问一下状态
    if (es && es.readyState === 2) { es = null; recheck(); }
  };
}
async function recheck() {
  if (S.screen !== 'probe') return;
  const r = await api('GET', '/api/probe/state');
  if (S.screen !== 'probe') return;
  if (r.ok && !r.data.enabled) { toLogin('off'); return; }
  if (r.ok && !r.data.authed) { toLogin('default', '<span class="hi">需要重新输入访问密码。</span>'); return; }
  clearTimeout(esRetry); esRetry = setTimeout(openStream, 3000);
}
async function loadData() {
  const r = await api('GET', '/api/probe/data');
  if (S.screen !== 'probe') return false;
  if (r.status === 401) { toLogin('default', '<span class="hi">需要重新输入访问密码。</span>'); return false; }
  if (r.status === 403) { toLogin('off'); return false; }
  if (!r.ok) return false;
  if (r.data.hist) SER = r.data.hist;
  applyFrame(r.data, S.mode === 'loading' ? r.data.spark : null);
  if (r.data.hist) renderChart();
  return true;
}
let bootTok = 0;
function bootLine(html) { const p = document.createElement('p'); p.innerHTML = html; $('#probe-boot').appendChild(p); return p; }
async function enterProbe() {
  const tok = ++bootTok;
  closeStream(); clearInterval(dataTimer);
  S.mode = 'loading'; lastSig = ''; DATA = []; BYID = {}; HIST = {}; SER = null; S.sel = null;
  go('probe'); showProbe();
  $('#probe-boot').innerHTML = '';
  bootLine('<span class="dim">$ probe connect ' + esc(HOST) + '</span>');
  bootLine('正在连接面板 … <span class="hi">已连接</span>');
  bootLine('正在验证访问密码 … <span class="hi">通过</span>');
  const line = bootLine('正在读取服务器列表 <i class="cur" aria-hidden="true"></i>');
  for (let n = 0; ; n++) {
    const ok = await loadData();
    if (tok !== bootTok || S.screen !== 'probe') return;
    if (ok) break;
    line.innerHTML = '正在读取服务器列表 … <span class="hi">没有读到，3 秒后再试（第 ' + (n + 1) + ' 次）</span>';
    await new Promise(res => setTimeout(res, 3000));
    if (tok !== bootTok || S.screen !== 'probe') return;
  }
  openStream();
  dataTimer = setInterval(() => { if (S.screen === 'probe' && !document.hidden) loadData(); }, 120000);
}
document.addEventListener('visibilitychange', () => {
  if (!document.hidden && S.screen === 'probe' && S.mode !== 'loading') { loadData(); if (!es) openStream(); }
});

/* ---------------- 选中与详情 ---------------- */
function applySel() {
  $$('#list [data-id]').forEach(el => el.classList.toggle('sel', el.dataset.id === S.sel));
}
function selectIndex(i) {
  const els = $$('#list [data-id]'); if (!els.length) return;
  const el = els[clamp(i, 0, els.length - 1)];
  S.sel = el.dataset.id; applySel();
  const b = $('.row-open', el); if (b) b.focus({ preventScroll: true });
  el.scrollIntoView({ block: 'nearest' });
}
function move(d) {
  const ids = $$('#list [data-id]').map(e => e.dataset.id);
  const cur = ids.indexOf(S.sel);
  selectIndex(cur < 0 ? (d > 0 ? 0 : ids.length - 1) : cur + d);
}
let lastFocus = null;
function openDlg(d) { if (d.open) return; lastFocus = document.activeElement; d.showModal(); }
function fillDetail(s, keepScroll) {
  const dlg = $('#dlg-detail'), body = $('#detail-body'), top = body.scrollTop;
  dlg.dataset.id = s.id; dlg.dataset.sig = sigOf(s);
  $('#detail-title').innerHTML = tagH(s) + '<span>' + WORD[s.st] + '</span><span>' + esc(s.name) + '</span><span class="rg">' + esc(s.r) + '</span>' +
    '<span class="dim">' + esc(s.g) + '</span>';
  body.innerHTML = detailHTML(s); body.scrollTop = keepScroll ? top : 0;
  bindChart($('#chart-detail'));
}
function openDetail(id) {
  const s = BYID[id]; if (!s) return;
  if ($('#list [data-id="' + id + '"]')) { S.sel = id; applySel(); }
  fillDetail(s, false);
  openDlg($('#dlg-detail')); updateLive();
}
$$('#screen-probe dialog').forEach(d => {
  d.addEventListener('click', e => { if (e.target === d) d.close(); });
  d.addEventListener('close', () => {
    const t = (lastFocus && lastFocus.isConnected && !lastFocus.closest('[hidden]')) ? lastFocus
      : (S.sel && $('#list [data-open="' + S.sel + '"]')) || (S.screen === 'probe' ? $('#q') : null);
    if (t) t.focus();
  });
});

/* 状态行 */
let sayT = 0;
function say(msg) { const el = $('#say'); el.textContent = msg; clearTimeout(sayT); sayT = setTimeout(() => { el.textContent = ''; }, 4000); }

/* 筛选 / 排序 / 视图 */
function setOpt(k, v) {
  if (k === 'sort' && !SORTS[v]) return;
  if (k === 'status' && !STATS[v]) return;
  if (k === 'view' && v !== 'table' && v !== 'cards') return;
  S[k] = v;
  keepFocus(() => { renderToolbar(); renderList(); });
  if (k === 'view') { pref.set('view', v); say('视图：' + (v === 'table' ? '表格' : '卡片')); }
  if (k === 'sort') say('排序：' + SORTS[v] + (v === 'group' ? '' : '（从高到低）'));
  if (k === 'region') say('地区：' + (v === 'all' ? '全部' : regionName(v)));
  if (k === 'status') say('状态：' + STATS[v]);
}
function clearFilters() {
  S.q = ''; S.region = 'all'; S.status = 'all'; $('#q').value = '';
  renderToolbar(); renderList(); say('已清除搜索和筛选');
}
function setPhosphor(v, quiet) {
  S.phosphor = v; document.documentElement.dataset.phosphor = v; pref.set('ph', v);
  $('#btn-ph').textContent = '[磷光:' + (v === 'green' ? '绿' : '琥珀') + ']';
  if (!quiet) say('磷光：' + (v === 'green' ? '绿' : '琥珀'));
}
function setCrt(on, quiet) {
  S.crt = on; document.documentElement.dataset.crt = on ? 'on' : 'off'; pref.set('crt', on ? 'on' : 'off');
  $('#btn-crt').textContent = '[CRT:' + (on ? '开' : '关') + ']';
  if (!quiet) say('CRT 效果：' + (on ? '开' : '关'));
}
async function lock() {
  closeStream(); clearInterval(dataTimer); bootTok++;
  toLogin('default');
  await api('POST', '/api/probe/logout');
}
function doFk(k) {
  const od = $('#screen-probe dialog[open]');
  if (od) {
    if ((k === 'F1' && od.id === 'dlg-help') || (k === 'F4' && od.id === 'dlg-filter')) od.close();
    else if (k === 'F6') setPhosphor(S.phosphor === 'green' ? 'amber' : 'green');
    return;
  }
  switch (k) {
    case 'F1': openDlg($('#dlg-help')); break;
    case 'F2': setOpt('view', S.view === 'table' ? 'cards' : 'table'); break;
    case 'F3': { const q = $('#q'); q.focus(); q.select(); q.scrollIntoView({ block: 'center' }); break; }
    case 'F4': openDlg($('#dlg-filter')); break;
    case 'F5': { const ks = Object.keys(SORTS); setOpt('sort', ks[(ks.indexOf(S.sort) + 1) % ks.length]); break; }
    case 'F6': setPhosphor(S.phosphor === 'green' ? 'amber' : 'green'); break;
    case 'F9': lock(); break;
  }
}

/* 探针主页事件 */
$('#screen-probe').addEventListener('click', e => {
  const t = e.target;
  const cl = t.closest('[data-close]'); if (cl) { cl.closest('dialog').close(); return; }
  const fk = t.closest('[data-fk]'); if (fk) { doFk(fk.dataset.fk); return; }
  const st = t.closest('[data-set]'); if (st) { const i = st.dataset.set.indexOf(':'); setOpt(st.dataset.set.slice(0, i), st.dataset.set.slice(i + 1)); return; }
  if (t.closest('[data-clear]') || t.closest('#flt-clear')) { clearFilters(); return; }
  const op = t.closest('[data-open]'); if (op) { openDetail(op.dataset.open); return; }
  const row = t.closest('#list [data-id]'); if (row) openDetail(row.dataset.id);
});
$('#sort').addEventListener('change', e => setOpt('sort', e.target.value));
$('#q').addEventListener('input', e => { S.q = e.target.value; renderList(); });
$('#chart-target').addEventListener('change', e => { S.chartTarget = e.target.value; const box = $('#chart-main'); box.innerHTML = chartHTML(S.chartTarget); bindChart(box); });
$('#btn-ph').addEventListener('click', () => setPhosphor(S.phosphor === 'green' ? 'amber' : 'green'));
$('#btn-crt').addEventListener('click', () => setCrt(!S.crt));
$('#btn-lock').addEventListener('click', lock);

document.addEventListener('keydown', e => {
  if (S.screen === 'login') { if (e.key === 'F6') { e.preventDefault(); setPhosphor(S.phosphor === 'green' ? 'amber' : 'green', true); } return; }
  if (S.screen !== 'probe') return;
  if (/^F(1|2|3|4|5|6|9)$/.test(e.key)) {
    e.preventDefault();
    if (S.mode === 'loading') { if (e.key === 'F6') setPhosphor(S.phosphor === 'green' ? 'amber' : 'green', true); if (e.key === 'F9') lock(); return; }
    doFk(e.key); return;
  }
  if (e.ctrlKey || e.metaKey || e.altKey || S.mode === 'loading') return;
  if ($('#screen-probe dialog[open]')) return;
  const ae = document.activeElement;
  if (ae && /^(INPUT|SELECT|TEXTAREA)$/.test(ae.tagName)) {
    if (ae.id === 'q' && e.key === 'Escape') { e.preventDefault(); if (S.q) { S.q = ''; ae.value = ''; renderList(); } ae.blur(); }
    else if (ae.id === 'q' && e.key === 'Enter') { e.preventDefault(); selectIndex(0); }
    return;
  }
  switch (e.key) {
    case '/': e.preventDefault(); $('#q').focus(); $('#q').select(); break;
    case 'j': case 'ArrowDown': e.preventDefault(); move(1); break;
    case 'k': case 'ArrowUp': e.preventDefault(); move(-1); break;
    case 'Enter':
      if (S.sel && (!ae || ae === document.body || ae.classList.contains('chart-plot'))) { e.preventDefault(); openDetail(S.sel); }
      break;
    case 'Escape':
      if (S.q || S.region !== 'all' || S.status !== 'all') clearFilters();
      break;
  }
});

/* ---------------- 密码页 ---------------- */
function fmtLeft(sec) { return pad2(Math.floor(sec / 60)) + ':' + pad2(sec % 60); }
function mirror() {
  const v = $('#pw').value;
  $('#pw-mirror').textContent = S.showPw ? v : '*'.repeat(v.length);
}
function renderLogin(extra) {
  const st = S.login, log = $('#login-log'), form = $('#login-form'), foot = $('#login-foot');
  const off = st === 'off', lim = st === 'limited', busy = st === 'busy';
  const conn = '<span class="dim">已连接 ' + esc(HOST) + ' · 等待认证</span>';
  let lines = [];
  if (st === 'checking') lines = ['<span class="dim">正在连接 ' + esc(HOST) + ' <i class="cur" aria-hidden="true"></i></span>'];
  if (st === 'default') lines = [conn];
  if (busy) lines = [conn, '正在验证访问密码 <i class="cur" aria-hidden="true"></i>'];
  if (st === 'error') lines = [conn, '<span class="st st-fail">[FAIL]</span> <span class="hi">认证失败：密码不正确</span>', '还可以再试 ' + Math.max(1, S.tries) + ' 次。'];
  if (lim) lines = ['<span class="st st-warn">[WAIT]</span> <span class="hi">尝试次数过多，请稍后再试</span>'];
  if (off) lines = ['<span class="st st-off">[ OFF ]</span> <span class="hi">探针未开启</span>', '管理员还没有设置访问密码，或者已经把探针关掉了。', '<span class="dim">开启后刷新这个页面，就会出现密码输入。</span>'];
  if (st === 'neterr') lines = ['<span class="st st-fail">[FAIL]</span> <span class="hi">连不上面板</span>', '请检查网络，稍后会自动再试。'];
  if (extra) lines.push(extra);
  log.innerHTML = lines.map(l => '<p>' + l + '</p>').join('');
  const noForm = off || st === 'checking' || st === 'neterr', dis = lim || busy;
  form.hidden = noForm;
  $('#pw').disabled = dis; $('#btn-enter').disabled = dis; $('#pw-toggle').disabled = dis; $('#remember').disabled = dis;
  $('#pw-field').classList.toggle('is-off', lim);
  foot.hidden = noForm;
  foot.innerHTML = lim ? '剩余 <span class="hi">' + fmtLeft(S.limitLeft) + '</span> · 时间到了会自动恢复输入。' : '密码由管理员提供。输错 5 次会暂停 5 分钟。';
  if (lim || off) { $('#pw').value = ''; mirror(); }
}
function setLogin(state, extra) { S.login = state; renderLogin(extra); }
function toLogin(state, extra) {
  closeStream(); clearInterval(dataTimer); bootTok++;
  go('login'); setLogin(state, extra);
  if (state === 'default' || state === 'error') $('#pw').focus({ preventScroll: true });
}
function limited(sec) { S.limitLeft = Math.max(1, sec | 0); setLogin('limited'); }
async function submitLogin() {
  if (S.login === 'limited' || S.login === 'off' || S.login === 'busy') return;
  const pw = $('#pw'), v = pw.value;
  if (!v) { renderLogin('<span class="hi">请先输入访问密码。</span>'); pw.focus(); return; }
  setLogin('busy');
  const r = await api('POST', '/api/probe/login', { password: v, remember: $('#remember').checked });
  pw.value = ''; mirror();
  if (r.ok) { S.tries = 0; S.login = 'default'; enterProbe(); return; }
  if (r.status === 401) { S.tries = r.data.left || 1; setLogin('error'); pw.focus(); return; }
  if (r.status === 429) { limited(r.data.retry_after || 300); return; }
  if (r.status === 403 && r.data.off) { setLogin('off'); return; }
  setLogin('default', '<span class="hi">' + (r.status ? esc(r.data.error || '面板暂时出错，请稍后再试。') : '连不上面板，请检查网络后再试。') + '</span>'); pw.focus();
}
$('#pw').addEventListener('input', mirror);
$('#pw').addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); submitLogin(); } });
$('#btn-enter').addEventListener('click', submitLogin);
$('#pw-toggle').addEventListener('click', () => {
  S.showPw = !S.showPw;
  const b = $('#pw-toggle'); b.setAttribute('aria-pressed', String(S.showPw)); b.textContent = S.showPw ? '[隐藏]' : '[显示]';
  mirror(); $('#pw').focus();
});

/* ---------------- 界面切换 ---------------- */
function go(screen) {
  $$('dialog[open]').forEach(d => d.close());
  S.screen = screen;
  ['login', 'probe'].forEach(n => { $('#screen-' + n).hidden = n !== screen; });
  window.scrollTo(0, 0);
}

/* ---------------- 每秒一次：倒计时、断线计时 ---------------- */
setInterval(() => {
  if (S.screen === 'login') {
    if (S.login !== 'limited') return;
    S.limitLeft--;
    if (S.limitLeft <= 0) { setLogin('default'); $('#pw').focus({ preventScroll: true }); }
    else $('#login-foot').innerHTML = '剩余 <span class="hi">' + fmtLeft(S.limitLeft) + '</span> · 时间到了会自动恢复输入。';
    return;
  }
  if (S.screen !== 'probe' || S.mode === 'loading') return;
  const idle = Math.floor((Date.now() - lastFrameAt) / 1000);
  if (idle >= 4) { S.mode = 'lost'; S.staleSec = idle; renderLiveState(); }
}, 1000);

/* ---------------- 启动 ---------------- */
async function start() {
  $('#probe-host').textContent = HOST + '/probe';
  setPhosphor(S.phosphor, true); setCrt(S.crt, true);
  go('login'); setLogin('checking');
  for (;;) {
    const r = await api('GET', '/api/probe/state');
    if (r.ok) {
      if (!r.data.enabled) setLogin('off');
      else if (r.data.authed) enterProbe();
      else if (r.data.retry_after > 0) limited(r.data.retry_after);
      else { setLogin('default'); $('#pw').focus({ preventScroll: true }); }
      return;
    }
    setLogin('neterr');
    await new Promise(res => setTimeout(res, 5000));
  }
}
start();
})();
