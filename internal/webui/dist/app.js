/* notify-hub 控制台 · 原生 JS，无构建步骤 */
'use strict';

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
// 图标统一带 .i 兜底尺寸：外部雪碧图 <use> 不含宽高，
// 裸 svg 会被当作 300×150 的替换元素，撑爆父级（曾导致侧边栏用户区变形）。
const icon = (id, cls = '') => `<svg class="i${cls ? ' ' + cls : ''}" aria-hidden="true"><use href="/assets/icons.svg#${id}"/></svg>`;
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

const state = {
  me: null,
  range: 'today',
  channels: [],
  groups: [],
  fallback: null,
  settings: null,
  logs: { items: [], total: 0, page: 1, page_size: 50 },
  filters: { q: '', type: '', tab: '', logRange: 'today', logTarget: '', logStatus: '', logKind: '', logQ: '' },
  audit: { object_type: '', actor: '', range: '7d' },
  editingChannel: null,
  editingGroup: null,
  currentLog: null,
};

/* ---------------- 基础工具 ---------------- */

function csrf() {
  const m = document.cookie.match(/(?:^|;\s*)nh_csrf=([^;]+)/);
  return m ? decodeURIComponent(m[1]) : '';
}

async function api(path, opts = {}) {
  const method = opts.method || 'GET';
  const headers = { 'Content-Type': 'application/json' };
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf();
  const res = await fetch('/admin/api' + path, {
    method, headers, credentials: 'same-origin',
    body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
  });
  let data = null;
  try { data = await res.json(); } catch (_) { /* ignore */ }
  if (res.status === 401) {
    if (state.me) { state.me = null; renderLogin(); }
    throw new Error('登录已失效');
  }
  if (!res.ok || !data || data.ok === false) {
    throw new Error((data && data.error) || `HTTP ${res.status}`);
  }
  return data.data;
}

function toast(msg, kind = 'ok') {
  const box = $('#toasts');
  const el = document.createElement('div');
  el.className = 'toast';
  el.innerHTML = `<span class="dot dot--${kind === 'err' ? 'err' : kind === 'warn' ? 'warn' : 'ok'}"></span><span>${esc(msg)}</span>`;
  box.appendChild(el);
  requestAnimationFrame(() => el.classList.add('on'));
  setTimeout(() => { el.classList.add('out'); setTimeout(() => el.remove(), 220); }, 3600);
}

function fmtTime(ts, withSec = true) {
  if (!ts) return '—';
  const d = new Date(ts * 1000);
  const p = (n) => String(n).padStart(2, '0');
  const base = `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
  return withSec ? `${base}:${p(d.getSeconds())}` : base;
}
function fmtFull(ts) {
  if (!ts) return '—';
  const d = new Date(ts * 1000);
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}
function relTime(ts) {
  if (!ts) return '从未';
  const s = Math.floor(Date.now() / 1000) - ts;
  if (s < 60) return '刚刚';
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`;
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`;
  if (s < 86400 * 2) return `昨天 ${fmtTime(ts).slice(6)}`;
  return `${Math.floor(s / 86400)} 天前`;
}
function fmtDur(ms) {
  if (ms === undefined || ms === null) return '—';
  if (ms < 1000) return `${ms} ms`;
  return `${(ms / 1000).toFixed(1)} s`;
}
function fmtNum(n) { return Number(n || 0).toLocaleString('zh-CN'); }

const TYPE_LABEL = { qq_bot: 'QQ 机器人' };
const TYPE_BADGE = { qq_bot: ['QQ', 'tbadge--qq'] };
function typeLabel(t) { return TYPE_LABEL[t] || t; }
function typeBadge(t, small = false) {
  const v = TYPE_BADGE[t] || [String(t).slice(0, 2), ''];
  return `<span class="tbadge ${small ? 'tbadge--sm' : ''} ${v[1]}">${esc(v[0])}</span>`;
}

const MSG_STATUS = {
  succeeded: ['成功', 'ok'],
  fallback_succeeded: ['兜底成功', 'warn'],
  partial_failed: ['部分失败', 'warn'],
  failed: ['全部失败', 'err'],
  rejected: ['被抑制', 'idle'],
  pending: ['投递中', 'info'],
  delivering: ['投递中', 'info'],
};
function msgStatus(st) {
  const v = MSG_STATUS[st] || [st, 'idle'];
  return `<span class="st st--${v[1]}"><i></i>${v[0]}</span>`;
}

function channelHealth(c) {
  if (!c.enabled) return `<span class="st st--idle"><i></i>已禁用</span>`;
  if (c.status === 'ok') return `<span class="st st--ok"><i></i>正常</span>`;
  if (c.status === 'inactive') return `<span class="st st--idle"><i></i>未激活</span>`;
  return `<span class="st st--err"><i></i>异常</span>`;
}

function rateText(s) { return Number(s || 0).toFixed(2).replace(/\.00$/, '') + '%'; }

/* ---------------- 启动 / 登录 / 初始化 ---------------- */

async function boot() {
  let b;
  try {
    b = await fetch('/admin/api/bootstrap', { credentials: 'same-origin' }).then((r) => r.json()).then((d) => d.data);
  } catch (e) {
    $('#root').innerHTML = `<div style="padding:60px;text-align:center">服务不可达：${esc(e.message)}</div>`;
    return;
  }
  if (!b.setup_done) return renderSetup(b);
  try {
    const res = await fetch('/admin/api/me', { credentials: 'same-origin' });
    if (!res.ok) throw new Error('unauth');
    const data = await res.json();
    state.me = data.data;
    renderShell();
    navigate(location.hash || '#/dashboard');
  } catch (_) {
    renderLogin(b);
  }
}

function loginArt() {
  return `<div class="login-art">
    <svg class="grain" viewBox="0 0 600 900" preserveAspectRatio="xMidYMid slice" aria-hidden="true">
      <defs><radialGradient id="gl" cx="30%" cy="20%" r="80%"><stop offset="0" stop-color="#2A3FE0" stop-opacity=".42"/><stop offset="1" stop-color="#2A3FE0" stop-opacity="0"/></radialGradient></defs>
      <rect width="600" height="900" fill="url(#gl)"/>
      <g stroke="#fff" stroke-opacity=".09" stroke-width="1"><path d="M0 150h600M0 300h600M0 450h600M0 600h600M0 750h600"/><path d="M100 0v900M250 0v900M400 0v900M550 0v900"/></g>
      <g fill="none" stroke="#fff" stroke-opacity=".28" stroke-width="1.2"><path d="M120 560 250 470 380 520 500 400"/><circle cx="120" cy="560" r="4" fill="#fff" fill-opacity=".7"/><circle cx="250" cy="470" r="4" fill="#fff" fill-opacity=".7"/><circle cx="380" cy="520" r="4" fill="#fff" fill-opacity=".7"/><circle cx="500" cy="400" r="4" fill="#fff" fill-opacity=".7"/></g>
    </svg>
    <div class="brand"><span class="sb-mark">${icon('i-home')}</span><span style="font-weight:600;letter-spacing:-.015em">notify-hub</span></div>
    <div><h1>一条 Webhook，<em>送到所有 IM</em>。</h1><p>统一的自托管通知网关。一个端点、一份凭据，投递结果可回溯。</p></div>
    <div class="foot"><span>单二进制</span><span>无外部依赖</span><span>SQLite WAL</span></div>
  </div>`;
}

function renderLogin(b = {}) {
  document.body.classList.remove('ready');
  $('#root').innerHTML = `<div class="login on">
    ${loginArt()}
    <div class="login-form">
      <div class="login-box">
        <h2 class="lg-title">登录控制台</h2>
        <p class="lg-sub">该实例只有密码，没有用户名。</p>
        <form id="login-form" novalidate>
          <div class="f"><label for="lg-pw">管理密码</label>
            <input class="input" id="lg-pw" type="password" placeholder="输入管理密码" autocomplete="current-password"></div>
          <button class="btn btn-primary" type="submit" style="width:100%">登录</button>
        </form>
        <div class="err-msg" id="lg-err" style="display:none;margin-top:10px"></div>
        <div class="meta" style="margin-top:18px"><span>忘记密码？在服务器执行 <span class="mono" style="font-size:11px">notify-hub reset-password</span></span></div>
        <div class="meta" style="margin-top:8px"><span>${esc(b.version || '')} · ${esc(b.timezone || '')}</span></div>
      </div>
    </div>
  </div>`;
  $('#login-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const btn = e.target.querySelector('button');
    const err = $('#lg-err');
    err.style.display = 'none';
    btn.disabled = true;
    try {
      await api('/login', { method: 'POST', body: { password: $('#lg-pw').value } });
      await boot();
    } catch (ex) {
      err.textContent = ex.message;
      err.style.display = 'flex';
      btn.disabled = false;
    }
  });
  setTimeout(() => $('#lg-pw') && $('#lg-pw').focus(), 60);
}

function renderSetup(b = {}) {
  document.body.classList.remove('ready');
  $('#root').innerHTML = `<div class="login on">
    ${loginArt()}
    <div class="login-form">
      <div class="login-box">
        <h2 class="lg-title">首次启动设置</h2>
        <p class="lg-sub">使用启动时打印的一次性 Setup Token 完成初始化。</p>
        <form id="setup-form" novalidate>
          <div class="f"><label for="st-token">Setup Token</label>
            <input class="input mono" id="st-token" placeholder="st_…" autocomplete="off" style="font-size:12px">
            <span class="hint">见 <span class="mono" style="font-size:11px">data/setup_token.txt</span> 或启动日志。</span></div>
          <div class="f"><label for="st-pw">设置管理密码</label>
            <input class="input" id="st-pw" type="password" placeholder="至少 12 位，需含字母与数字" autocomplete="new-password"></div>
          <div class="f"><label for="st-pw2">确认密码</label>
            <input class="input" id="st-pw2" type="password" autocomplete="new-password"></div>
          <button class="btn btn-primary" type="submit" style="width:100%">完成初始化并登录</button>
        </form>
        <div class="err-msg" id="st-err" style="display:none;margin-top:10px"></div>
        <div class="meta" style="margin-top:18px"><span>${esc(b.version || '')}</span></div>
      </div>
    </div>
  </div>`;
  $('#setup-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const err = $('#st-err');
    err.style.display = 'none';
    const pw = $('#st-pw').value;
    if (pw !== $('#st-pw2').value) { err.textContent = '两次输入的密码不一致'; err.style.display = 'flex'; return; }
    try {
      await api('/setup', { method: 'POST', body: { token: $('#st-token').value.trim(), password: pw } });
      await boot();
    } catch (ex) { err.textContent = ex.message; err.style.display = 'flex'; }
  });
}

/* ---------------- 外壳 ---------------- */

const NAV = [
  { group: '工作台', items: [{ k: 'dashboard', t: '概览', i: 'i-home' }] },
  { group: '投递', items: [
    { k: 'channels', t: '通道', i: 'i-plug', count: 'channels' },
    { k: 'groups', t: '分组', i: 'i-layers', count: 'groups' },
    { k: 'fallback', t: '兜底通道', i: 'i-shield', dot: true },
    { k: 'logs', t: '投递日志', i: 'i-list' },
  ] },
  { group: '配置', items: [
    { k: 'token', t: '调用 Token', i: 'i-key' },
    { k: 'settings', t: '系统设置', i: 'i-sliders' },
    { k: 'audit', t: '审计日志', i: 'i-history' },
  ] },
  { group: '参考', items: [{ k: 'docs', t: '接入指南', i: 'i-book' }] },
];

function renderShell() {
  const navHTML = NAV.map((g) => `<div class="nav-group"><div class="nav-group-t">${g.group}</div>
    ${g.items.map((it) => `<button class="nav-item" data-nav="${it.k}">${icon(it.i)}
      ${it.t}${it.count ? `<span class="count" data-count="${it.count}">0</span>` : ''}
      ${it.dot ? '<span class="dot-red" id="fb-dot" style="display:none"></span>' : ''}</button>`).join('')}
  </div>`).join('');

  $('#root').innerHTML = `<div class="app">
    <aside class="sb">
      <div class="sb-brand"><span class="sb-mark">${icon('i-home')}</span>
        <span class="sb-name">notify-hub</span><span class="sb-ver">${esc(state.me.version || '')}</span></div>
      <nav class="nav">${navHTML}</nav>
      <div class="sb-foot">
        <div class="sb-health"><span class="dot dot--ok dot--pulse" id="health-dot"></span><span id="health-text">服务正常</span></div>
        <div class="sb-user"><span class="avatar">管</span>
          <span class="who"><b>管理员</b><span>单用户实例</span></span>
          <button class="out" id="logout" title="退出登录">${icon('i-logout')}</button></div>
      </div>
    </aside>
    <div class="main"><div id="view"></div></div>
  </div>`;
  $('#logout').addEventListener('click', async () => {
    try { await api('/logout', { method: 'POST' }); } catch (_) {}
    state.me = null;
    renderLogin();
  });
  $$('[data-nav]').forEach((b) => b.addEventListener('click', () => { location.hash = '#/' + b.dataset.nav; }));
  refreshShellMeta();
}

async function refreshShellMeta() {
  try {
    const [ch, gr, fb, h] = await Promise.all([api('/channels'), api('/groups'), api('/fallback'), api('/health')]);
    state.channels = ch.channels;
    state.groups = gr.groups;
    state.fallback = fb;
    const c1 = $('[data-count="channels"]'), c2 = $('[data-count="groups"]');
    if (c1) c1.textContent = ch.channels.length;
    if (c2) c2.textContent = gr.groups.length;
    const dot = $('#fb-dot');
    if (dot) dot.style.display = fb.probe_last_status === 'failed' ? '' : 'none';
    const ht = $('#health-text');
    if (ht) {
      const days = Math.floor(h.uptime_s / 86400), hrs = Math.floor((h.uptime_s % 86400) / 3600);
      ht.textContent = `服务正常 · 已运行 ${days > 0 ? days + ' 天 ' : ''}${hrs} 小时`;
    }
    const hd = $('#health-dot');
    if (hd) hd.className = 'dot ' + (h.db_ok ? 'dot--ok dot--pulse' : 'dot--err');
  } catch (_) { /* ignore */ }
}

const VIEWS = {
  dashboard: viewDashboard, channels: viewChannels, groups: viewGroups, fallback: viewFallback,
  logs: viewLogs, token: viewToken, settings: viewSettings, audit: viewAudit, docs: viewDocs,
};

async function navigate(hash) {
  const key = (hash || '#/dashboard').replace(/^#\//, '').split('?')[0] || 'dashboard';
  const fn = VIEWS[key] || viewDashboard;
  $$('[data-nav]').forEach((b) => b.classList.toggle('on', b.dataset.nav === key));
  const host = $('#view');
  if (!host) return;
  host.innerHTML = `<section class="view on"><div class="content"><div class="wrap" style="padding-top:40px">
    <div class="hint">加载中…</div></div></div></section>`;
  try {
    await fn(host);
  } catch (e) {
    console.error('[notify-hub] 页面渲染失败:', key, e);
    host.innerHTML = `<section class="view on"><div class="content"><div class="wrap" style="padding-top:40px">
      <div class="notice notice--err">${icon('i-alert')}<div>${esc(e.message)}</div></div></div></div></section>`;
  }
}

window.addEventListener('hashchange', () => navigate(location.hash));
document.addEventListener('DOMContentLoaded', boot);

/* ---------------- 概览 ---------------- */

function pageHead({ eyebrow, title, sub, actions = '' }) {
  return `<div class="page-head"><div class="wrap page-head-in">
    <div><div class="page-eyebrow">${eyebrow}</div><h1 class="page-title">${title}</h1>
    ${sub ? `<p class="page-sub">${sub}</p>` : ''}</div>
    <div class="page-act">${actions}</div></div></div>`;
}

function spark(points, color) {
  if (!points.length) return '';
  const max = Math.max(...points, 1);
  const step = 87 / Math.max(points.length - 1, 1);
  const d = points.map((v, i) => `${i === 0 ? 'M' : 'L'}${(1 + i * step).toFixed(1)} ${(28 - (v / max) * 22).toFixed(1)}`).join(' ');
  return `<svg class="kpi-spark" viewBox="0 0 88 32" fill="none"><path d="${d}" stroke="${color}" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
}

function lineChart(trend) {
  const W = 720, H = 190, padL = 30, padR = 12, padT = 14, padB = 24;
  const pts = trend.length ? trend : [];
  if (!pts.length) return `<div class="hint" style="padding:28px 0;text-align:center">该区间还没有投递记录</div>`;
  const max = Math.max(...pts.map((p) => p.succeeded + p.partial + p.failed + p.fallback), 1);
  const x = (i) => padL + (i * (W - padL - padR)) / Math.max(pts.length - 1, 1);
  const y = (v) => padT + (H - padT - padB) * (1 - v / max);
  const path = (key) => pts.map((p, i) => `${i === 0 ? 'M' : 'L'}${x(i).toFixed(1)} ${y(p[key]).toFixed(1)}`).join(' ');
  const area = `${path('succeeded')} L${x(pts.length - 1)} ${y(0)} L${x(0)} ${y(0)} Z`;
  const bars = pts.map((p, i) => {
    const total = p.succeeded + p.partial + p.failed + p.fallback;
    if (!total) return '';
    const bw = Math.max(3, Math.min(14, (W - padL - padR) / pts.length - 4));
    const h = ((H - padT - padB) * total) / max;
    return `<rect x="${x(i) - bw / 2}" y="${y(total)}" width="${bw}" height="${h}" rx="2" fill="#1A1513" opacity=".07"/>`;
  }).join('');
  const grid = [0, 0.25, 0.5, 0.75, 1].map((f) => {
    const gy = padT + (H - padT - padB) * f;
    return `<line x1="${padL}" y1="${gy}" x2="${W - padR}" y2="${gy}" stroke="#DED6CD"/><text x="4" y="${gy + 3}" font-size="9" fill="#7A7069">${Math.round(max * (1 - f))}</text>`;
  }).join('');
  const labels = pts.map((p, i) => (pts.length > 12 && i % Math.ceil(pts.length / 6) !== 0)
    ? '' : `<text x="${x(i)}" y="${H - 6}" font-size="9.5" fill="#7A7069" text-anchor="middle">${esc(p.label)}</text>`).join('');
  return `<svg viewBox="0 0 ${W} ${H}" style="width:100%;height:200px;overflow:visible">
    ${grid}${bars}
    <path d="${area}" fill="#0A7A56" opacity=".06"/>
    <path d="${path('failed')}" fill="none" stroke="#B93020" stroke-width="1.4" stroke-dasharray="3 3"/>
    <path d="${path('succeeded')}" fill="none" stroke="#1A1513" stroke-width="1.8" stroke-linejoin="round"/>
    ${labels}</svg>`;
}

async function viewDashboard(host) {
  const d = await api('/overview?range=' + state.range);
  const c = d.current, p = d.previous;
  const delta = (a, b) => {
    if (!b) return '';
    const diff = ((a - b) / b) * 100;
    const up = diff >= 0;
    return `<span class="delta ${up ? 'up' : 'down'}">${up ? '▲' : '▼'} ${Math.abs(diff).toFixed(1)}%</span><span>较上一周期 ${fmtNum(b)}</span>`;
  };
  const fb = d.fallback || {};
  const fbFailed = fb.probe_last_status === 'failed';
  const warn = fbFailed ? `<div class="notice notice--warn" style="margin-bottom:14px">
      ${icon('i-shield-alert')}<div><b>兜底通道自检失败。</b>${esc(fb.name || '')} 最近一次自检返回失败，兜底此刻不可信。</div>
      <a href="#/fallback" class="act">前往处理</a></div>` : '';

  const trend = d.trend || [];
  const top = d.top_failures || [];
  const topMax = Math.max(...top.map((t) => t.count), 1);
  const chans = d.channels || [];

  host.innerHTML = `<section class="view on">
    ${pageHead({
      eyebrow: `${new Date().toLocaleDateString('zh-CN', { year: 'numeric', month: 'long', day: 'numeric', weekday: 'long' })} · ${esc(state.me.timezone)}`,
      title: '概览', sub: '今日投递健康度、通道状态与兜底可用性。指标与投递日志同源，口径一致。',
      actions: `<div class="seg" id="dash-range">
          <button data-r="today" class="${state.range === 'today' ? 'on' : ''}">今天</button>
          <button data-r="7d" class="${state.range === '7d' ? 'on' : ''}">近 7 天</button>
          <button data-r="30d" class="${state.range === '30d' ? 'on' : ''}">近 30 天</button></div>
        <button class="btn btn-line" id="dash-refresh">${icon('i-refresh')}刷新</button>`,
    })}
    <div class="content"><div class="wrap">
      ${warn}
      <div class="grid g4">
        <div class="card kpi"><div class="kpi-t">${icon('i-send')}投递消息</div>
          <div class="kpi-v num">${fmtNum(c.messages)}<small>条</small></div>
          <div class="kpi-m">${delta(c.messages, p.messages) || '<span>统计排除自检与被抑制</span>'}</div>
          ${spark(trend.map((t) => t.succeeded), '#0A7A56')}</div>
        <div class="card kpi"><div class="kpi-t">${icon('i-check')}投递成功率</div>
          <div class="kpi-v num">${(Number(c.success_rate) || 0).toFixed(2)}<small>%</small></div>
          <div class="kpi-m"><span>失败 ${c.delivery_failed} · 跳过 ${c.delivery_skipped}</span></div>
          ${spark(trend.map((t) => t.failed), '#B93020')}</div>
        <div class="card kpi"><div class="kpi-t">${icon('i-clock')}投递耗时</div>
          <div class="kpi-v num">${c.p50_ms}<small>ms · P50</small></div>
          <div class="kpi-m"><span>P95 <b class="num" style="color:var(--ink-2)">${c.p95_ms} ms</b></span></div></div>
        <div class="card kpi"><div class="kpi-t">${icon('i-shield')}兜底触发</div>
          <div class="kpi-v num">${c.fallback_triggers}<small>次</small></div>
          <div class="kpi-m"><span>${fb.name ? esc(fb.name) : '未设置兜底通道'}</span></div>
          <div style="position:absolute;right:14px;bottom:12px">${fbFailed
            ? '<span class="st st--warn"><i></i>待修复</span>'
            : fb.name ? '<span class="st st--ok"><i></i>已配置</span>' : '<span class="st st--idle"><i></i>未设置</span>'}</div></div>
      </div>

      <div class="split" style="margin-top:14px">
        <div class="card"><div class="card-head"><h3>投递趋势</h3>
          <span class="sub">${state.range === 'today' ? '按小时聚合' : '按天聚合'}</span>
          <div class="r"><div class="chart-legend">
            <span class="k"><span class="sw-line" style="background:#1A1513"></span>成功</span>
            <span class="k"><span class="sw-line" style="background:#B93020"></span>失败</span>
            <span class="k"><span class="sw-line" style="background:#8A5610;height:0;border-top:2px dashed #8A5610"></span>兜底</span>
          </div></div></div>
          <div class="card-body" style="padding-bottom:6px">${lineChart(trend)}</div>
          <div class="card-foot" style="display:flex;gap:18px"><span>消息 ${fmtNum(c.messages)} 条 · 投递尝试 ${fmtNum(c.deliveries)} 次</span>
            <span style="margin-left:auto"><a href="#/logs">查看日志 →</a></span></div></div>

        <div class="stack">
          <div class="card"><div class="card-head"><h3>兜底通道</h3>
            <div class="r">${fb.name ? (fbFailed ? '<span class="st st--warn"><i></i>自检失败</span>' : '<span class="st st--ok"><i></i>可用</span>') : '<span class="st st--idle"><i></i>未设置</span>'}</div></div>
            <div class="card-body" style="padding:14px 16px">
              <div class="inline" style="gap:10px">${fb.name ? typeBadge(fb.type) : '<span class="tbadge">—</span>'}
                <div style="flex:1;min-width:0"><b style="font-size:13px;font-weight:600">${esc(fb.name || '未配置')}</b>
                <div style="font-size:11.5px;color:var(--ink-3)">${fb.name ? typeLabel(fb.type) + ' · ' + (fb.probe_enabled ? '定时自检已开启' : '自检未开启') : '建议配置一个能主动推送的通道'}</div></div></div>
              <div class="inline" style="gap:8px;margin-top:12px">
                <button class="btn btn-line btn-sm" id="dash-probe" style="flex:1;justify-content:center" ${fb.name ? '' : 'disabled'}>${icon('i-play')}立即自检</button>
                <a class="btn btn-quiet btn-sm" href="#/fallback" style="flex:1;justify-content:center">设置</a></div>
            </div></div>

          <div class="card"><div class="card-head"><h3>失败 Top 3</h3><span class="sub">${state.range === 'today' ? '今天' : '所选区间'}</span></div>
            <div class="card-body" style="padding:12px 16px 14px;display:flex;flex-direction:column;gap:12px">
              ${top.length ? top.map((t) => `<div><div class="inline" style="justify-content:space-between;font-size:12px;margin-bottom:5px">
                  <span class="inline" style="gap:6px">${typeBadge(t.channel_type, true)}${esc(t.channel_name)}</span>
                  <span class="num" style="color:var(--ink-2);font-weight:600;font-size:11.5px">${t.count} 次${t.error_code ? ' · ' + esc(t.error_code) : ''}</span></div>
                  <div class="bar"><i class="err" style="width:${Math.max(8, (t.count / topMax) * 100)}%"></i></div></div>`).join('')
                : '<div class="hint">没有失败记录</div>'}
            </div></div>
        </div>
      </div>

      <div class="sec-t"><h2>通道健康</h2><span class="sub">开关修改后 2s 内热加载生效</span>
        <div class="r"><a class="btn btn-quiet btn-sm" href="#/channels">管理通道${icon('i-chev')}</a></div></div>
      <div class="card"><div class="tbl-wrap"><table class="tbl">
        <thead><tr><th style="width:30%">通道</th><th>类型</th><th>状态</th><th>最近成功</th><th>最近错误</th><th class="r">启用</th></tr></thead>
        <tbody>${chans.length ? chans.map((c) => `<tr>
          <td><div class="name">${typeBadge(c.type)}<b>${esc(c.name)}</b></div></td>
          <td class="muted">${typeLabel(c.type)}</td>
          <td>${channelHealth(c)}${c.probe_last_status === 'failed' ? ' <span class="st st--warn"><i></i>自检失败</span>' : ''}</td>
          <td class="muted num">${relTime(c.last_ok_at)}</td>
          <td>${c.last_error ? `<span class="trunc" title="${esc(c.last_error)}">${esc(c.last_error)}</span>` : '<span class="dim">—</span>'}</td>
          <td class="r"><label class="sw"><input type="checkbox" ${c.enabled ? 'checked' : ''} data-toggle="${c.id}"><span class="sw-track"></span></label></td>
        </tr>`).join('') : '<tr><td colspan="6"><div class="hint" style="padding:16px 0">还没有通道，先去 <a href="#/channels">通道管理</a> 创建一个 QQ 机器人。</div></td></tr>'}</tbody>
      </table></div></div>

      <div class="grid g3" style="margin-top:14px">
        <div class="card card-body tight" style="display:flex;align-items:center;gap:10px">
          <span class="tbadge" style="background:var(--ok-tint);color:var(--ok-ink);border-color:var(--ok-line)">DB</span>
          <div><b style="font-size:12.5px;font-weight:600">SQLite WAL · 可读写</b>
          <div style="font-size:11px;color:var(--ink-3)">readyz 正常 · ${(d.db_size || 0) ? (d.db_size / 1048576).toFixed(1) + ' MB' : '—'}</div></div>
          <span class="st st--ok" style="margin-left:auto"><i></i>ok</span></div>
        <div class="card card-body tight" style="display:flex;align-items:center;gap:10px">
          <span class="tbadge" style="background:var(--accent-tint);color:var(--accent-ink);border-color:var(--accent-line)">API</span>
          <div><b style="font-size:12.5px;font-weight:600">全局 QPS ${(d.qps || 0).toFixed(1)} / ${d.qps_limit || 10}</b>
          <div style="font-size:11px;color:var(--ink-3)">最近 1 分钟</div></div>
          <span class="st st--ok" style="margin-left:auto"><i></i>宽松</span></div>
        <div class="card card-body tight" style="display:flex;align-items:center;gap:10px">
          <span class="tbadge">v1</span>
          <div><b style="font-size:12.5px;font-weight:600">notify-hub ${esc(state.me.version)}</b>
          <div style="font-size:11px;color:var(--ink-3)">单实例 · ${esc(state.me.timezone)}</div></div>
          <a href="#/docs" class="st st--plain" style="margin-left:auto;font-size:11.5px">接入 →</a></div>
      </div>
    </div></div></section>`;

  $$('#dash-range button').forEach((b) => b.addEventListener('click', () => { state.range = b.dataset.r; navigate('#/dashboard'); }));
  $('#dash-refresh').addEventListener('click', () => navigate('#/dashboard'));
  $('#dash-probe').addEventListener('click', runProbe);
  $$('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
    try { await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } }); toast('通道状态已更新'); }
    catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
  }));
}

async function runProbe() {
  toast('正在执行自检…', 'warn');
  try {
    const r = await api('/fallback/probe', { method: 'POST' });
    toast(r.status === 'ok' ? '自检成功' : `自检${r.status === 'failed' ? '失败' : '跳过'}：${r.error_msg || r.status}`, r.status === 'ok' ? 'ok' : 'err');
    refreshShellMeta();
    navigate(location.hash || '#/fallback');
  } catch (e) { toast(e.message, 'err'); }
}

/* ---------------- 通道 ---------------- */

async function viewChannels(host) {
  const [ch, gr] = await Promise.all([api('/channels'), api('/groups')]);
  state.channels = ch.channels; state.groups = gr.groups;
  const all = ch.channels;
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: '投递 / 通道', title: '通道管理', sub: '一个通道 = 某个群里的一个机器人。名称与分组共用命名空间，全局唯一。',
      actions: `<button class="btn btn-primary" id="ch-add">${icon('i-plus')}新增通道</button>` })}
    <div class="content"><div class="wrap">
      <div class="card">
        <div class="filters">
          <div class="field field--grow">${icon('i-search')}<input placeholder="搜索通道名称…" id="f-q" value="${esc(state.filters.q)}"></div>
          <div class="field"><select id="f-type"><option value="">全部类型</option><option value="qq_bot">QQ 机器人</option></select></div>
          <div class="seg" id="f-tab">
            <button data-st="" class="${state.filters.tab === '' ? 'on' : ''}">全部 ${all.length}</button>
            <button data-st="ok" class="${state.filters.tab === 'ok' ? 'on' : ''}">正常 ${all.filter((c) => c.enabled && c.status === 'ok').length}</button>
            <button data-st="bad" class="${state.filters.tab === 'bad' ? 'on' : ''}">异常 ${all.filter((c) => c.enabled && c.status !== 'ok').length}</button>
            <button data-st="off" class="${state.filters.tab === 'off' ? 'on' : ''}">已禁用 ${all.filter((c) => !c.enabled).length}</button>
          </div>
        </div>
        <div class="tbl-wrap"><table class="tbl" id="tbl-channels"><thead><tr>
          <th style="width:22%">通道</th><th style="width:10%">类型</th><th style="width:14%">状态</th>
          <th style="width:10%">最近成功</th><th style="width:12%">近 7 日成功率</th><th style="width:13%">最近错误</th>
          <th class="r" style="width:13%">操作</th><th class="r" style="width:6%">启用</th></tr></thead>
          <tbody id="ch-rows"></tbody></table></div>
        <div class="card-foot" style="display:flex;align-items:center;gap:10px">
          <span>共 <b class="num" style="color:var(--ink)">${all.length}</b> 个通道 · ${all.filter((c) => c.enabled).length} 个启用</span>
          <span class="dim">|</span><span>命名空间占用：${all.length} 通道 + ${gr.groups.length} 分组</span>
          <span style="margin-left:auto" class="dim">密钥字段始终打码，留空表示不修改</span></div>
      </div>
      <div class="notice notice--plain" style="margin-top:14px">${icon('i-info')}
        <div><b>健康状态口径：</b>正常 = 最近一次投递成功；异常 = 最近一次因配置或参数失败；未激活 = 从未成功。状态取自真实投递与自检。</div></div>
    </div></div></section>`;

  const render = () => {
    const q = state.filters.q.toLowerCase();
    const tab = state.filters.tab;
    const list = all.filter((c) => {
      if (q && !c.name.toLowerCase().includes(q)) return false;
      if (tab === 'ok' && !(c.enabled && c.status === 'ok')) return false;
      if (tab === 'bad' && !(c.enabled && c.status !== 'ok')) return false;
      if (tab === 'off' && c.enabled) return false;
      return true;
    });
    $('#ch-rows').innerHTML = list.length ? list.map((c) => {
      const total = c.success_7d + c.failed_7d;
      const rate = total ? (c.success_7d / total) * 100 : null;
      return `<tr>
        <td><div class="name">${typeBadge(c.type)}<div style="min-width:0"><b>${esc(c.name)}</b>
          <div class="mono" style="font-size:10.5px;color:var(--ink-4)">${c.is_fallback ? '兜底通道' : c.groups.length ? '属于 ' + c.groups.map((g) => esc(g.name)).join('、') : '未加入分组'}</div></div></div></td>
        <td class="muted">${typeLabel(c.type)}</td>
        <td>${channelHealth(c)}${c.probe_last_status === 'failed' ? ' <span class="st st--warn"><i></i>自检失败</span>' : ''}</td>
        <td class="muted num">${relTime(c.last_ok_at)}</td>
        <td>${rate === null ? '<span class="dim">—</span>' : `<div class="inline" style="gap:7px"><span class="num" style="font-size:11.5px;color:var(--ink-2)">${rate.toFixed(0)}%</span><span class="bar" style="width:44px"><i class="${rate >= 99 ? 'ok' : rate >= 90 ? 'warn' : 'err'}" style="width:${rate}%"></i></span></div>`}</td>
        <td>${c.last_error ? `<span class="trunc" title="${esc(c.last_error)}">${esc(c.last_error)}</span>` : '<span class="dim">—</span>'}</td>
        <td class="r"><div class="row-act">
          <button class="icon-btn" title="测试发送" data-test="${c.id}">${icon('i-send')}</button>
          <button class="icon-btn" title="编辑" data-edit="${c.id}">${icon('i-edit')}</button>
          <button class="icon-btn" title="删除" data-del="${c.id}">${icon('i-trash')}</button></div></td>
        <td class="r"><label class="sw"><input type="checkbox" ${c.enabled ? 'checked' : ''} data-toggle="${c.id}"><span class="sw-track"></span></label></td>
      </tr>`;
    }).join('') : `<tr><td colspan="8"><div class="hint" style="padding:18px 0">没有匹配的通道</div></td></tr>`;
    bindRows();
  };

  const bindRows = () => {
    $$('[data-test]').forEach((b) => b.addEventListener('click', async () => {
      b.disabled = true;
      toast('正在发送测试消息…', 'warn');
      try {
        const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
        toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
        navigate('#/channels');
      } catch (e) { toast(e.message, 'err'); b.disabled = false; }
    }));
    $$('[data-edit]').forEach((b) => b.addEventListener('click', () => openChannel(b.dataset.edit)));
    $$('[data-del]').forEach((b) => b.addEventListener('click', () => {
      const c = all.find((x) => x.id === b.dataset.del);
      const refs = c.groups.length;
      confirmDialog(`删除通道 ${c.name}？`,
        refs ? `该通道被 ${refs} 个分组引用，删除后会级联移除成员关系，但不会删除分组。` : '删除后名称会被释放，投递记录仍可追溯。',
        async () => {
          await api(`/channels/${c.id}`, { method: 'DELETE' });
          toast('通道已删除'); navigate('#/channels');
        });
    }));
    $$('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
      try { await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } }); toast('已更新，2s 内生效'); }
      catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
    }));
  };

  $('#ch-add').addEventListener('click', () => openChannel(null));
  $('#f-q').addEventListener('input', (e) => { state.filters.q = e.target.value; render(); });
  $('#f-type').addEventListener('change', () => {});
  $$('#f-tab button').forEach((b) => b.addEventListener('click', () => {
    state.filters.tab = b.dataset.st;
    $$('#f-tab button').forEach((x) => x.classList.toggle('on', x === b));
    render();
  }));
  render();
}

// AppSecret 明文切换：眼睛图标随状态切换，供抽屉内的密码框复用。
function setSecretVisible(on) {
  const input = $('#ch-secret');
  const eye = $('#ch-secret-eye');
  if (!input || !eye) return;
  input.type = on ? 'text' : 'password';
  const title = on ? '隐藏 AppSecret' : '显示 AppSecret';
  eye.innerHTML = icon(on ? 'i-eye-off' : 'i-eye');
  eye.title = title;
  eye.setAttribute('aria-label', title);
  eye.setAttribute('aria-pressed', on ? 'true' : 'false');
}

function openChannel(id) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  state.editingChannel = c;
  $('#dw-channel-t').textContent = c ? `编辑通道 · ${c.name}` : '新增通道';
  $('#ch-name').value = c ? c.name : '';
  $('#ch-name').disabled = false;
  $('#ch-appid').value = c && c.config ? c.config.app_id || '' : '';
  $('#ch-secret').value = '';
  $('#ch-secret').placeholder = c && c.has_secret && c.has_secret.app_secret ? '已设置，留空表示不修改' : '';
  setSecretVisible(false);
  $('#ch-target-id').value = c && c.config ? c.config.target_id || '' : '';
  const tt = c && c.config && c.config.target_type === 'c2c' ? 'c2c' : 'group';
  $$('#ch-target-type button').forEach((b) => b.classList.toggle('on', b.dataset.tt === tt));
  $('#ch-target-label').textContent = tt === 'c2c' ? '用户 openid' : '群 openid';
  $('#ch-target-id').placeholder = tt === 'c2c' ? 'user_openid' : 'group_openid';
  clearTargetGuide();
  const ttHint = $('#ch-target-type-hint');
  if (ttHint) ttHint.textContent = targetTypeHint(tt);
  $('#ch-timeout').value = c && c.timeout_ms ? c.timeout_ms / 1000 : 5;
  $('#ch-rate').value = c ? c.rate_per_min : 16;
  $('#ch-rate-hint').textContent = `平台上限 ${c ? c.rate_limit : 20} 条/分，只能调低。`;
  $('#ch-enabled').checked = c ? c.enabled : true;

  $('#ch-groups').innerHTML = state.groups.length ? state.groups.map((g) => {
    const on = c ? c.groups.some((x) => x.id === g.id) : false;
    return `<button type="button" class="chip ${on ? 'on' : ''}" data-gid="${g.id}">${esc(g.name)}<span class="n">${g.total}</span></button>`;
  }).join('') : '<span class="hint">还没有分组</span>';
  $$('#ch-groups .chip').forEach((b) => b.addEventListener('click', () => b.classList.toggle('on')));
  updateCurl();
  openDrawer('dw-channel');
}

function updateCurl() {
  const name = $('#ch-name').value.trim() || 'qq-main';
  const host = location.origin;
  $('#ch-curl').innerHTML = `<span class="k">curl</span> -X POST ${esc(host)}/api/v1/notify \\
  -H <span class="s">"Authorization: Bearer $NH_TOKEN"</span> \\
  -H <span class="s">"Content-Type: application/json"</span> \\
  -d <span class="s">'{"target":"<b class="t">${esc(name)}</b>","title":"连通性测试","content":"来自 notify-hub 的测试消息 · 通道「${esc(name)}」"}'</span>`;
}

function channelPayload() {
  const groupIDs = $$('#ch-groups .chip.on').map((b) => b.dataset.gid);
  const tt = $('#ch-target-type button.on') ? $('#ch-target-type button.on').dataset.tt : 'group';
  const timeout = Math.round(parseFloat($('#ch-timeout').value || '0') * 1000) || 0;
  const rate = parseFloat($('#ch-rate').value || '0') || 0;
  return {
    name: $('#ch-name').value.trim(),
    type: 'qq_bot',
    enabled: $('#ch-enabled').checked,
    timeout_ms: timeout,
    rate_per_min: rate,
    groups: groupIDs,
    config: {
      app_id: $('#ch-appid').value.trim(),
      app_secret: $('#ch-secret').value,
      target_type: tt,
      target_id: $('#ch-target-id').value.trim(),
    },
  };
}

async function saveChannel(testAfter) {
  const body = channelPayload();
  if (!body.name) return toast('请填写通道名称', 'err');
  if (!body.config.app_id) return toast('请填写 AppID', 'err');
  if (!body.config.target_id) return toast('请填写 openid', 'err');
  if (!state.editingChannel && !body.config.app_secret) return toast('请填写 AppSecret', 'err');
  const btn = testAfter ? $('#ch-test') : $('#ch-save');
  btn.disabled = true;
  try {
    let id = state.editingChannel ? state.editingChannel.id : null;
    if (id) await api(`/channels/${id}`, { method: 'PUT', body });
    else { const r = await api('/channels', { method: 'POST', body }); id = r.id; }
    closeDrawers();
    toast(testAfter ? '已保存，正在发送测试…' : '通道已保存');
    if (testAfter) {
      const r = await api(`/channels/${id}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
    }
    state.editingChannel = null;
    navigate('#/channels');
    refreshShellMeta();
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* ---------------- QQ 助手：openid 获取 / 扫码创建机器人 ---------------- */

// pendingId：扫码完成时后端顺手建的那条连接（用于让机器人上线）。
// 用户选完类型点「获取」时优先复用它，避免撞上 discover_busy。
const qqAux = {
  discoverId: '', discoverTimer: null, qrTask: '', qrTimer: null, qrFails: 0,
  qrTT: 'group', pendingId: '', pendingTT: '', pendingApp: '', afterBind: false,
};

function openQQModal(id) {
  $('#qq-mask').classList.add('on');
  const el = document.getElementById(id);
  if (el) el.classList.add('on');
}
function closeQQModals() {
  $$('.qq-modal.on').forEach((m) => m.classList.remove('on'));
  $('#qq-mask').classList.remove('on');
}
function clearQQTimers() {
  if (qqAux.discoverTimer) { clearInterval(qqAux.discoverTimer); qqAux.discoverTimer = null; }
  if (qqAux.qrTimer) { clearInterval(qqAux.qrTimer); qqAux.qrTimer = null; }
}
// 关闭助手弹层；cancelRemote=true 时顺手让后端释放 WS 连接 / 绑定任务。
function dismissQQAux(cancelRemote) {
  clearQQTimers();
  if (cancelRemote) {
    if (qqAux.discoverId) api(`/qq/discover/${qqAux.discoverId}/cancel`, { method: 'POST' }).catch(() => {});
    if (qqAux.pendingId) api(`/qq/discover/${qqAux.pendingId}/cancel`, { method: 'POST' }).catch(() => {});
    if (qqAux.qrTask) api('/qq/qr/cancel', { method: 'POST', body: { task_id: qqAux.qrTask } }).catch(() => {});
  }
  qqAux.discoverId = ''; qqAux.pendingId = ''; qqAux.pendingTT = ''; qqAux.pendingApp = '';
  qqAux.qrTask = ''; qqAux.qrFails = 0; qqAux.afterBind = false;
  closeQQModals();
}

function targetTypeHint(tt) {
  return tt === 'c2c'
    ? '选择类型后点「获取 openid」，在手机 QQ 里私聊机器人发一句话即可自动填入。'
    : '选择类型后点「获取 openid」，在群里 @机器人 发一句话即可自动填入。';
}

// 扫码创建成功：把注意力引到「目标类型 → 获取 openid」这一段。
function guideToTargetFetch() {
  const box = $('#ch-get-guide');
  if (box) box.style.display = '';
  ['#ch-target-type', '#ch-target-type-fetch'].forEach((sel) => {
    const el = $(sel);
    if (!el) return;
    el.classList.remove('guide-pulse');
    void el.offsetWidth; // 强制重排，保证动效可重复触发
    el.classList.add('guide-pulse');
  });
  const seg = $('#ch-target-type');
  if (seg && seg.scrollIntoView) seg.scrollIntoView({ block: 'center', behavior: 'smooth' });
  const h = $('#ch-target-type-hint');
  if (h) h.textContent = targetTypeHint(currentTargetType());
}

function clearTargetGuide() {
  const box = $('#ch-get-guide');
  if (box) box.style.display = 'none';
  ['#ch-target-type', '#ch-target-type-fetch'].forEach((sel) => {
    const el = $(sel);
    if (el) el.classList.remove('guide-pulse');
  });
}

// 取回扫码时遗留的连接：类型与 AppID 都一致、且仍在运行才复用。
async function takePendingDiscover(tt, appId) {
  const id = qqAux.pendingId, prevTT = qqAux.pendingTT, prevApp = qqAux.pendingApp;
  qqAux.pendingId = ''; qqAux.pendingTT = ''; qqAux.pendingApp = '';
  if (!id) return '';
  if (prevTT !== tt || (prevApp && appId && prevApp !== appId)) {
    // 类型 / AppID 变了：这条连接没用，取消后再新建（Cancel 返回时后端已释放连接）。
    try { await api(`/qq/discover/${id}/cancel`, { method: 'POST' }); } catch (_) {}
    return '';
  }
  try {
    const r = await api(`/qq/discover/${id}`);
    if (r.status === 'running') return id;
  } catch (_) { /* 已结束或已过期，走新建 */ }
  return '';
}

function currentTargetType() {
  const on = $('#ch-target-type button.on');
  return on ? on.dataset.tt : 'group';
}

// 渲染"等待消息"弹层。afterBind=true 表示刚扫码创建完机器人，
// 此时机器人需要先被拉进群 / 打开对话，文案要交代清楚这一步。
function showQQDiscoverStep(tt, afterBind) {
  const isGroup = tt === 'group';
  const prefix = afterBind ? '机器人已创建，AppID / AppSecret 已回填。' : '';
  $('#qq-disc-t').textContent = isGroup ? '下一步：在群里 @机器人 发一句话' : '下一步：私聊机器人发一句话';
  $('#qq-disc-sub').textContent = isGroup
    ? `${prefix}请先把机器人拉进群，然后在群里 @机器人 发一句话。`
    : `${prefix}请在手机 QQ 里打开与机器人的对话，随便发一句话。`;
  $('#qq-disc-status').textContent = '正在让机器人上线…';
  $('#qq-disc-hint').textContent = afterBind
    ? '聊天机器人需要有一条网关连接才算「在线」，手机端从「连接中」变成「已连接服务」后会自动跳到对话。'
    : '拿到 openid 后会自动填入表单，临时连接随即关闭；120 秒内没有消息会自动结束。';
  $('#qq-disc-retry').style.display = 'none';
  $('#qq-disc-cancel').textContent = '取消';
  openQQModal('qq-discover');
}

async function startQQDiscover() {
  const appId = $('#ch-appid').value.trim();
  const secret = $('#ch-secret').value;
  const editing = state.editingChannel;
  if (!appId) return toast('请先填写 AppID', 'err');
  if (!secret && !editing) return toast('请先填写 AppSecret', 'err');

  const tt = currentTargetType();
  const afterBind = qqAux.afterBind;
  qqAux.afterBind = false;
  clearQQTimers();
  qqAux.discoverId = '';
  showQQDiscoverStep(tt, afterBind);
  $('#qq-disc-status').textContent = '正在连接 QQ 网关…';

  // 扫码完成后后端已经建了一条连接（让机器人上线），类型一致就直接接着用它。
  const adopted = await takePendingDiscover(tt, appId);
  if (adopted) {
    qqAux.discoverId = adopted;
    $('#qq-disc-status').textContent = tt === 'group'
      ? '连接已就绪，等待群消息…（需要 @机器人，普通聊天不会上报）'
      : '连接已就绪，等待私聊消息…';
    qqAux.discoverTimer = setInterval(pollQQDiscover, 1500);
    return;
  }

  const body = { app_id: appId, app_secret: secret, target_type: tt };
  if (editing) body.channel_id = editing.id; // 编辑态可让后端从已存配置取 AppSecret
  try {
    const r = await api('/qq/discover/start', { method: 'POST', body });
    qqAux.discoverId = r.id;
    $('#qq-disc-status').textContent = tt === 'group'
      ? '已连接，等待群消息…（需要 @机器人，普通聊天不会上报）'
      : '已连接，等待私聊消息…';
    qqAux.discoverTimer = setInterval(pollQQDiscover, 1500);
  } catch (e) {
    $('#qq-disc-t').textContent = '获取失败';
    $('#qq-disc-status').textContent = e.message;
  }
}

async function pollQQDiscover() {
  if (!qqAux.discoverId) return;
  let r;
  try {
    r = await api(`/qq/discover/${qqAux.discoverId}`);
  } catch (e) {
    clearQQTimers();
    qqAux.discoverId = '';
    $('#qq-disc-t').textContent = '获取失败';
    $('#qq-disc-status').textContent = e.message;
    return;
  }
  if (r.status === 'found') {
    clearQQTimers();
    qqAux.discoverId = '';
    const openid = r.openid || '';
    closeQQModals();
    clearTargetGuide();
    if (openid) {
      $('#ch-target-id').value = openid;
      $('#ch-target-id').classList.add('flash');
      setTimeout(() => $('#ch-target-id').classList.remove('flash'), 1200);
      toast('已获取 openid，记得保存通道');
    } else {
      toast('未拿到 openid，请重新获取', 'err');
    }
    return;
  }
  if (r.status === 'timeout') {
    clearQQTimers();
    qqAux.discoverId = '';
    $('#qq-disc-t').textContent = '等待超时';
    $('#qq-disc-status').textContent = '120 秒内没有收到消息，临时连接已关闭。';
    $('#qq-disc-hint').textContent = '若刚完成扫码，AppID / AppSecret 已回填，可以先保存通道，之后再点「获取 openid」补 openid。';
    $('#qq-disc-retry').style.display = '';
    $('#qq-disc-cancel').textContent = '关闭';
    return;
  }
  if (r.status === 'canceled') {
    clearQQTimers();
    qqAux.discoverId = '';
    $('#qq-disc-t').textContent = '已取消';
    $('#qq-disc-status').textContent = '临时连接已关闭。';
    return;
  }
  if (r.status === 'error') {
    clearQQTimers();
    qqAux.discoverId = '';
    $('#qq-disc-t').textContent = '获取失败';
    $('#qq-disc-status').textContent = r.message || '请检查 AppID / AppSecret 与事件订阅权限';
    $('#qq-disc-hint').textContent = '若提示无法访问网关，通常是服务器出网或 QQ 开放平台 IP 白名单的问题；凭据本身已回填，不影响保存通道。';
    $('#qq-disc-retry').style.display = '';
    $('#qq-disc-cancel').textContent = '关闭';
    return;
  }
  $('#qq-disc-status').textContent = '已连接，等待消息…';
}

async function startQQQR() {
  clearQQTimers();
  qqAux.qrTask = '';
  qqAux.qrFails = 0;
  qqAux.qrTT = currentTargetType(); // 弹层是模态的，锁定打开时的类型
  $('#qq-qr-retry').style.display = 'none';
  $('#qq-qr-img').removeAttribute('src');
  $('#qq-qr-state').textContent = '正在生成二维码…';
  openQQModal('qq-qr');
  try {
    const r = await api('/qq/qr/start', { method: 'POST' });
    qqAux.qrTask = r.task_id;
    $('#qq-qr-img').src = r.qr_png;
    $('#qq-qr-state').textContent = '请用手机 QQ 扫码并确认授权';
    const iv = Math.max(2, Number(r.interval) || 2) * 1000;
    qqAux.qrTimer = setInterval(pollQQQR, iv);
  } catch (e) {
    $('#qq-qr-state').textContent = e.message;
    $('#qq-qr-retry').style.display = '';
  }
}

async function pollQQQR() {
  if (!qqAux.qrTask) return;
  let r;
  try {
    const tt = encodeURIComponent(qqAux.qrTT || 'group');
    r = await api(`/qq/qr/poll?task_id=${encodeURIComponent(qqAux.qrTask)}&target_type=${tt}`);
    qqAux.qrFails = 0;
  } catch (e) {
    qqAux.qrFails += 1;
    $('#qq-qr-state').textContent = e.message;
    if (qqAux.qrFails >= 3) {
      clearQQTimers();
      qqAux.qrTask = '';
      $('#qq-qr-retry').style.display = '';
    }
    return;
  }
  if (r.status === 'completed') {
    clearQQTimers();
    qqAux.qrTask = '';
    if (r.app_id) $('#ch-appid').value = r.app_id;
    if (r.app_secret) {
      $('#ch-secret').value = r.app_secret;
      $('#ch-secret').placeholder = '已回填，可留空表示不修改';
    }
    // 后端已用新凭据建好一条连接：它让机器人「上线」（手机端才结束“连接中”）。
    // 这里先关弹窗，让用户明确选群聊/单聊，再点「获取 openid」按提示发消息；
    // 那条连接留在 pending 里，类型一致时下一步直接复用。
    qqAux.pendingId = r.discover_id || '';
    qqAux.pendingTT = qqAux.qrTT || 'group';
    qqAux.pendingApp = (r.app_id || $('#ch-appid').value).trim();
    qqAux.afterBind = true;
    closeQQModals();
    guideToTargetFetch();
    toast('机器人已创建，AppID / AppSecret 已回填。请选择群聊或单聊，再点「获取 openid」');
    return;
  }
  if (r.status === 'expired') {
    clearQQTimers();
    qqAux.qrTask = '';
    $('#qq-qr-state').textContent = '二维码已过期';
    $('#qq-qr-retry').style.display = '';
    return;
  }
  $('#qq-qr-state').textContent = '等待手机端确认…';
}

/* ---------------- 分组 ---------------- */

async function viewGroups(host) {
  const [gr, ch] = await Promise.all([api('/groups'), api('/channels')]);
  state.groups = gr.groups; state.channels = ch.channels;
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: '投递 / 分组', title: '分组管理', sub: '把多个通道编成一组，调用时只传组名，扇出是并发执行的。',
      actions: `<button class="btn btn-primary" id="g-add">${icon('i-plus')}新增分组</button>` })}
    <div class="content"><div class="wrap">
      <div class="card">
        <div class="filters"><div class="field field--grow">${icon('i-search')}<input placeholder="搜索分组名称…" id="gq"></div>
          <div class="spacer"></div><span class="hint">一个通道可属于多个分组，无数量上限</span></div>
        <div class="tbl-wrap"><table class="tbl"><thead><tr>
          <th style="width:26%">分组</th><th style="width:14%">成员</th><th style="width:14%">启用成员</th>
          <th style="width:16%">投递可用性</th><th style="width:20%">调用方式</th><th class="r"></th></tr></thead>
          <tbody id="g-rows"></tbody></table></div>
        <div class="card-foot">分组无独立开关；要停用整组请逐个禁用通道，或临时把调用方 target 改为其他组。</div>
      </div>
      <div class="grid g2" style="margin-top:14px">
        <div class="card"><div class="card-head"><h3>扇出行为</h3><span class="sub">并发，非串行</span></div>
          <div class="card-body"><p class="hint" style="font-size:12px;line-height:1.7">组内启用通道并行投递，总耗时取<b style="color:var(--ink)">最慢通道</b>而非累加。被禁用的通道记 <span class="mono" style="font-size:11px">skipped</span>，不计为失败。</p>
          <div class="notice notice--plain" style="margin-top:12px">${icon('i-info')}<div>若组内<b>所有</b>通道都失败，会触发一次兜底转投；任一成功则不触发。</div></div></div></div>
        <div class="card"><div class="card-head"><h3>命名空间</h3><span class="sub">全局唯一 · 不区分大小写</span></div>
          <div class="card-body"><p class="hint" style="font-size:12px;line-height:1.7">通道名与分组名共用同一命名空间，调用时只需传 <span class="mono" style="font-size:11px">target</span> 一个字段。</p>
          <div class="inline" style="gap:6px;margin-top:10px;flex-wrap:wrap">${gr.groups.map((g) => `<span class="tag tag--mono">${esc(g.name)}</span>`).join('') || '<span class="hint">暂无分组</span>'}</div></div></div>
      </div>
    </div></div></section>`;

  const render = (q = '') => {
    const list = gr.groups.filter((g) => !q || g.name.toLowerCase().includes(q));
    $('#g-rows').innerHTML = list.length ? list.map((g) => `<tr>
      <td><div class="name"><span class="tbadge" style="background:var(--surface-3)">组</span>
        <div><b>${esc(g.name)}</b><div style="font-size:11px;color:var(--ink-3)">${esc(g.description || '—')}</div></div></div></td>
      <td><div class="inline" style="gap:4px">${g.members.slice(0, 4).map((m) => typeBadge(m.type, true)).join('')}
        <span class="muted" style="font-size:11.5px;margin-left:3px">${g.total} 个</span></div></td>
      <td><div class="inline" style="gap:7px"><span class="num" style="font-size:12px">${g.enabled_count} / ${g.total}</span>
        <span class="bar" style="width:56px"><i class="${g.health === 'ok' ? 'ok' : g.health === 'warn' ? 'warn' : 'err'}" style="width:${g.total ? (g.enabled_count / g.total) * 100 : 0}%"></i></span></div></td>
      <td>${g.health === 'none' ? '<span class="st st--err"><i></i>不可投递</span>' : g.health === 'warn' ? '<span class="st st--warn"><i></i>存在异常通道</span>' : '<span class="st st--ok"><i></i>可投递</span>'}</td>
      <td><span class="mono" style="font-size:11px;background:var(--surface-3);padding:2px 6px;border-radius:4px">"target": "${esc(g.name)}"</span></td>
      <td class="r"><div class="row-act">
        <button class="icon-btn" title="编辑" data-gedit="${g.id}">${icon('i-edit')}</button>
        <button class="icon-btn" title="删除" data-gdel="${g.id}">${icon('i-trash')}</button></div></td>
    </tr>`).join('') : `<tr><td colspan="6"><div class="hint" style="padding:18px 0">还没有分组</div></td></tr>`;
    $$('[data-gedit]').forEach((b) => b.addEventListener('click', () => openGroup(b.dataset.gedit)));
    $$('[data-gdel]').forEach((b) => b.addEventListener('click', () => {
      const g = gr.groups.find((x) => x.id === b.dataset.gdel);
      confirmDialog(`删除分组 ${g.name}？`, '仅删除成员关系，不会删除通道本身。', async () => {
        await api(`/groups/${g.id}`, { method: 'DELETE' });
        toast('分组已删除'); navigate('#/groups');
      });
    }));
  };
  $('#g-add').addEventListener('click', () => openGroup(null));
  $('#gq').addEventListener('input', (e) => render(e.target.value.trim().toLowerCase()));
  render();
}

function openGroup(id) {
  const g = id ? state.groups.find((x) => x.id === id) : null;
  state.editingGroup = g;
  $('#dw-group-t').textContent = g ? `编辑分组 · ${g.name}` : '新增分组';
  $('#g-name').value = g ? g.name : '';
  $('#g-desc').value = g ? g.description : '';
  $('#g-search').value = '';
  const draw = (q = '') => {
    const list = state.channels.filter((c) => !q || c.name.toLowerCase().includes(q));
    $('#g-members').innerHTML = list.length ? list.map((c) => {
      const on = g ? g.members.some((m) => m.id === c.id) : false;
      return `<tr><td style="width:34px"><label class="check"><input type="checkbox" value="${c.id}" ${on ? 'checked' : ''}></label></td>
        <td><div class="name">${typeBadge(c.type, true)}<b>${esc(c.name)}</b></div></td>
        <td class="r">${channelHealth(c)}</td></tr>`;
    }).join('') : `<tr><td><div class="hint">没有通道</div></td></tr>`;
    updateCount();
    $$('#g-members input[type=checkbox]').forEach((x) => x.addEventListener('change', updateCount));
  };
  const updateCount = () => {
    const n = $$('#g-members input[type=checkbox]:checked').length;
    $('#g-count').textContent = `${n} 已选`;
  };
  draw();
  $('#g-search').oninput = (e) => draw(e.target.value.trim().toLowerCase());
  openDrawer('dw-group');
}

async function saveGroup() {
  const name = $('#g-name').value.trim();
  if (!name) return toast('请填写组名', 'err');
  const ids = $$('#g-members input[type=checkbox]:checked').map((x) => x.value);
  const body = { name, description: $('#g-desc').value.trim(), member_ids: ids };
  try {
    if (state.editingGroup) await api(`/groups/${state.editingGroup.id}`, { method: 'PUT', body });
    else await api('/groups', { method: 'POST', body });
    closeDrawers(); toast('分组已保存'); state.editingGroup = null;
    navigate('#/groups'); refreshShellMeta();
  } catch (e) { toast(e.message, 'err'); }
}

/* ---------------- 兜底 ---------------- */

async function viewFallback(host) {
  const f = await api('/fallback');
  state.fallback = f;
  const lastOK = f.last_success_at || 0;
  const days = lastOK ? Math.floor((Date.now() / 1000 - lastOK) / 86400) : null;
  const probes = f.probes || [];
  const period = f.probe_period || 'weekly';
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: '投递 / 兜底', title: '兜底通道', sub: '只在所有目标通道全部失败时投递一次，不重试。它的可用性必须是可被观测的事实。',
      actions: `<button class="btn btn-line" id="fb-probe">${icon('i-play')}立即自检</button>
        <button class="btn btn-primary" id="fb-save">保存设置</button>` })}
    <div class="content"><div class="wrap">
      ${f.probe_last_status === 'failed' ? `<div class="notice notice--warn" style="margin-bottom:14px">${icon('i-alert')}
        <div><b>兜底当前不可信。</b>${esc(f.channel_name || '')} 最近一次自检返回失败，距今 ${days === null ? '未知' : days + ' 天'}。主通道全挂时，这条防线也会一起失效。</div></div>` : ''}
      <div class="split">
        <div class="stack">
          <div class="card"><div class="card-head"><h3>兜底通道</h3><span class="sub">全局唯一</span>
            <div class="r">${f.channel_id ? (f.probe_last_status === 'failed' ? '<span class="st st--warn"><i></i>自检失败</span>' : '<span class="st st--ok"><i></i>已设置</span>') : '<span class="st st--idle"><i></i>未设置</span>'}</div></div>
            <div class="card-body">
              <div class="form-grid c2">
                <div class="f"><label for="fb-ch">选择通道</label>
                  <select class="select" id="fb-ch"><option value="">不设置兜底</option>
                    ${(f.channels || []).map((c) => `<option value="${c.id}" ${c.id === f.channel_id ? 'selected' : ''}>${esc(c.name)} · ${typeLabel(c.type)}${c.enabled ? '' : '（已禁用）'}</option>`).join('')}
                  </select>
                  <span class="hint">建议选择能主动推送的通道。</span></div>
                <div class="f"><label>兜底触发</label>
                  <input class="input" value="全部目标失败时转投 1 次" disabled style="background:var(--surface-2);color:var(--ink-3)">
                  <span class="hint">兜底本身不重试，失败即终态。</span></div>
              </div>
              <div class="hr"></div>
              <div class="inline" style="align-items:flex-start;gap:10px"><span class="st st--idle" style="flex:none">语义</span>
                <div style="font-size:11.5px;color:var(--ink-3);line-height:1.7">兜底是<b style="color:var(--ink-2)">转投</b>同一条消息，不是发「发送失败」告警。若兜底通道本身已在本次目标集合中，跳过不重复投递（记 <span class="mono" style="font-size:10.5px">fallback_skipped</span>）。</div></div>
            </div></div>

          <div class="card"><div class="card-head"><h3>定时自检</h3><span class="sub">进程内调度器 · 每 30 秒检查一次</span>
            <div class="r"><label class="sw"><input type="checkbox" id="fb-enabled" ${f.probe_enabled ? 'checked' : ''}><span class="sw-track"></span></label></div></div>
            <div class="card-body"><div class="form-grid">
              <div class="form-grid c2">
                <div class="f"><span class="f-label">周期</span>
                  <div class="seg seg--lg" style="width:100%;justify-content:stretch" id="fb-cycle">
                    <button type="button" data-cycle="daily" class="${period === 'daily' ? 'on' : ''}" style="flex:1">每天</button>
                    <button type="button" data-cycle="weekly" class="${period === 'weekly' ? 'on' : ''}" style="flex:1">每周</button>
                    <button type="button" data-cycle="monthly" class="${period === 'monthly' ? 'on' : ''}" style="flex:1">每月</button></div>
                  <span class="hint">每天 1 条可能打扰生产群；每周是推荐值。</span></div>
                <div class="form-grid c2" style="gap:10px">
                  <div class="f" id="fb-when-wrap"><label for="fb-when" id="fb-when-label">星期</label>
                    <select class="select" id="fb-when"></select></div>
                  <div class="f"><label for="fb-time">时间</label>
                    <input class="input mono" id="fb-time" value="${esc(f.probe_time || '09:00')}" placeholder="HH:mm"></div>
                </div>
              </div>
              <div class="f"><label for="fb-content">自检内容</label>
                <textarea class="textarea" id="fb-content" maxlength="500">${esc(f.probe_content || '')}</textarea>
                <div class="inline" style="justify-content:space-between"><span class="hint">纯文本，≤ 500 字符。周期内容相同也不会被重复抑制拦截。</span>
                  <span class="hint num" id="fb-count">0 / 500</span></div></div>
              <div class="notice notice--plain" style="padding:9px 11px">${icon('i-globe')}
                <div style="font-size:11.5px">时区：<b>${esc(f.timezone)}</b> · 跟随服务进程 TZ，停机错过不补发，仅记录一条 <span class="mono" style="font-size:10.5px">missed</span>。</div></div>
            </div></div>
            <div class="card-foot" style="display:flex;align-items:center;gap:10px">
              <span>下次自检 <b style="color:var(--ink)" id="fb-next">—</b></span><span class="dim">·</span>
              <span>连续失败将升级为 error 级日志</span></div>
          </div>

          <div class="card"><div class="card-head"><h3>自检历史</h3><span class="sub">最近 10 次</span></div>
            <div class="tbl-wrap"><table class="tbl"><thead><tr><th>时间</th><th>结果</th><th class="r">耗时</th><th>错误摘要</th></tr></thead>
              <tbody>${probes.length ? probes.map((p) => `<tr>
                <td class="num muted">${fmtTime(p.created_at, false)}</td>
                <td>${p.status === 'ok' ? '<span class="st st--ok"><i></i>成功</span>' : p.status === 'missed' ? '<span class="st st--idle"><i></i>错过</span>' : p.status === 'skipped' ? '<span class="st st--warn"><i></i>跳过</span>' : '<span class="st st--err"><i></i>失败</span>'}</td>
                <td class="r num muted">${p.status === 'ok' ? fmtDur(p.latency_ms) : '—'}</td>
                <td>${p.error_msg ? `<span class="trunc" title="${esc(p.error_msg)}">${esc(p.error_msg)}</span>` : '<span class="dim">—</span>'}</td></tr>`).join('')
                : '<tr><td colspan="4"><div class="hint" style="padding:14px 0">还没有自检记录</div></td></tr>'}</tbody></table></div></div>
        </div>

        <div class="stack">
          <div class="card"><div class="card-head"><h3>可信度</h3><div class="r">${days === null ? '<span class="st st--idle"><i></i>从未成功</span>' : days > 7 ? '<span class="st st--warn"><i></i>需处理</span>' : '<span class="st st--ok"><i></i>可信</span>'}</div></div>
            <div class="card-body">
              <div style="font-size:32px;font-weight:620;letter-spacing:-.04em;line-height:1.1" class="num">${days === null ? '—' : days} <span style="font-size:14px;font-weight:500;color:var(--ink-3);letter-spacing:0">天未验证</span></div>
              <p class="hint" style="margin-top:6px">目标要求：≤ 自检周期（${period === 'daily' ? '1 天' : period === 'monthly' ? '30 天' : '7 天'}）。</p>
              <div class="bar" style="margin-top:12px"><i class="${days !== null && days <= 7 ? 'ok' : 'err'}" style="width:${days === null ? 100 : Math.min(100, (days / 30) * 100)}%"></i></div>
              <div class="hr"></div>
              <dl class="kv" style="grid-template-columns:88px minmax(0,1fr)">
                <dt>最近成功</dt><dd>${lastOK ? fmtFull(lastOK) : '—'}</dd>
                <dt>连续失败</dt><dd>${f.consecutive_failures || 0} 次</dd>
                <dt>自检通道</dt><dd class="mono" style="font-size:11px">${esc(f.channel_name || '—')}</dd>
                <dt>最近状态</dt><dd>${esc(f.probe_last_status || '—')}</dd>
              </dl>
              <button class="btn btn-primary" style="width:100%;margin-top:14px;justify-content:center" id="fb-probe2" ${f.channel_id ? '' : 'disabled'}>${icon('i-play')}立即自检</button>
              <p class="hint" style="margin-top:8px;text-align:center">自检记录 kind=probe，不计入成功率与兜底触发率。</p>
            </div></div>
          <div class="card"><div class="card-head"><h3>为什么会失败</h3></div>
            <div class="card-body" style="font-size:11.5px;color:var(--ink-3);line-height:1.75">
              <p>兜底平时一条消息都不发，机器人可能已被移出群、密钥被轮换——而页面仍显示「从未失败」，因为它从未被调用过。</p>
              <div class="hr" style="margin:12px 0"></div>
              <p style="color:var(--ink-2)"><b>排查建议：</b>先点「立即自检」，再对照失败摘要检查 AppSecret、群 openid 与机器人是否在群内。</p>
              <a class="btn btn-line btn-sm" style="width:100%;justify-content:center;margin-top:12px" href="#/channels">${icon('i-edit')}去通道管理</a>
            </div></div>
        </div>
      </div>
    </div></div></section>`;

  // 星期 / 日期选择
  const fillWhen = () => {
    const p = $('#fb-cycle button.on').dataset.cycle;
    const sel = $('#fb-when');
    if (p === 'weekly') {
      $('#fb-when-label').textContent = '星期';
      sel.innerHTML = ['周一', '周二', '周三', '周四', '周五', '周六', '周日']
        .map((n, i) => `<option value="${i + 1}" ${i + 1 === f.probe_weekday ? 'selected' : ''}>${n}</option>`).join('');
      $('#fb-when-wrap').style.display = '';
    } else if (p === 'monthly') {
      $('#fb-when-label').textContent = '日期';
      sel.innerHTML = Array.from({ length: 28 }, (_, i) => i + 1)
        .map((n) => `<option value="${n}" ${n === f.probe_monthday ? 'selected' : ''}>${n} 日</option>`).join('');
      $('#fb-when-wrap').style.display = '';
    } else {
      $('#fb-when-wrap').style.display = 'none';
    }
    updateNext();
  };
  const updateNext = () => {
    const p = $('#fb-cycle button.on').dataset.cycle;
    const t = $('#fb-time').value || '09:00';
    const now = new Date();
    let d = new Date();
    const [hh, mm] = t.split(':').map(Number);
    d.setHours(hh || 0, mm || 0, 0, 0);
    const targetW = parseInt(($('#fb-when').value || '1'), 10);
    const targetD = parseInt(($('#fb-when').value || '1'), 10);
    let guard = 0;
    while ((d <= now || (p === 'weekly' && ((d.getDay() || 7) !== targetW))
      || (p === 'monthly' && d.getDate() !== targetD)) && guard < 400) {
      d.setDate(d.getDate() + 1); guard++;
    }
    $('#fb-next').textContent = d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', weekday: 'short', hour: '2-digit', minute: '2-digit' });
  };
  $$('#fb-cycle button').forEach((b) => b.addEventListener('click', () => {
    $$('#fb-cycle button').forEach((x) => x.classList.toggle('on', x === b));
    fillWhen();
  }));
  $('#fb-time').addEventListener('input', updateNext);
  $('#fb-when').addEventListener('change', updateNext);
  const cnt = () => { $('#fb-count').textContent = `${$('#fb-content').value.length} / 500`; };
  $('#fb-content').addEventListener('input', cnt); cnt();
  fillWhen();

  $('#fb-probe').addEventListener('click', runProbe);
  $('#fb-probe2').addEventListener('click', runProbe);
  $('#fb-save').addEventListener('click', async () => {
    const cycle = $('#fb-cycle button.on').dataset.cycle;
    const body = {
      channel_id: $('#fb-ch').value,
      probe_enabled: $('#fb-enabled').checked,
      probe_period: cycle,
      probe_time: $('#fb-time').value.trim(),
      probe_weekday: cycle === 'weekly' ? parseInt($('#fb-when').value || '1', 10) : 1,
      probe_monthday: cycle === 'monthly' ? parseInt($('#fb-when').value || '1', 10) : 1,
      probe_content: $('#fb-content').value,
    };
    try {
      await api('/fallback', { method: 'PUT', body });
      toast('兜底设置已保存，2s 内生效');
      navigate('#/fallback'); refreshShellMeta();
    } catch (e) { toast(e.message, 'err'); }
  });
}

/* ---------------- 投递日志 ---------------- */

async function viewLogs(host) {
  const [ch, gr] = await Promise.all([api('/channels'), api('/groups')]);
  state.channels = ch.channels; state.groups = gr.groups;
  const f = state.filters;
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: '投递 / 日志', title: '投递日志', sub: '每次 API 调用一条消息记录，每次通道尝试一条投递记录。只读，不可编辑或单条删除。',
      actions: `<button class="btn btn-line" id="log-export">${icon('i-download')}导出 CSV</button>` })}
    <div class="content"><div class="wrap">
      <div class="card">
        <div class="filters">
          <div class="field">${icon('i-clock')}<select id="lg-range">
            <option value="today" ${f.logRange === 'today' ? 'selected' : ''}>今天</option>
            <option value="7d" ${f.logRange === '7d' ? 'selected' : ''}>近 7 天</option>
            <option value="30d" ${f.logRange === '30d' ? 'selected' : ''}>近 30 天</option></select></div>
          <div class="field"><select id="lg-target"><option value="">全部 target</option>
            ${gr.groups.map((g) => `<option value="${esc(g.name)}" ${f.logTarget === g.name ? 'selected' : ''}>${esc(g.name)}（组）</option>`).join('')}
            ${ch.channels.map((c) => `<option value="${esc(c.name)}" ${f.logTarget === c.name ? 'selected' : ''}>${esc(c.name)}</option>`).join('')}</select></div>
          <div class="field"><select id="lg-status"><option value="">全部状态</option>
            <option value="ok" ${f.logStatus === 'ok' ? 'selected' : ''}>成功</option>
            <option value="partial_failed" ${f.logStatus === 'partial_failed' ? 'selected' : ''}>部分失败</option>
            <option value="failed" ${f.logStatus === 'failed' ? 'selected' : ''}>全部失败</option>
            <option value="fallback_succeeded" ${f.logStatus === 'fallback_succeeded' ? 'selected' : ''}>兜底成功</option>
            <option value="rejected" ${f.logStatus === 'rejected' ? 'selected' : ''}>被拒绝</option></select></div>
          <div class="field"><select id="lg-kind">
            <option value="" ${f.logKind === '' ? 'selected' : ''}>默认（调用 + 重发）</option>
            <option value="notify" ${f.logKind === 'notify' ? 'selected' : ''}>notify</option>
            <option value="manual_retry" ${f.logKind === 'manual_retry' ? 'selected' : ''}>manual_retry</option>
            <option value="probe" ${f.logKind === 'probe' ? 'selected' : ''}>probe</option>
            <option value="suppressed" ${f.logKind === 'suppressed' ? 'selected' : ''}>suppressed</option></select></div>
          <div class="field field--grow">${icon('i-search')}<input placeholder="按 request_id 或 target 搜索…" class="mono" style="font-size:11.5px" id="lg-q" value="${esc(f.logQ)}"></div>
          <button class="btn btn-quiet btn-sm" id="lg-apply">${icon('i-filter')}筛选</button>
        </div>
        <div class="tbl-wrap"><table class="tbl" id="tbl-logs"><thead><tr>
          <th style="width:11%">时间</th><th style="width:14%">request_id</th><th style="width:12%">target</th>
          <th style="width:13%">状态</th><th style="width:11%">成功 / 失败 / 跳过</th><th style="width:8%" class="r">耗时</th>
          <th style="width:9%">来源</th><th style="width:9%">兜底</th><th class="r"></th></tr></thead>
          <tbody id="lg-rows"><tr><td colspan="9"><div class="hint">加载中…</div></td></tr></tbody></table></div>
        <div class="card-foot" style="display:flex;align-items:center;gap:10px">
          <span id="lg-total">—</span>
          <div style="margin-left:auto;display:flex;gap:4px">
            <button class="btn btn-line btn-sm" id="lg-prev" disabled>上一页</button>
            <button class="btn btn-line btn-sm" id="lg-next">下一页</button></div></div>
      </div>
      <div class="inline" style="gap:14px;margin-top:12px;font-size:11.5px;color:var(--ink-3)">
        <span class="inline" style="gap:5px"><span class="dot dot--ok"></span>成功</span>
        <span class="inline" style="gap:5px"><span class="dot dot--warn"></span>部分失败 / 被抑制</span>
        <span class="inline" style="gap:5px"><span class="dot dot--err"></span>全部失败</span>
        <span style="margin-left:auto">默认只展示 notify 与 manual_retry；probe 与 suppressed 需在类型筛选器中显式选择</span></div>
    </div></div></section>`;

  const load = async (page = 1) => {
    const qs = new URLSearchParams({ range: f.logRange, page: String(page), page_size: '50' });
    if (f.logTarget) qs.set('target', f.logTarget);
    if (f.logStatus) qs.set('status', f.logStatus);
    if (f.logKind) qs.set('kind', f.logKind);
    if (f.logQ) qs.set('q', f.logQ);
    const d = await api('/messages?' + qs.toString());
    state.logs = d;
    $('#lg-total').innerHTML = `共 <b class="num" style="color:var(--ink)">${fmtNum(d.total)}</b> 条 · 第 ${(d.page - 1) * d.page_size + 1} – ${Math.min(d.page * d.page_size, d.total)} 条 · 每页 ${d.page_size}`;
    $('#lg-prev').disabled = d.page <= 1;
    $('#lg-next').disabled = d.page * d.page_size >= d.total;
    $('#lg-prev').onclick = () => load(d.page - 1);
    $('#lg-next').onclick = () => load(d.page + 1);
    const items = d.items || [];
    $('#lg-rows').innerHTML = items.length ? items.map((m) => `<tr data-row="${esc(m.id)}">
      <td class="num muted">${fmtTime(m.created_at)}</td>
      <td><span class="mono" style="font-size:11px;color:var(--ink-2)">${esc(m.id.slice(0, 12))}…</span></td>
      <td class="mono" style="font-size:11.5px">${esc(m.target)}</td>
      <td>${msgStatus(m.status)}${m.kind === 'manual_retry' ? ' <span class="tag">重发</span>' : ''}</td>
      <td><span class="num" style="font-size:11.5px"><b style="color:var(--ok-ink)">${m.channel_success}</b> / <b style="color:var(--err-ink)">${m.channel_failed}</b> / <span class="dim">${m.channel_skipped}</span></span></td>
      <td class="r num muted">${fmtDur(m.duration_ms)}</td>
      <td>${m.source ? `<span class="tag tag--mono">${esc(m.source)}</span>` : '<span class="dim">—</span>'}</td>
      <td>${m.fallback_used ? `<span class="tag tag--accent">${esc(m.fallback_name || '已触发')}</span>` : (m.fallback_name ? `<span class="dim">${esc(m.fallback_name)}</span>` : '<span class="dim">—</span>')}</td>
      <td class="r"><button class="icon-btn" title="查看详情" data-log="${m.id}">${icon('i-chev')}</button></td>
    </tr>`).join('') : `<tr><td colspan="9"><div class="hint" style="padding:18px 0">该条件下没有记录</div></td></tr>`;
    $$('[data-log]').forEach((b) => b.addEventListener('click', (e) => {
      e.stopPropagation();
      openLogSafe(b.dataset.log);
    }));
    // 整行可点：用户习惯点行而不是只点最右侧箭头
    const rows = $('#lg-rows');
    rows.onclick = (e) => {
      if (e.target.closest('button, a, input, select, label')) return;
      const tr = e.target.closest('tr[data-row]');
      if (tr && tr.dataset.row) openLogSafe(tr.dataset.row);
    };
  };

  $('#lg-apply').addEventListener('click', () => {
    f.logRange = $('#lg-range').value; f.logTarget = $('#lg-target').value;
    f.logStatus = $('#lg-status').value; f.logKind = $('#lg-kind').value;
    f.logQ = $('#lg-q').value.trim();
    load(1);
  });
  $('#lg-q').addEventListener('keydown', (e) => { if (e.key === 'Enter') $('#lg-apply').click(); });
  $('#log-export').addEventListener('click', () => {
    const qs = new URLSearchParams({ range: f.logRange });
    if (f.logTarget) qs.set('target', f.logTarget);
    if (f.logStatus) qs.set('status', f.logStatus);
    if (f.logKind) qs.set('kind', f.logKind);
    if (f.logQ) qs.set('q', f.logQ);
    window.location = '/admin/api/messages/export.csv?' + qs.toString();
  });
  await load(1);
}

async function openLog(id) {
  const d = await api('/messages/' + id);
  state.currentLog = d;
  const m = d.message;
  $('#log-head').innerHTML = `<div class="inline" style="gap:8px;margin-bottom:3px">${msgStatus(m.status)}
      <span class="mono dim" style="font-size:11px">${esc(m.id)}</span>
      <button class="icon-btn" style="width:22px;height:22px" data-copy="${esc(m.id)}" title="复制 request id">${icon('i-copy')}</button></div>
    <h2 style="font-size:14px">${esc(m.title || (m.content || '').split('\n')[0].slice(0, 40) || '(无标题)')}</h2>
    <p>${fmtFull(m.created_at)} · target <span class="mono" style="font-size:11px">${esc(m.target)}</span> · 耗时 ${fmtDur(m.duration_ms)}${m.fallback_used ? ' · 兜底已触发' : ''}</p>`;

  const ds = d.deliveries || [];
  const attempts = ds.length;
  const okCount = ds.filter((x) => x.status === 'success').length;
  const failCount = ds.filter((x) => x.status === 'failed').length;
  const notice = failCount ? `<div class="notice ${m.fallback_used ? 'notice--warn' : 'notice--err'}" style="margin-bottom:14px">${icon('i-alert')}
      <div><b>${failCount} 个通道失败${m.fallback_used ? `，已转投兜底通道 ${esc(m.fallback_name || '')}` : ''}。</b>
      调用方收到 <span class="mono" style="font-size:11px">${m.status === 'partial_failed' ? '207 / errcode 2001' : m.fallback_used ? '200 / errcode 0' : '500 / errcode 6002'}</span>。</div></div>` : '';

  $('#log-body').innerHTML = `
    ${notice}
    <div class="msg-block" style="margin-bottom:6px">
      <div class="h">${icon('i-send')}消息全文 · 纯文本 · ${m.content_len} 字符
        <div class="r"><button class="btn btn-sm btn-quiet" data-copy="${esc(m.content)}">复制</button></div></div>
      <pre>${esc((m.title ? '【' + m.title + '】\n' : '') + (m.content || '') + (m.link ? '\n\n' + m.link : ''))}</pre>
    </div>
    <div class="inline" style="gap:6px;margin-bottom:18px;flex-wrap:wrap">
      ${m.title ? `<span class="tag">title</span><span class="muted" style="font-size:11.5px">${esc(m.title)}</span>` : ''}
      ${m.link ? `<span class="tag">link</span><span class="mono dim" style="font-size:11px">${esc(m.link)}</span>` : ''}
      <span class="tag">wait</span><span class="mono dim" style="font-size:11px">${esc(m.wait_level || 'normal')} (${m.wait_applied_ms}ms)</span>
      ${m.retry_of ? `<span class="tag">retry_of</span><span class="mono dim" style="font-size:11px">${esc(m.retry_of)}</span>` : ''}</div>

    <div class="sec-t" style="margin-top:0"><h2>投递明细</h2><span class="sub">${attempts} 次尝试 · ${okCount} 成功 · ${failCount} 失败</span></div>
    <div class="tl">${ds.map((x) => `<div class="tl-item">
      <div class="tl-rail"><span class="tl-dot ${x.status === 'success' ? 'ok' : x.status === 'failed' ? 'err' : 'warn'}"></span></div>
      <div class="tl-body"><div class="tl-top">${typeBadge(x.channel_type, true)}<b>${esc(x.channel_name || '(已删除)')}</b>
        <span class="tag">${esc(x.phase)}</span><span class="tag tag--mono">#${x.attempt}</span>
        ${x.status === 'success' ? '<span class="st st--ok"><i></i>成功</span>' : x.status === 'failed' ? '<span class="st st--err"><i></i>失败</span>' : `<span class="st st--idle"><i></i>${esc(x.skip_reason || '跳过')}</span>`}
        <span class="tl-ms">${fmtDur(x.latency_ms)}</span></div>
      <div class="tl-meta">${x.http_status ? 'HTTP ' + x.http_status : 'HTTP —'}${x.platform_msg_id ? ' · msgid ' + esc(x.platform_msg_id) : ''}${x.truncated ? ' · 已截断' : ''}${x.error_code ? ' · error_code ' + esc(x.error_code) : ''}</div>
      ${x.error_msg ? `<div class="tl-err">${esc(x.error_msg)}</div>` : ''}</div></div>`).join('') || '<div class="hint">没有投递记录</div>'}</div>

    <div class="hr"></div>
    <dl class="kv">
      <dt>request_id</dt><dd class="mono">${esc(m.id)}</dd>
      <dt>kind</dt><dd>${esc(m.kind)}</dd>
      <dt>来源 IP</dt><dd class="mono">${esc(m.source_ip || '—')}</dd>
      <dt>X-Source</dt><dd class="mono">${esc(m.source || '—')}</dd>
      <dt>User-Agent</dt><dd class="mono" style="font-size:11px">${esc(m.user_agent || '—')}</dd>
      <dt>关联重发</dt><dd>${(d.retries || []).length ? (d.retries || []).map((x) => `<a href="#" data-relog="${esc(x)}">${esc(x.slice(0, 12))}…</a>`).join('、') : '—'}</dd>
    </dl>`;

  const canRetry = d.can_retry;
  $('#log-retry-failed').style.display = canRetry ? '' : 'none';
  $('#log-retry-all').style.display = canRetry ? '' : 'none';
  $('#log-retry-failed').onclick = () => retryLog(id, 'failed');
  $('#log-retry-all').onclick = () => retryLog(id, 'all');
  openDrawer('dw-log');
}

// openLog 是 async，未捕获的异常在浏览器里完全静默（点一下什么都不发生）。
// 统一走这里，失败必有提示。
async function openLogSafe(id) {
  try {
    await openLog(id);
  } catch (e) {
    toast('打开明细失败：' + (e && e.message ? e.message : '未知错误'), 'err');
  }
}

async function retryLog(id, scope) {
  const label = scope === 'failed' ? '仅失败通道' : '全部通道';
  confirmDialog('确认重发？', `将向${label}重新投递同一条消息，生成一条新的日志记录（retry_of 指向原记录）。`, async () => {
    toast('正在重发…', 'warn');
    const r = await api(`/messages/${id}/retry`, { method: 'POST', body: { scope } });
    toast(r.errcode === 0 ? '重发完成' : `重发结果：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
    closeDrawers();
    navigate('#/logs');
  }, '重发');
}

/* ---------------- Token ---------------- */

async function viewToken(host) {
  const t = await api('/token');
  let plain = '';
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: '配置 / Token', title: '调用 Token', sub: '全局唯一，用于所有 API 调用。校验用 SHA-256 摘要，明文以主密钥加密存储，可随时点眼睛查看。',
      actions: `<a class="btn btn-line" href="#/docs">${icon('i-book')}接入指南</a>` })}
    <div class="content"><div class="wrap">
      <div class="card"><div class="card-head"><h3>当前 Token</h3>
        <div class="r">${t.set ? '<span class="st st--ok"><i></i>已设置</span>' : '<span class="st st--err"><i></i>未生成</span>'}</div></div>
        <div class="card-body">
          <div class="tok-row">
            <div class="tok-box">
              <span class="tok-val mono" id="tk-val" role="button" tabindex="0" title="点击复制 Token">${esc(t.masked)}</span>
              <span class="tok-acts">
                <button class="icon-btn" id="tk-eye" type="button" title="显示 Token" aria-label="显示 Token" aria-pressed="false"${t.set ? '' : ' disabled'}>${icon('i-eye')}</button>
                <button class="icon-btn" id="tk-copy" type="button" title="复制 Token" aria-label="复制 Token"${t.set ? '' : ' disabled'}>${icon('i-copy')}</button>
              </span>
            </div>
            <button class="btn btn-danger" id="tk-reset">${icon('i-refresh')}重置 Token</button>
          </div>
          <p class="hint" style="margin-top:8px">默认隐藏；点眼睛显示明文，点 Token 本体或右侧复制按钮均可复制。每次查看明文都会写入审计日志。</p>
          <div class="hr"></div>
          <div class="grid g4" style="gap:18px">
            <div><div class="kpi-t">创建时间</div><div style="font-size:13px;font-weight:550;margin-top:5px">${t.created_at ? fmtFull(t.created_at) : '—'}</div>
              <div class="hint" style="margin-top:1px">${relTime(t.created_at)}</div></div>
            <div><div class="kpi-t">最后使用</div><div style="font-size:13px;font-weight:550;margin-top:5px">${t.last_used_at ? relTime(t.last_used_at) : '—'}</div>
              <div class="hint" style="margin-top:1px">${t.last_used_at ? fmtFull(t.last_used_at) : '尚无调用'}</div></div>
            <div><div class="kpi-t">最后来源 IP</div><div class="mono" style="font-size:13px;font-weight:550;margin-top:5px">${esc(t.last_used_ip || '—')}</div>
              <div class="hint" style="margin-top:1px">用于判断是否被滥用</div></div>
            <div><div class="kpi-t">累计调用</div><div class="num" style="font-size:20px;font-weight:600;letter-spacing:-.03em;margin-top:1px">${fmtNum(t.call_count)}</div>
              <div class="hint" style="margin-top:1px">首次使用至今</div></div>
          </div></div></div>

      <div class="split" style="margin-top:14px">
        <div class="card"><div class="card-head"><h3>最近 10 次调用来源</h3><span class="sub">用于判断是否被滥用</span></div>
          <div class="tbl-wrap"><table class="tbl"><thead><tr><th>时间</th><th>来源 IP</th><th>X-Source</th><th class="r">结果</th></tr></thead>
            <tbody>${(t.recent || []).length ? t.recent.map((r) => `<tr><td class="num muted">${fmtTime(r.created_at)}</td>
              <td class="mono" style="font-size:11.5px">${esc(r.ip || '—')}</td>
              <td>${r.source ? `<span class="tag tag--mono">${esc(r.source)}</span>` : '<span class="dim">—</span>'}</td>
              <td class="r">${msgStatus(r.status)}</td></tr>`).join('') : '<tr><td colspan="4"><div class="hint" style="padding:14px 0">暂无调用记录</div></td></tr>'}</tbody></table></div></div>

        <div class="stack">
          <div class="card"><div class="card-head"><h3>接入示例</h3><div class="r"><button class="btn btn-quiet btn-sm" data-copy-el="tk-curl">复制</button></div></div>
            <div class="card-body" style="padding:12px"><div class="code" style="font-size:10.5px;line-height:1.65" id="tk-curl"><span class="c"># 一行接入</span>
curl -X POST ${esc(location.origin)}/api/v1/notify \\
  -H <span class="s">"Authorization: Bearer nh_…"</span> \\
  -H <span class="s">"Content-Type: application/json"</span> \\
  -d <span class="s">'{"target":"ops","content":"hello"}'</span></div>
            <a class="btn btn-quiet btn-sm" style="width:100%;justify-content:center;margin-top:8px" href="#/docs">查看完整接入指南${icon('i-chev')}</a></div></div>
          <div class="card"><div class="card-head"><h3>安全建议</h3></div>
            <div class="card-body" style="font-size:11.5px;color:var(--ink-3);line-height:1.8">
              <div class="inline" style="align-items:flex-start;gap:8px;margin-bottom:8px"><span class="dot dot--ok" style="margin-top:6px"></span><span>Token 泄露影响全通道，怀疑泄露请立即重置。</span></div>
              <div class="inline" style="align-items:flex-start;gap:8px;margin-bottom:8px"><span class="dot dot--ok" style="margin-top:6px"></span><span>反向代理叠加 IP 白名单或 Basic Auth 双保险。</span></div>
              <div class="inline" style="align-items:flex-start;gap:8px"><span class="dot dot--ok" style="margin-top:6px"></span><span>来源 IP 出现陌生地址时，先查审计日志再决定。</span></div></div></div>
        </div>
      </div>
    </div></div></section>`;

  const tkVal = $('#tk-val');
  const tkEye = $('#tk-eye');
  const revealed = { on: false };
  const getPlain = async () => {
    if (!plain) {
      const r = await api('/token/reveal', { method: 'POST', body: {} });
      plain = r.token;
    }
    return plain;
  };
  const show = (on) => {
    revealed.on = on;
    tkVal.textContent = on ? plain : t.masked;
    tkVal.classList.toggle('on', on);
    tkEye.innerHTML = icon(on ? 'i-eye-off' : 'i-eye');
    tkEye.title = on ? '隐藏 Token' : '显示 Token';
    tkEye.setAttribute('aria-label', tkEye.title);
    tkEye.setAttribute('aria-pressed', on ? 'true' : 'false');
  };
  const toggle = async () => {
    if (revealed.on) { show(false); return; }
    try { await getPlain(); show(true); }
    catch (e) { toast(e.message, 'err'); }
  };
  const copy = async () => {
    try { copyText(await getPlain()); }
    catch (e) { toast(e.message, 'err'); }
  };
  tkEye.addEventListener('click', toggle);
  tkVal.addEventListener('click', copy);
  tkVal.addEventListener('keydown', (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); copy(); } });
  $('#tk-copy').addEventListener('click', copy);
  $('#tk-reset').addEventListener('click', () => { $('#reset-word').value = ''; $('#reset-err').style.display = 'none'; openModal('md-token-reset'); });
  $('#do-reset').addEventListener('click', async () => {
    if ($('#reset-word').value.trim() !== 'RESET') { $('#reset-err').style.display = 'flex'; return; }
    try {
      const r = await api('/token/reset', { method: 'POST', body: { confirm: 'RESET' } });
      plain = '';
      closeModals();
      $('#reveal-token').textContent = r.token;
      $('#reveal-copy').onclick = () => copyText(r.token);
      $('#reveal-download').onclick = () => downloadText('notify-hub-token.txt', r.token + '\n');
      openModal('md-reveal');
      toast('Token 已重置，旧值立即失效', 'warn');
      navigate('#/token');
    } catch (e) { toast(e.message, 'err'); }
  });
}

/* ---------------- 设置 ---------------- */

async function viewSettings(host) {
  const d = await api('/settings');
  const s = d.settings;
  const num = (k) => Number(s[k] || 0);
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: '配置 / 系统', title: '系统设置', sub: '全部设置均为热加载，保存后 2 秒内生效，无需重启。兜底与自检已迁至独立页面。',
      actions: `<a class="btn btn-line" href="#/fallback">${icon('i-shield')}兜底设置</a>` })}
    <div class="content"><div class="wrap">
      <div class="card" style="padding:0 20px">
        <div class="set-sec"><div class="l"><h3>投递与重试</h3><p>控制在平台失败时重试几次、每次等多久，以及单通道的总时间预算。</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>默认重试次数</b><span>0–5。按错误类型分级：限流与超时重试，配置类错误不重试。</span></div>
              <div class="ctl"><input class="input num" style="width:80px" id="s-retry" value="${num('retry_max')}"><span class="unit">次</span></div></div>
            <div class="set-row"><div class="info"><b>退避序列</b><span>固定值，与重试次数配合使用。</span></div>
              <div class="ctl"><span class="mono" style="font-size:11.5px;background:var(--surface-2);border:1px solid var(--line-2);border-radius:6px;padding:4px 10px">${esc(s.retry_backoff || '1s,3s')}</span></div></div>
            <div class="set-row"><div class="info"><b>单次请求超时</b><span>一次 HTTP 尝试的上限，必须小于总预算。</span></div>
              <div class="ctl"><input class="input num" style="width:80px" id="s-timeout" value="${num('channel_timeout_ms') / 1000}"><span class="unit">秒</span></div></div>
            <div class="set-row"><div class="info"><b>单通道投递预算</b><span>等待 + 请求 + 退避共用这一份预算，超出即放弃该通道并记 <span class="mono" style="font-size:10.5px">budget_exhausted</span>。</span></div>
              <div class="ctl"><input class="input num" style="width:80px" id="s-budget" value="${num('channel_budget_ms') / 1000}"><span class="unit">秒</span></div></div>
            <div class="set-row"><div class="info"><b>全局 QPS 上限</b><span>落在 API 入口，与通道级令牌桶相互独立。</span></div>
              <div class="ctl"><input class="input num" style="width:80px" id="s-qps" value="${num('global_qps')}"><span class="unit">QPS</span></div></div>
          </div></div>

        <div class="set-sec"><div class="l"><h3>限流等待档位</h3><p>调用方只能选 low / normal / high，填不了毫秒。档位值由这里维护。</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>low</b><span>拿不到令牌立刻失败，适合批量脚本。</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-low" value="${num('wait_low_ms')}"><span class="unit">ms</span></div></div>
            <div class="set-row"><div class="info"><b>normal</b><span>默认档位，缺省等 2 秒。</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-normal" value="${num('wait_normal_ms')}"><span class="unit">ms</span></div></div>
            <div class="set-row"><div class="info"><b>high</b><span>紧急告警使用，可等到约 2 个令牌。</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-high" value="${num('wait_high_ms')}"><span class="unit">ms</span></div></div>
            <div class="set-row"><div class="info"><b>默认档位</b><span>调用方未传 <span class="mono" style="font-size:10.5px">wait</span> 时使用。</span></div>
              <div class="ctl"><select class="select" style="width:120px" id="s-waitlevel">
                ${['low', 'normal', 'high'].map((x) => `<option ${s.wait_default_level === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div></div>
            <div class="notice notice--warn" style="margin-top:8px;padding:8px 10px">${icon('i-alert')}
              <div style="font-size:11.5px">校验规则：<span class="mono" style="font-size:10.5px">0 ≤ low &lt; normal &lt; high ≤ 预算</span>。违反时拒绝保存并指出越界项。</div></div>
          </div></div>

        <div class="set-sec"><div class="l"><h3>重复内容抑制</h3><p>不是幂等：窗口内允许重复，但超出上限直接拒绝，封住失控重试。</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>启用抑制</b><span>关闭后不再有任何拦截行为。</span></div>
              <div class="ctl"><label class="sw"><input type="checkbox" id="s-dedup" ${s.dedup_enabled === 'true' ? 'checked' : ''}><span class="sw-track"></span></label></div></div>
            <div class="set-row"><div class="info"><b>窗口长度</b><span>10–3600 秒。</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-window" value="${num('dedup_window_s')}"><span class="unit">秒</span></div></div>
            <div class="set-row"><div class="info"><b>窗口内上限</b><span>1–20 次，第 n+1 次返回 429 / 5002。</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-dedupmax" value="${num('dedup_max')}"><span class="unit">次</span></div></div>
            <div class="set-row"><div class="info"><b>豁免</b><span>兜底投递、手动重发、兜底自检不计数也不被抑制。</span></div>
              <div class="ctl"><span class="tag tag--accent">已内置</span></div></div>
          </div></div>

        <div class="set-sec"><div class="l"><h3>日志与存储</h3><p>告警正文常含手机号、身份证、邮箱，落库时间越长，PII 留存越多。</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>日志级别</b><span>debug 会增加请求级细节，排障后建议调回。</span></div>
              <div class="ctl"><select class="select" style="width:110px" id="s-loglevel">
                ${['debug', 'info', 'warn', 'error'].map((x) => `<option ${s.log_level === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div></div>
            <div class="set-row"><div class="info"><b>保留天数</b><span>到期由后台任务每日 03:00 清理。</span></div>
              <div class="ctl"><select class="select" style="width:110px" id="s-retention">
                ${[7, 30, 90, 180].map((x) => `<option value="${x}" ${num('retention_days') === x ? 'selected' : ''}>${x} 天</option>`).join('')}</select></div></div>
            <div class="set-row"><div class="info"><b>记录消息正文</b><span>关闭后仅记长度，内容敏感场景使用（关闭后无法手动重发）。</span></div>
              <div class="ctl"><label class="sw"><input type="checkbox" id="s-logcontent" ${s.log_content === 'true' ? 'checked' : ''}><span class="sw-track"></span></label></div></div>
          </div></div>

        <div class="set-sec"><div class="l"><h3>安全与访问</h3><p>改密会立即使所有现存会话失效；trust_proxy 需要重启进程。</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>WebUI 密码</b><span>≥ 12 字符，需含字母与数字。bcrypt cost 10 存储。</span></div>
              <div class="ctl"><button class="btn btn-line btn-sm" id="s-pw">修改密码</button></div></div>
            <div class="set-row"><div class="info"><b>可信代理 trust_proxy</b><span>开启后从 X-Forwarded-For 取首个非私有地址，用于反代后还原真实 IP。<span class="hint--warn">保存即生效</span></span></div>
              <div class="ctl"><label class="sw"><input type="checkbox" id="s-trust" ${s.trust_proxy === 'true' ? 'checked' : ''}><span class="sw-track"></span></label></div></div>
          </div></div>
      </div>

      <div class="save-bar">
        <span class="st st--info"><i></i>修改后点击保存</span>
        <span class="hint">保存后 2s 内热加载，无需重启。</span>
        <div style="margin-left:auto;display:flex;gap:8px">
          <button class="btn btn-quiet" id="s-reload">放弃</button>
          <button class="btn btn-primary" id="s-save">保存更改</button></div>
      </div>
    </div></div></section>`;

  $('#s-reload').addEventListener('click', () => navigate('#/settings'));
  $('#s-pw').addEventListener('click', () => { $('#pw-old').value = ''; $('#pw-new').value = ''; $('#pw-new2').value = ''; $('#pw-err').style.display = 'none'; openModal('md-password'); });
  $('#s-save').addEventListener('click', async () => {
    const body = {
      retry_max: Number($('#s-retry').value),
      channel_timeout_ms: Math.round(Number($('#s-timeout').value) * 1000),
      channel_budget_ms: Math.round(Number($('#s-budget').value) * 1000),
      global_qps: Number($('#s-qps').value),
      wait_low_ms: Number($('#s-low').value),
      wait_normal_ms: Number($('#s-normal').value),
      wait_high_ms: Number($('#s-high').value),
      wait_default_level: $('#s-waitlevel').value,
      dedup_enabled: $('#s-dedup').checked,
      dedup_window_s: Number($('#s-window').value),
      dedup_max: Number($('#s-dedupmax').value),
      log_level: $('#s-loglevel').value,
      retention_days: Number($('#s-retention').value),
      log_content: $('#s-logcontent').checked,
      trust_proxy: $('#s-trust').checked,
    };
    try { await api('/settings', { method: 'PUT', body }); toast('设置已保存，2s 内生效'); }
    catch (e) { toast(e.message, 'err'); }
  });
}

/* ---------------- 审计 ---------------- */

async function viewAudit(host) {
  const a = state.audit;
  const d = await api(`/audit?range=${a.range}&object_type=${encodeURIComponent(a.object_type)}&actor=${encodeURIComponent(a.actor)}`);
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: '配置 / 审计', title: '审计日志', sub: '所有写操作留痕：通道、分组、兜底、Token、密码、登录。只读，保留 180 天。' })}
    <div class="content"><div class="wrap">
      <div class="card">
        <div class="filters">
          <div class="field"><select id="a-type"><option value="">全部对象</option>
            ${['channel', 'group', 'setting', 'token', 'session', 'message'].map((x) => `<option ${a.object_type === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div>
          <div class="field"><select id="a-actor"><option value="">全部操作人</option>
            ${['webui', 'api', 'system'].map((x) => `<option ${a.actor === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div>
          <div class="field">${icon('i-clock')}<select id="a-range">
            <option value="today" ${a.range === 'today' ? 'selected' : ''}>今天</option>
            <option value="7d" ${a.range === '7d' ? 'selected' : ''}>近 7 天</option>
            <option value="30d" ${a.range === '30d' ? 'selected' : ''}>近 30 天</option></select></div>
          <div class="spacer"></div><span class="hint">保留 180 天 · 不可通过 WebUI 删除</span></div>
        <div class="tbl-wrap"><table class="tbl"><thead><tr>
          <th style="width:14%">时间</th><th style="width:10%">操作人</th><th style="width:16%">动作</th>
          <th style="width:26%">对象</th><th style="width:14%">IP</th><th class="r"></th></tr></thead>
          <tbody>${d.items.length ? d.items.map((x) => `<tr>
            <td class="num muted">${fmtTime(x.created_at)}</td>
            <td><span class="tag">${esc(x.actor)}</span></td>
            <td><span class="mono" style="font-size:11.5px">${esc(x.action)}</span></td>
            <td>${esc(x.object_type)} <span class="dim">${esc(x.object_id || '')}</span></td>
            <td class="mono muted" style="font-size:11.5px">${esc(x.ip || '—')}</td>
            <td class="r">${x.before_json || x.after_json ? `<button class="icon-btn" data-expand="${esc(x.id)}">${icon('i-chev')}</button>` : ''}</td></tr>
            ${x.before_json || x.after_json ? `<tr id="exp-${esc(x.id)}" style="display:none"><td colspan="6" style="padding:0 16px 14px;background:var(--surface-2)">
              <div class="grid g2" style="gap:10px">
                <div><div class="hint" style="margin-bottom:4px">变更前</div><div class="code" style="font-size:10.5px">${esc(x.before_json || '—')}</div></div>
                <div><div class="hint" style="margin-bottom:4px">变更后</div><div class="code" style="font-size:10.5px">${esc(x.after_json || '—')}</div></div></div>
              <div class="hint" style="margin-top:8px">User-Agent: ${esc(x.user_agent || '—')}</div></td></tr>` : ''}`).join('')
            : '<tr><td colspan="6"><div class="hint" style="padding:18px 0">该条件下没有审计记录</div></td></tr>'}</tbody></table></div>
      </div>
    </div></div></section>`;

  $$('[data-expand]').forEach((b) => b.addEventListener('click', () => {
    const row = $('#exp-' + b.dataset.expand);
    if (row) row.style.display = row.style.display === 'none' ? '' : 'none';
  }));
  const apply = () => { state.audit = { object_type: $('#a-type').value, actor: $('#a-actor').value, range: $('#a-range').value }; navigate('#/audit'); };
  $('#a-type').addEventListener('change', apply);
  $('#a-actor').addEventListener('change', apply);
  $('#a-range').addEventListener('change', apply);
}

/* ---------------- 接入指南 ---------------- */

async function viewDocs(host) {
  const origin = location.origin;
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: '参考 / 接入', title: '接入指南', sub: '一个端点、一份 Token、一行 JSON。所有平台差异由网关吸收。',
      actions: `<a class="btn btn-line" href="#/token">${icon('i-key')}获取 Token</a>` })}
    <div class="content"><div class="wrap">
      <div class="split" style="grid-template-columns:minmax(0,1fr) 240px">
        <div class="stack">
          <div class="card"><div class="card-head"><h3>快速开始</h3><span class="sub">POST /api/v1/notify</span></div>
            <div class="card-body"><div class="code"><span class="k">curl</span> -X POST ${esc(origin)}/api/v1/notify \\
  -H <span class="s">"Authorization: Bearer nh_1a1c…"</span> \\
  -H <span class="s">"Content-Type: application/json"</span> \\
  -H <span class="s">"X-Source: ci"</span> \\
  -d <span class="s">'{
    "target": "ops",
    "title": "构建失败",
    "content": "仓库: demo-api\\n分支: main\\n耗时: 2m14s",
    "link": "https://ci.example.com/build/1287",
    "wait": "high"
  }'</span></div>
              <p class="hint" style="margin-top:10px"><b style="color:var(--ink-2)">target 不用说明是通道还是分组</b>，系统按命名空间自动识别。写组名则向组内所有启用通道并发投递。</p></div></div>

          <div class="card"><div class="card-head"><h3>请求字段</h3></div>
            <div class="tbl-wrap"><table class="tbl"><thead><tr><th style="width:18%">字段</th><th style="width:14%">类型</th><th style="width:10%">必填</th><th>说明</th></tr></thead>
              <tbody>
                <tr><td class="mono" style="font-size:11.5px">target</td><td class="muted">string</td><td><span class="st st--warn"><i></i>是</span></td><td class="hint" style="font-size:11.5px">1–64 字符。分组名或通道名，全局唯一，不区分大小写。</td></tr>
                <tr><td class="mono" style="font-size:11.5px">content</td><td class="muted">string</td><td><span class="st st--warn"><i></i>是</span></td><td class="hint" style="font-size:11.5px">1–4000 字符，纯文本，不做标记解析。仅空格视为缺失。</td></tr>
                <tr><td class="mono" style="font-size:11.5px">title</td><td class="muted">string</td><td><span class="dim">否</span></td><td class="hint" style="font-size:11.5px">≤ 120 字符。群聊拼在正文首行。</td></tr>
                <tr><td class="mono" style="font-size:11.5px">link</td><td class="muted">string</td><td><span class="dim">否</span></td><td class="hint" style="font-size:11.5px">≤ 2048 字符，必须 http(s)，追加在正文末尾。</td></tr>
                <tr><td class="mono" style="font-size:11.5px">wait</td><td class="muted">enum</td><td><span class="dim">否</span></td><td class="hint" style="font-size:11.5px"><span class="mono" style="font-size:10.5px">low / normal / high</span>，默认 normal。令牌桶打满时的等待档位。</td></tr>
                <tr><td class="mono" style="font-size:11.5px">content_type</td><td class="muted">string</td><td><span class="dim">否</span></td><td class="hint" style="font-size:11.5px">本期仅接受 <span class="mono" style="font-size:10.5px">text</span>，传其他值返回 400。</td></tr>
              </tbody></table></div>
            <div class="card-foot">未知字段一律忽略，不会报错；<span class="mono" style="font-size:11px">target_type</span> 与 <span class="mono" style="font-size:11px">wait_ms</span> 会被静默忽略。</div></div>

          <div class="card"><div class="card-head"><h3>响应与元信息</h3><span class="sub">body 极简，元信息走响应头</span></div>
            <div class="card-body"><div class="grid g2" style="gap:12px">
              <div><div class="hint" style="margin-bottom:5px">成功 · 200</div><div class="code" style="font-size:10.5px">{<span class="k">"errcode"</span>: 0, <span class="k">"errmsg"</span>: <span class="s">"ok"</span>}</div></div>
              <div><div class="hint" style="margin-bottom:5px">部分失败 · 207</div><div class="code" style="font-size:10.5px">{<span class="k">"errcode"</span>: 2001,
 <span class="k">"errmsg"</span>: <span class="s">"partial failed: qq-main"</span>}</div></div></div>
              <div class="hr"></div>
              <div class="grid g2" style="gap:10px">
                <div class="inline" style="gap:8px;align-items:flex-start"><span class="tag tag--mono">X-Request-Id</span><span class="hint">每个响应的 ULID，用于在日志页检索全链路。</span></div>
                <div class="inline" style="gap:8px;align-items:flex-start"><span class="tag tag--mono">X-Fallback-Used</span><span class="hint">仅触发兜底时出现，值为兜底通道名。</span></div>
                <div class="inline" style="gap:8px;align-items:flex-start"><span class="tag tag--mono">Retry-After</span><span class="hint">仅 429，正整数秒。</span></div>
                <div class="inline" style="gap:8px;align-items:flex-start"><span class="tag tag--mono">X-Source</span><span class="hint">请求头，可选，≤32 字符，仅用于日志归因。</span></div></div></div></div>

          <div class="card"><div class="card-head"><h3>错误码</h3><span class="sub">判断 errcode == 0 即可</span></div>
            <div class="tbl-wrap"><table class="tbl"><thead><tr><th style="width:12%">errcode</th><th style="width:10%">HTTP</th><th style="width:30%">errmsg</th><th>含义</th></tr></thead>
              <tbody>
                ${[
                  ['0', '200', 'ok', '全部成功（含兜底成功）'],
                  ['2001', '207', 'partial failed: a, b', '部分通道失败，errmsg 列出失败通道'],
                  ['1004', '400', 'content too long (max 4000)', '正文超长，截断后重试'],
                  ['1008', '400', 'invalid wait', '档位不在 low / normal / high 内'],
                  ['3002', '401', 'invalid token', 'Token 不匹配，检查是否已重置'],
                  ['4001', '404', 'target not found', '用 /api/v1/targets 核对名称'],
                  ['5002', '429', 'duplicate suppressed (4/60s)', '窗口内同内容超上限，读 Retry-After'],
                  ['6002', '500', 'all channels failed', '含兜底在内全部失败，查日志'],
                ].map(([c, h, m, d]) => `<tr><td class="mono">${c}</td>
                  <td><span class="st st--${h === '200' ? 'ok' : h === '207' || h === '429' ? 'warn' : h === '401' ? 'err' : h === '404' ? 'idle' : 'err'}"><i></i>${h}</span></td>
                  <td class="mono" style="font-size:11px">${esc(m)}</td><td class="hint" style="font-size:11.5px">${d}</td></tr>`).join('')}
              </tbody></table></div></div>

          <div class="card"><div class="card-head"><h3>发送前自检</h3><span class="sub">GET /api/v1/targets</span></div>
            <div class="card-body"><p class="hint" style="margin-bottom:10px;font-size:12px">避免因拼错名字吃 404。返回扁平列表，用 <span class="mono" style="font-size:11px">kind</span> 区分通道与分组，不含任何密钥。</p>
              <div class="code" style="font-size:10.5px">{ <span class="k">"targets"</span>: [
  { <span class="k">"name"</span>: <span class="s">"ops"</span>, <span class="k">"kind"</span>: <span class="s">"group"</span>, <span class="k">"total_channels"</span>: 2, <span class="k">"enabled_channels"</span>: 2 },
  { <span class="k">"name"</span>: <span class="s">"qq-main"</span>, <span class="k">"kind"</span>: <span class="s">"channel"</span>, <span class="k">"type"</span>: <span class="s">"qq_bot"</span>, <span class="k">"status"</span>: <span class="s">"ok"</span> }
] }</div></div></div>
        </div>

        <div class="stack" style="position:sticky;top:100px">
          <div class="card"><div class="card-head"><h3>提示</h3></div>
            <div class="card-body tight"><p class="hint" style="font-size:11.5px;line-height:1.7">调用方 HTTP 超时应设为 <b style="color:var(--ink)">≥ 40 秒</b>：单通道预算 15s，重试与兜底后最坏约 30s。</p>
              <div class="hr" style="margin:10px 0"></div>
              <p class="hint" style="font-size:11.5px;line-height:1.7">超时后重试会产生重复消息——平台不支持幂等。网关以「重复内容抑制」封顶。</p></div></div>
          <div class="card"><div class="card-head"><h3>本期平台</h3></div>
            <div class="card-body tight"><span class="st st--info"><i></i>QQ 官方机器人</span>
              <p class="hint" style="font-size:11.5px;margin-top:8px;line-height:1.7">其余 7 个平台在后续版本接入，接入方式与服务端契约不变。</p></div></div>
        </div>
      </div>
    </div></div></section>`;
}

/* ---------------- 抽屉 / 弹窗 / 通用交互 ---------------- */

function openDrawer(id) {
  closeDrawers();
  $('#scrim').classList.add('on');
  const el = document.getElementById(id);
  el.classList.add('on');
  document.body.style.overflow = 'hidden';
}
function closeDrawers() {
  dismissQQAux(true);
  $$('.drawer.on').forEach((d) => d.classList.remove('on'));
  if (!document.querySelector('.modal.on')) {
    $('#scrim').classList.remove('on');
    document.body.style.overflow = '';
  }
}
function openModal(id) {
  closeModals();
  $('#scrim').classList.add('on');
  document.getElementById(id).classList.add('on');
  document.body.style.overflow = 'hidden';
}
function closeModals() {
  $$('.modal.on').forEach((m) => m.classList.remove('on'));
  if (!document.querySelector('.drawer.on')) {
    $('#scrim').classList.remove('on');
    document.body.style.overflow = '';
  }
}

function confirmDialog(title, desc, onOk, okLabel = '确认') {
  $('#md-confirm-t').textContent = title;
  $('#md-confirm-d').textContent = desc;
  $('#md-confirm-body').innerHTML = '';
  $('#md-confirm-ok').textContent = okLabel;
  $('#md-confirm-ok').onclick = async () => {
    $('#md-confirm-ok').disabled = true;
    try { await onOk(); closeModals(); }
    catch (e) { toast(e.message, 'err'); }
    $('#md-confirm-ok').disabled = false;
  };
  openModal('md-confirm');
}

function copyText(text) {
  if (navigator.clipboard && window.isSecureContext) {
    navigator.clipboard.writeText(text).then(() => toast('已复制')).catch(() => fallbackCopy(text));
  } else fallbackCopy(text);
}
function fallbackCopy(text) {
  const ta = document.createElement('textarea');
  ta.value = text; ta.style.position = 'fixed'; ta.style.opacity = '0';
  document.body.appendChild(ta); ta.select();
  try { document.execCommand('copy'); toast('已复制'); } catch (_) { toast('复制失败，请手动选择', 'err'); }
  ta.remove();
}
function downloadText(name, text) {
  const blob = new Blob([text], { type: 'text/plain;charset=utf-8' });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob); a.download = name; a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 2000);
}

/* ---------------- 全局事件委托 ---------------- */

document.addEventListener('click', (e) => {
  const t = e.target.closest('[data-close]');
  if (t) { closeDrawers(); closeModals(); return; }
  const copy = e.target.closest('[data-copy]');
  if (copy) { copyText(copy.dataset.copy); return; }
  const copyEl = e.target.closest('[data-copy-el]');
  if (copyEl) {
    const el = document.getElementById(copyEl.dataset.copyEl);
    if (el) copyText(el.innerText);
    return;
  }
  const reveal = e.target.closest('[data-reveal]');
  if (reveal) {
    const input = document.getElementById(reveal.dataset.reveal);
    if (input) {
      const show = input.type === 'password';
      input.type = show ? 'text' : 'password';
      reveal.textContent = show ? '隐藏' : '显示';
    }
    return;
  }
  const revealEl = e.target.closest('[data-reveal-el]');
  if (revealEl) {
    const input = document.getElementById(revealEl.dataset.revealEl);
    if (input) {
      const show = input.type === 'password';
      setSecretVisible(show);
    }
    return;
  }
  const relog = e.target.closest('[data-relog]');
  if (relog) { e.preventDefault(); openLogSafe(relog.dataset.relog); return; }
});
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') { closeDrawers(); closeModals(); }
});

$('#ch-save').addEventListener('click', () => saveChannel(false));
$('#ch-test').addEventListener('click', () => saveChannel(true));
$('#ch-name').addEventListener('input', updateCurl);
$('#ch-target-type').addEventListener('click', (e) => {
  const b = e.target.closest('[data-tt]');
  if (!b) return;
  $$('#ch-target-type button').forEach((x) => x.classList.toggle('on', x === b));
  const c2c = b.dataset.tt === 'c2c';
  $('#ch-target-label').textContent = c2c ? '用户 openid' : '群 openid';
  $('#ch-target-id').placeholder = c2c ? 'user_openid' : 'group_openid';
  const h = $('#ch-target-type-hint');
  if (h) h.textContent = targetTypeHint(b.dataset.tt);
  $('#ch-target-type').classList.remove('guide-pulse');
});
$('#g-save').addEventListener('click', saveGroup);

// QQ 助手：获取 openid / 扫码创建机器人
$('#ch-target-fetch').addEventListener('click', startQQDiscover);
$('#ch-target-type-fetch').addEventListener('click', startQQDiscover);
$('#ch-qr-create').addEventListener('click', startQQQR);
$('#qq-disc-cancel').addEventListener('click', () => {
  const wasRunning = !!qqAux.discoverId;
  dismissQQAux(true);
  if (wasRunning) toast('已取消');
});
$('#qq-disc-retry').addEventListener('click', startQQDiscover);
$('#qq-qr-close').addEventListener('click', () => dismissQQAux(true));
$('#qq-qr-retry').addEventListener('click', startQQQR);
$('#qq-mask').addEventListener('click', () => dismissQQAux(true));

$('#pw-save').addEventListener('click', async () => {
  const oldPw = $('#pw-old').value, n1 = $('#pw-new').value, n2 = $('#pw-new2').value;
  const err = $('#pw-err');
  err.style.display = 'none';
  if (n1 !== n2) { err.textContent = '两次输入的新密码不一致'; err.style.display = 'flex'; return; }
  try {
    await api('/password', { method: 'POST', body: { old: oldPw, new: n1 } });
    closeModals();
    toast('密码已修改，请重新登录', 'warn');
    state.me = null;
    setTimeout(() => renderLogin(), 600);
  } catch (e) { err.textContent = e.message; err.style.display = 'flex'; }
});
