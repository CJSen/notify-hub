/* notify-hub 控制台 · 原生 JS，无构建步骤 */
'use strict';

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
// 内置图标统一带 .i 兜底尺寸：外部雪碧图 <use> 不含宽高，
// 裸 svg 会被当作 300×150 的替换元素，撑爆父级（曾导致侧边栏用户区变形）。
// 插件图标不走 sprite：运行时解析成独立的内联 <svg> 直接渲染（见 providerIcon）。
const icon = (id, cls = '') => `<svg class="i${cls ? ' ' + cls : ''}" aria-hidden="true"><use href="/assets/icons.svg#${id}"/></svg>`;
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
// 统一生成调用 curl：token 用占位符，避免把明文/摘要复制出去
function notifyCurl(target) {
  return `curl -X POST ${location.origin}/api/v1/notify \\\n  -H "Authorization: Bearer $NH_TOKEN" \\\n  -H "Content-Type: application/json" \\\n  -d '{"target":"${target}","title":"${$t('连通性测试')}","content":"${$t('来自 notify-hub 的测试消息 · {target}', { target })}"}'`;
}
// 把任意文本安全塞进 data-copy 属性：转义 HTML 特殊字符，换行用实体保留
const copyAttr = (text) => esc(text).replace(/\n/g, '&#10;');

const state = {
  me: null,
  range: '7d',
  channels: [],
  groups: [],
  fallback: null,
  settings: null,
  logs: { items: [], total: 0, page: 1, page_size: 50 },
  filters: { q: '', type: '', tab: '', logRange: 'today', logTarget: '', logStatus: '', logKind: '', logQ: '' },
  audit: { object_type: '', actor: '', range: '7d' },
  providers: [],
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
    throw new Error($t('登录已失效'));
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
  if (!ts) return $t('从未');
  const s = Math.floor(Date.now() / 1000) - ts;
  if (s < 60) return $t('刚刚');
  if (s < 3600) return $t('{n} 分钟前', { n: Math.floor(s / 60) });
  if (s < 86400) return $t('{n} 小时前', { n: Math.floor(s / 3600) });
  if (s < 86400 * 2) return $t('昨天 {time}', { time: fmtTime(ts).slice(6) });
  return $t('{n} 天前', { n: Math.floor(s / 86400) });
}
function fmtDur(ms) {
  if (ms === undefined || ms === null) return '—';
  if (ms < 1000) return `${ms} ms`;
  return `${(ms / 1000).toFixed(1)} s`;
}
function fmtNum(n) { return Number(n || 0).toLocaleString(NH_LOCALE()); }

// 渠道类型 → Provider 元数据由后端 /admin/api/providers 提供，前端不维护平台清单。
// 展示名已由后端按 ?lang= 本地化（翻译在插件 meta.json 的 i18n 块里），这里直接渲染。
function providerOfType(t) { return (state.providers || []).find((p) => p.channel_type === t); }
function typeLabel(t) { const p = providerOfType(t); return p ? p.display_name : t; }
// 平台徽标：插件图标已内联好（providerIcon 在 boot 阶段拉取）就直接用图标，
// 图标缺失时退回平台简称文字，保证任何插件都能渲染出可辨识的标识。
function providerBadge(p) {
  const ic = PROVIDER_ICON_CACHE[p.name];
  if (ic) return `<span class="tbadge tbadge--icon" title="${esc(p.display_name || p.name)}">${ic}</span>`;
  return `<span class="tbadge">${esc(p.short_name || p.display_name || p.name)}</span>`;
}

function typeBadge(t, small = false) {
  const p = providerOfType(t);
  const cls = `tbadge${small ? ' tbadge--sm' : ''}`;
  const ic = p && PROVIDER_ICON_CACHE[p.name];
  if (ic) return `<span class="${cls} tbadge--icon" title="${esc(p.display_name || p.name)}">${ic}</span>`;
  const label = p ? p.short_name || p.display_name || p.name : String(t).slice(0, 2);
  return `<span class="${cls}">${esc(label)}</span>`;
}
function providerForChannel(c) { return (state.providers || []).find((p) => p.channel_type === c.type && p.admin_ui); }

// 渠道平台图标完全由插件自带：从 <admin_url>/<name>.svg 取图形（文件名与插件名一致），
// 解析成自包含的内联 <svg> 直接插入 DOM，不使用 sprite / <use>，主控也不维护任何平台→图标映射。
// 插件未提供或加载失败时回退通用插头图标；文件名不符由 go test 的命名校验兜住。
const PROVIDER_ICON_CACHE = Object.create(null); // name -> 内联 svg 字符串 | null（null 表示已尝试且无图标）

function providerIcon(p) {
  return PROVIDER_ICON_CACHE[p.name] || icon('i-plug');
}

// 把插件 <name>.svg 转成独立可渲染的内联 svg：兼容「整图 svg」与「symbol 容器」两种写法。
// 复制容器上的表现属性（fill/stroke 等）到宿主 svg，否则 symbol 内的继承样式会丢；
// 同时剔除脚本节点与事件属性，避免插件页面往主控注入可执行内容。
function inlineSvgFrom(text, cls = '') {
  let doc;
  try { doc = new DOMParser().parseFromString(text, 'image/svg+xml'); } catch (_) { return null; }
  if (!doc || doc.querySelector('parsererror')) return null;
  const root = doc.documentElement;
  if (!root || root.nodeName.toLowerCase() !== 'svg') return null;
  const src = doc.querySelector('symbol') || root;
  const num = (v) => parseFloat(v);
  let viewBox = src.getAttribute('viewBox') || root.getAttribute('viewBox') || '';
  if (!viewBox) {
    const w = num(src.getAttribute('width')) || num(root.getAttribute('width'));
    const h = num(src.getAttribute('height')) || num(root.getAttribute('height'));
    if (w > 0 && h > 0) viewBox = `0 0 ${w} ${h}`;
  }
  if (!viewBox) return null;
  src.querySelectorAll('script, foreignObject').forEach((n) => n.remove());
  src.querySelectorAll('*').forEach((el) => {
    Array.from(el.attributes).forEach((a) => {
      const n = a.name.toLowerCase();
      if (n.startsWith('on') || ((n === 'href' || n === 'xlink:href') && /^\s*javascript:/i.test(a.value))) {
        el.removeAttribute(a.name);
      }
    });
  });
  const body = Array.from(src.childNodes).map((n) => (n.nodeType === 1 ? n.outerHTML : '')).join('');
  if (!body) return null;
  const PRESENT = ['fill', 'fill-opacity', 'fill-rule', 'stroke', 'stroke-width', 'stroke-opacity', 'stroke-linecap', 'stroke-linejoin', 'stroke-miterlimit', 'clip-rule'];
  const attrs = PRESENT.map((a) => {
    const v = src.getAttribute(a);
    return v === null ? '' : ` ${a}="${esc(v)}"`;
  }).join('');
  return `<svg class="i${cls ? ' ' + cls : ''}" viewBox="${esc(viewBox)}" aria-hidden="true" focusable="false"${attrs}>${body}</svg>`;
}

async function loadProviderIcons() {
  const provs = (state.providers || []).filter((p) => p.admin_ui && p.admin_url);
  await Promise.all(provs.map(async (p) => {
    try {
      const url = p.admin_url.replace(/\/$/, '') + '/' + encodeURIComponent(p.name) + '.svg';
      const res = await fetch(url, { credentials: 'same-origin' });
      PROVIDER_ICON_CACHE[p.name] = res.ok ? inlineSvgFrom(await res.text()) : null;
    } catch (_) { PROVIDER_ICON_CACHE[p.name] = null; /* 插件无图标或加载失败：保持回退 */ }
  }));
}

// 打开平台管理页面并定位到某个通道：mode=edit 可编辑，mode=view 只读明细。
function openChannelPage(c, mode) {
  const p = providerForChannel(c);
  if (!p) { toast($t('该平台未提供独立管理页面'), 'err'); return; }
  location.hash = '#/p/' + encodeURIComponent(p.name) + '?' + mode + '=' + encodeURIComponent(c.id);
}

const MSG_STATUS = {
  succeeded: [$t('成功'), 'ok'],
  fallback_succeeded: [$t('兜底成功'), 'warn'],
  partial_failed: [$t('部分失败'), 'warn'],
  failed: [$t('全部失败'), 'err'],
  rejected: [$t('被抑制'), 'idle'],
  pending: [$t('投递中'), 'info'],
  delivering: [$t('投递中'), 'info'],
};
function msgStatus(st) {
  const v = MSG_STATUS[st] || [st, 'idle'];
  return `<span class="st st--${v[1]}"><i></i>${v[0]}</span>`;
}

function channelHealth(c) {
  if (!c.enabled) return `<span class="st st--idle"><i></i>${$t('已禁用')}</span>`;
  if (c.status === 'ok') return `<span class="st st--ok"><i></i>${$t('正常')}</span>`;
  if (c.status === 'inactive') return `<span class="st st--idle"><i></i>${$t('未激活')}</span>`;
  return `<span class="st st--err"><i></i>${$t('异常')}</span>`;
}

function rateText(s) { return Number(s || 0).toFixed(2).replace(/\.00$/, '') + '%'; }

/* ---------------- 启动 / 登录 / 初始化 ---------------- */

async function boot() {
  let b;
  try {
    b = await fetch('/admin/api/bootstrap', { credentials: 'same-origin' }).then((r) => r.json()).then((d) => d.data);
  } catch (e) {
    $('#root').innerHTML = `<div style="padding:60px;text-align:center">${$t('服务不可达：{msg}', { msg: esc(e.message) })}</div>`;
    return;
  }
  if (!b.setup_done) return renderSetup(b);
  try {
    const res = await fetch('/admin/api/me', { credentials: 'same-origin' });
    if (!res.ok) throw new Error('unauth');
    const data = await res.json();
    state.me = data.data;
    try {
      const l = await api('/providers?lang=' + encodeURIComponent(NH_LANG()));
      state.providers = l.providers || [];
    } catch (_) { /* 元数据缺失时退化为原始类型名 */ }
    await loadProviderIcons(); // 图标内联完成后再渲染侧栏，避免图标闪烁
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
    <div><h1>${$t('一条 Webhook，')}<em>${$t('送到所有 IM')}</em>。</h1><p>${$t('统一的自托管通知网关。一个端点、一份凭据，投递结果可回溯。')}</p></div>
    <div class="foot"><span>${$t('单二进制')}</span><span>${$t('无外部依赖')}</span><span>SQLite WAL</span></div>
  </div>`;
}

function renderLogin(b = {}) {
  // 登出/会话失效时清掉可能残留的抽屉状态，避免登录页被锁滚动
  document.body.classList.remove('ready', 'nav-lock', 'view-full');
  $('#root').innerHTML = `<div class="login on">
    ${loginArt()}
    <div class="login-form">
      ${langSwitch('lang--float')}
      <div class="login-box">
        <h2 class="lg-title">${$t('登录控制台')}</h2>
        <p class="lg-sub">${$t('该实例只有密码，没有用户名。')}</p>
        <form id="login-form" novalidate>
          <div class="f"><label for="lg-pw">${$t('管理密码')}</label>
            <input class="input" id="lg-pw" type="password" placeholder="${$t('输入管理密码')}" autocomplete="current-password"></div>
          <button class="btn btn-primary" type="submit" style="width:100%">${$t('登录')}</button>
        </form>
        <div class="err-msg" id="lg-err" style="display:none;margin-top:10px"></div>
        <div class="meta" style="margin-top:18px"><span>${$t('忘记密码？在服务器执行')} <span class="mono" style="font-size:11px">notify-hub reset-password</span></span></div>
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
      ${langSwitch('lang--float')}
      <div class="login-box">
        <h2 class="lg-title">${$t('首次启动设置')}</h2>
        <p class="lg-sub">${$t('使用启动时打印的一次性 Setup Token 完成初始化。')}</p>
        <form id="setup-form" novalidate>
          <div class="f"><label for="st-token">Setup Token</label>
            <input class="input mono" id="st-token" placeholder="st_…" autocomplete="off" style="font-size:12px">
            <span class="hint">${$t('见')} <span class="mono" style="font-size:11px">data/setup_token.txt</span> ${$t('或启动日志。')}</span></div>
          <div class="f"><label for="st-pw">${$t('设置管理密码')}</label>
            <input class="input" id="st-pw" type="password" placeholder="${$t('至少 12 位，需含字母与数字')}" autocomplete="new-password"></div>
          <div class="f"><label for="st-pw2">${$t('确认密码')}</label>
            <input class="input" id="st-pw2" type="password" autocomplete="new-password"></div>
          <button class="btn btn-primary" type="submit" style="width:100%">${$t('完成初始化并登录')}</button>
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
    if (pw !== $('#st-pw2').value) { err.textContent = $t('两次输入的密码不一致'); err.style.display = 'flex'; return; }
    try {
      await api('/setup', { method: 'POST', body: { token: $('#st-token').value.trim(), password: pw } });
      await boot();
    } catch (ex) { err.textContent = ex.message; err.style.display = 'flex'; }
  });
}

/* ---------------- 外壳 ---------------- */

const NAV = [
  { group: $t('工作台'), items: [{ k: 'dashboard', t: $t('概览'), i: 'i-home' }] },
  { group: $t('投递'), items: [
    { k: 'channels', t: $t('通道'), i: 'i-plug', count: 'channels' },
    { k: 'groups', t: $t('分组'), i: 'i-layers', count: 'groups' },
    { k: 'fallback', t: $t('兜底通道'), i: 'i-shield', dot: true },
    { k: 'logs', t: $t('投递日志'), i: 'i-list' },
  ] },
  { group: $t('配置'), items: [
    { k: 'token', t: $t('Token 与调用'), i: 'i-key' },
    { k: 'settings', t: $t('系统设置'), i: 'i-sliders' },
    { k: 'audit', t: $t('审计日志'), i: 'i-history' },
  ] },
  // 文档组只剩平台接入：接入 = 平台怎么接进来（调用侧的契约已并入「Token 与调用」）。
  { group: $t('文档'), items: [
    { k: 'platforms', t: $t('平台接入'), i: 'i-plug' },
  ] },
];

function navGroups() {
  const groups = NAV.map((g) => ({ ...g, items: g.items.slice() }));
  // 已注册且带独立管理页的 Provider 自动追加为导航入口，无需维护平台清单。
  const provs = (state.providers || []).filter((p) => p.admin_ui);
  if (provs.length) {
    groups.push({
      group: $t('渠道平台'),
      // key 必须与 URL 保持一致：#/p/<name>；图标是插件自带的内联 svg，已渲染好直接插入
      items: provs.map((p) => ({ k: 'p/' + p.name, t: p.display_name, ih: providerIcon(p) })),
    });
  }
  return groups;
}

function renderShell() {
  const navHTML = navGroups().map((g) => `<div class="nav-group"><div class="nav-group-t">${g.group}</div>
    ${g.items.map((it) => `<button class="nav-item" data-nav="${it.k}"${it.href ? ` data-href="${esc(it.href)}"` : ''}>${it.ih || icon(it.i)}
      ${esc(it.t)}${it.count ? `<span class="count" data-count="${it.count}">0</span>` : ''}
      ${it.dot ? '<span class="dot-red" id="fb-dot" style="display:none"></span>' : ''}</button>`).join('')}
  </div>`).join('');

  $('#root').innerHTML = `<div class="app">
    <aside class="sb" id="sb">
      <div class="sb-brand"><span class="sb-mark">${icon('i-home')}</span>
        <span class="sb-name">notify-hub</span><span class="sb-ver">${esc(state.me.version || '')}</span></div>
      <nav class="nav">${navHTML}</nav>
      <div class="sb-foot">
        <div class="sb-links">
          <a href="https://github.com/CJSen/notify-hub" target="_blank" rel="noopener">${icon('i-github')}GitHub</a>
        </div>
        <div class="sb-health"><span class="dot dot--ok dot--pulse" id="health-dot"></span><span id="health-text">${$t('服务正常')}</span></div>
        <div class="sb-user"><span class="avatar">${$t('管')}</span>
          <span class="who"><b>${$t('管理员')}</b><span>${$t('单用户实例')}</span></span>
          <button class="out" id="logout" title="${$t('退出登录')}">${icon('i-logout')}</button></div>
      </div>
    </aside>
    <div class="nav-scrim" id="nav-scrim"></div>
    <div class="main">
      <div class="mbar">
        <button class="icon-btn mbar-btn" id="nav-toggle" type="button" aria-label="${$t('打开导航')}" aria-controls="sb" aria-expanded="false">${icon('i-menu')}</button>
        <span class="mbar-name">notify-hub</span>
        <span class="mbar-ver">${esc(state.me.version || '')}</span>
      </div>
      <div id="view"></div>
    </div>
  </div>`;
  bindNavDrawer();
  $('#logout').addEventListener('click', async () => {
    const btn = $('#logout');
    if (btn) btn.disabled = true;
    let why = '';
    try { await api('/logout', { method: 'POST' }); } catch (e) { why = e.message; }
    // 以服务端会话状态为准：登出请求失败时不能假装已退出，
    // 否则只会显示登录页，刷新后又会带着活会话回到控制台。
    try {
      const r = await fetch('/admin/api/me', { credentials: 'same-origin' });
      if (r.ok) {
        if (btn) btn.disabled = false;
        toast(why ? $t('退出失败：{msg}', { msg: why }) : $t('退出失败，会话仍然有效'), 'err');
        return;
      }
    } catch (_) { /* 网络异常时按已退出处理，下次请求会再校验一次 */ }
    state.me = null;
    renderLogin();
  });
  $$('[data-nav]').forEach((b) => b.addEventListener('click', () => {
    location.hash = '#/' + b.dataset.nav;
    closeNavDrawer();
  }));
  refreshShellMeta();
}

// 窄屏抽屉式导航：桌面端无副作用（.mbar 不显示，点击汉堡也不会出现）
function setNavDrawer(on) {
  const app = $('.app');
  if (!app) return;
  app.classList.toggle('nav-open', on);
  document.body.classList.toggle('nav-lock', on);
  const t = $('#nav-toggle');
  if (t) {
    t.setAttribute('aria-expanded', on ? 'true' : 'false');
    t.setAttribute('aria-label', on ? $t('关闭导航') : $t('打开导航'));
  }
}
function closeNavDrawer() { setNavDrawer(false); }

function bindNavDrawer() {
  const app = $('.app');
  if (!app) return;
  const tg = $('#nav-toggle');
  if (tg) tg.addEventListener('click', () => setNavDrawer(!app.classList.contains('nav-open')));
  const sc = $('#nav-scrim');
  if (sc) sc.addEventListener('click', closeNavDrawer);
  if (window.__nhDrawerBound) return;
  window.__nhDrawerBound = true;
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeNavDrawer(); });
  // 视口放大到桌面尺寸时收起抽屉，避免遗留遮罩
  window.addEventListener('resize', () => { if (window.innerWidth > 860) closeNavDrawer(); });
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
      const up = days > 0 ? $t('{d} 天 {h} 小时', { d: days, h: hrs }) : $t('{h} 小时', { h: hrs });
      ht.textContent = $t('服务正常 · 已运行 {up}', { up });
    }
    const hd = $('#health-dot');
    if (hd) hd.className = 'dot ' + (h.db_ok ? 'dot--ok dot--pulse' : 'dot--err');
  } catch (_) { /* ignore */ }
}

const VIEWS = {
  dashboard: viewDashboard, channels: viewChannels, groups: viewGroups, fallback: viewFallback,
  logs: viewLogs, token: viewToken, settings: viewSettings, audit: viewAudit,
  platforms: viewPlatforms,
};

async function navigate(hash) {
  const raw = (hash || '#/dashboard').replace(/^#\//, '');
  const [keyPart, query = ''] = raw.split('?');
  const key = (keyPart === 'docs' ? 'token' : keyPart) || 'dashboard';
  // 旧地址 #/docs 的内容已并入「Token 与调用」，这里按 token 渲染，避免老书签落到空白页。

  // 插件管理页：外壳（侧栏/页头/认证）由主控提供，内容整页放进 iframe，
  // 这样插件的脚本与样式天然隔离，新增 Provider 也不需要改主控。
  if (key.startsWith('p/')) {
    $$('[data-nav]').forEach((b) => b.classList.toggle('on', b.dataset.nav === key));
    renderProviderView(key.slice(2), query);
    return;
  }

  // 平台文档：#/platforms/<name> —— 取静态页正文就地注入主控，不跳页、不用 iframe。
  if (key.startsWith('platforms/')) {
    const name = key.slice('platforms/'.length).replace(/\/+$/, '');
    if (!name) { location.hash = '#/platforms'; return; } // 末尾斜杠视为列表页
    $$('[data-nav]').forEach((b) => b.classList.toggle('on', b.dataset.nav === 'platforms'));
    const host = $('#view');
    if (!host) return;
    document.body.classList.remove('view-full');
    host.innerHTML = `<section class="view on"><div class="content"><div class="wrap" style="padding-top:40px">
      <div class="hint">${$t('加载中…')}</div></div></div></section>`;
    try {
      await renderPlatformDoc(host, name);
    } catch (e) {
      console.error($t('[notify-hub] 页面渲染失败:'), key, e);
      host.innerHTML = `<section class="view on"><div class="content"><div class="wrap" style="padding-top:40px">
        <div class="notice notice--err">${icon('i-alert')}<div>${esc(e.message)}</div></div></div></div></section>`;
    }
    return;
  }

  const fn = VIEWS[key] || viewDashboard;
  $$('[data-nav]').forEach((b) => b.classList.toggle('on', b.dataset.nav === key));
  const host = $('#view');
  if (!host) return;
  document.body.classList.remove('view-full');
  host.innerHTML = `<section class="view on"><div class="content"><div class="wrap" style="padding-top:40px">
    <div class="hint">${$t('加载中…')}</div></div></div></section>`;
  try {
    await fn(host);
  } catch (e) {
    console.error($t('[notify-hub] 页面渲染失败:'), key, e);
    host.innerHTML = `<section class="view on"><div class="content"><div class="wrap" style="padding-top:40px">
      <div class="notice notice--err">${icon('i-alert')}<div>${esc(e.message)}</div></div></div></div></section>`;
  }
}

// provider 路由：#/p/<name>[?new=1 | ?edit=<id>]
function renderProviderView(name, query) {
  const host = $('#view');
  if (!host) return;
  const p = (state.providers || []).find((x) => x.name === name && x.admin_ui);
  if (!p) {
    document.body.classList.remove('view-full');
    host.innerHTML = `<section class="view on"><div class="content"><div class="wrap" style="padding-top:40px">
      <div class="notice notice--err">${icon('i-alert')}<div>${$t('渠道平台「{name}」没有管理页面，或尚未注册。', { name: esc(name) })}</div></div></div></div></section>`;
    return;
  }
  const qs = new URLSearchParams(query);
  qs.set('embed', '1');
  const src = p.admin_url + '?' + qs.toString();
  const cur = host.querySelector('iframe[data-src]');
  document.body.classList.add('view-full');
  if (cur && cur.dataset.src === src) return; // 同一页重复点击不重载 iframe
  host.innerHTML = `<section class="view view--full on">
    <iframe src="${esc(src)}" data-src="${esc(src)}" title="${esc($t('{name} 管理页面', { name: p.display_name }))}" loading="eager"></iframe>
  </section>`;
}

window.addEventListener('hashchange', () => navigate(location.hash));

// 插件页（iframe）完成增删改后通知外壳刷新计数；约定消息类型 nh:meta-changed。
// nh:open-doc：插件页点「查看文档」时请求主控用浮层打开，避免整页跳转丢掉未提交的表单。
window.addEventListener('message', (e) => {
  if (e.origin !== location.origin) return;
  if (!e.data) return;
  if (e.data.type === 'nh:meta-changed') refreshShellMeta();
  else if (e.data.type === 'nh:open-doc' && e.data.name) openDocOverlay(String(e.data.name));
});
document.addEventListener('DOMContentLoaded', boot);

/* ---------------- 概览 ---------------- */

function langSwitch(cls = '') {
  const cur = NH_LANG();
  return `<div class="lang${cls ? ' ' + cls : ''}" role="group" aria-label="Language">
    <button type="button" data-lang="zh" class="${cur === 'zh' ? 'on' : ''}" aria-pressed="${cur === 'zh'}">中文</button>
    <button type="button" data-lang="en" class="${cur === 'en' ? 'on' : ''}" aria-pressed="${cur === 'en'}">EN</button></div>`;
}

function pageHead({ eyebrow, title, sub, actions = '' }) {
  return `<div class="page-head"><div class="wrap page-head-in">
    <div><div class="page-eyebrow">${eyebrow}</div><h1 class="page-title">${title}</h1>
    ${sub ? `<p class="page-sub">${sub}</p>` : ''}</div>
    <div class="page-act">${actions}${langSwitch()}</div></div></div>`;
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
  if (!pts.length) return `<div class="hint" style="padding:28px 0;text-align:center">${$t('该区间还没有投递记录')}</div>`;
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
    return `<span class="delta ${up ? 'up' : 'down'}">${up ? '▲' : '▼'} ${Math.abs(diff).toFixed(1)}%</span><span>${$t('较上一周期 {n}', { n: fmtNum(b) })}</span>`;
  };
  const fb = d.fallback || {};
  const fbFailed = fb.probe_last_status === 'failed';
  const warn = fbFailed ? `<div class="notice notice--warn" style="margin-bottom:14px">
      ${icon('i-shield-alert')}<div><b>${$t('兜底通道自检失败。')}</b>${$t('{name} 最近一次自检返回失败，兜底此刻不可信。', { name: esc(fb.name || '') })}</div>
      <a href="#/fallback" class="act">${$t('前往处理')}</a></div>` : '';

  const trend = d.trend || [];
  const top = d.top_failures || [];
  const topMax = Math.max(...top.map((t) => t.count), 1);
  const chans = d.channels || [];

  host.innerHTML = `<section class="view on">
    ${pageHead({
      eyebrow: `${new Date().toLocaleDateString(NH_LOCALE(), { year: 'numeric', month: 'long', day: 'numeric', weekday: 'long' })} · ${esc(state.me.timezone)}`,
      title: $t('概览'), sub: $t('今日投递健康度、通道状态与兜底可用性。指标与投递日志同源，口径一致。'),
      actions: `<div class="seg" id="dash-range">
          <button data-r="today" class="${state.range === 'today' ? 'on' : ''}">${$t('今天')}</button>
          <button data-r="7d" class="${state.range === '7d' ? 'on' : ''}">${$t('近 7 天')}</button>
          <button data-r="30d" class="${state.range === '30d' ? 'on' : ''}">${$t('近 30 天')}</button></div>
        <button class="btn btn-line" id="dash-refresh">${icon('i-refresh')}${$t('刷新')}</button>`,
    })}
    <div class="content"><div class="wrap">
      ${warn}
      <div class="grid g4">
        <div class="card kpi"><div class="kpi-t">${icon('i-send')}${$t('投递消息')}</div>
          <div class="kpi-v num">${fmtNum(c.messages)}<small>${$t('条')}</small></div>
          <div class="kpi-m">${delta(c.messages, p.messages) || $t('<span>统计排除自检与被抑制</span>')}</div>
          ${spark(trend.map((t) => t.succeeded), '#0A7A56')}</div>
        <div class="card kpi"><div class="kpi-t">${icon('i-check')}${$t('投递成功率')}</div>
          <div class="kpi-v num">${(Number(c.success_rate) || 0).toFixed(2)}<small>%</small></div>
          <div class="kpi-m"><span>${$t('失败 {f} · 跳过 {s}', { f: c.delivery_failed, s: c.delivery_skipped })}</span></div>
          ${spark(trend.map((t) => t.failed), '#B93020')}</div>
        <div class="card kpi"><div class="kpi-t">${icon('i-clock')}${$t('投递耗时')}</div>
          <div class="kpi-v num">${c.p50_ms}<small>ms · P50</small></div>
          <div class="kpi-m"><span>P95 <b class="num" style="color:var(--ink-2)">${c.p95_ms} ms</b></span></div></div>
        <div class="card kpi"><div class="kpi-t">${icon('i-shield')}${$t('兜底触发')}</div>
          <div class="kpi-v num">${c.fallback_triggers}<small>${$t('次')}</small></div>
          <div class="kpi-m"><span>${fb.name ? esc(fb.name) : $t('未设置兜底通道')}</span></div>
          <div style="position:absolute;right:14px;bottom:12px">${fbFailed
            ? $t('<span class="st st--warn"><i></i>待修复</span>')
            : fb.name ? $t('<span class="st st--ok"><i></i>已配置</span>') : $t('<span class="st st--idle"><i></i>未设置</span>')}</div></div>
      </div>

      <div class="split" style="margin-top:14px">
        <div class="card"><div class="card-head"><h3>${$t('投递趋势')}</h3>
          <span class="sub">${state.range === 'today' ? $t('按小时聚合') : $t('按天聚合')}</span>
          <div class="r"><div class="chart-legend">
            <span class="k"><span class="sw-line" style="background:#1A1513"></span>${$t('成功')}</span>
            <span class="k"><span class="sw-line" style="background:#B93020"></span>${$t('失败')}</span>
            <span class="k"><span class="sw-line" style="background:#8A5610;height:0;border-top:2px dashed #8A5610"></span>${$t('兜底')}</span>
          </div></div></div>
          <div class="card-body" style="padding-bottom:6px">${lineChart(trend)}</div>
          <div class="card-foot" style="display:flex;gap:18px"><span>${$t('消息 {m} 条 · 投递尝试 {d} 次', { m: fmtNum(c.messages), d: fmtNum(c.deliveries) })}</span>
            <span style="margin-left:auto"><a href="#/logs">${$t('查看日志 →')}</a></span></div></div>

        <div class="stack">
          <div class="card"><div class="card-head"><h3>${$t('兜底通道')}</h3>
            <div class="r">${fb.name ? (fbFailed ? $t('<span class="st st--warn"><i></i>自检失败</span>') : $t('<span class="st st--ok"><i></i>可用</span>')) : $t('<span class="st st--idle"><i></i>未设置</span>')}</div></div>
            <div class="card-body" style="padding:14px 16px">
              <div class="inline" style="gap:10px">${fb.name ? typeBadge(fb.type) : '<span class="tbadge">—</span>'}
                <div style="flex:1;min-width:0"><b style="font-size:13px;font-weight:600">${esc(fb.name || $t('未配置'))}</b>
                <div style="font-size:11.5px;color:var(--ink-3)">${fb.name ? typeLabel(fb.type) + ' · ' + (fb.probe_enabled ? $t('定时自检已开启') : $t('自检未开启')) : $t('建议配置一个能主动推送的通道')}</div></div></div>
              <div class="inline" style="gap:8px;margin-top:12px">
                <button class="btn btn-line btn-sm" id="dash-probe" style="flex:1;justify-content:center" ${fb.name ? '' : 'disabled'}>${icon('i-play')}${$t('立即自检')}</button>
                <a class="btn btn-quiet btn-sm" href="#/fallback" style="flex:1;justify-content:center">${$t('设置')}</a></div>
            </div></div>

          <div class="card"><div class="card-head"><h3>${$t('失败 Top 3')}</h3><span class="sub">${state.range === 'today' ? $t('今天') : $t('所选区间')}</span></div>
            <div class="card-body" style="padding:12px 16px 14px;display:flex;flex-direction:column;gap:12px">
              ${top.length ? top.map((t) => `<div><div class="inline" style="justify-content:space-between;font-size:12px;margin-bottom:5px">
                  <span class="inline" style="gap:6px">${typeBadge(t.channel_type, true)}${esc(t.channel_name)}</span>
                  <span class="num" style="color:var(--ink-2);font-weight:600;font-size:11.5px">${$t('{n} 次', { n: t.count })}${t.error_code ? ' · ' + esc(t.error_code) : ''}</span></div>
                  <div class="bar"><i class="err" style="width:${Math.max(8, (t.count / topMax) * 100)}%"></i></div></div>`).join('')
                : $t('<div class="hint">没有失败记录</div>')}
            </div></div>
        </div>
      </div>

      <div class="sec-t"><h2>${$t('通道健康')}</h2><span class="sub">${$t('开关修改后 2s 内热加载生效')}</span>
        <div class="r"><a class="btn btn-quiet btn-sm" href="#/channels">${$t('管理通道')}${icon('i-chev')}</a></div></div>
      <div class="card"><div class="tbl-wrap"><table class="tbl">
        <thead><tr><th style="width:30%">${$t('通道')}</th><th>${$t('类型')}</th><th>${$t('状态')}</th><th>${$t('最近成功')}</th><th>${$t('最近错误')}</th><th class="r">${$t('启用')}</th></tr></thead>
        <tbody>${chans.length ? chans.map((c) => `<tr>
          <td><div class="name">${typeBadge(c.type)}<b>${esc(c.name)}</b></div></td>
          <td class="muted">${typeLabel(c.type)}</td>
          <td>${channelHealth(c)}${c.probe_last_status === 'failed' ? $t(' <span class="st st--warn"><i></i>自检失败</span>') : ''}</td>
          <td class="muted num">${relTime(c.last_ok_at)}</td>
          <td>${c.last_error ? `<span class="trunc" title="${esc(c.last_error)}">${esc(c.last_error)}</span>` : '<span class="dim">—</span>'}</td>
          <td class="r"><label class="sw"><input type="checkbox" ${c.enabled ? 'checked' : ''} data-toggle="${c.id}"><span class="sw-track"></span></label></td>
        </tr>`).join('') : $t('<tr><td colspan="6"><div class="hint" style="padding:16px 0">还没有通道，先去 <a href="#/channels">通道管理</a> 创建一个。</div></td></tr>')}</tbody>
      </table></div></div>

      <div class="grid g3" style="margin-top:14px">
        <div class="card card-body tight" style="display:flex;align-items:center;gap:10px">
          <span class="tbadge" style="background:var(--ok-tint);color:var(--ok-ink);border-color:var(--ok-line)">DB</span>
          <div><b style="font-size:12.5px;font-weight:600">${$t('SQLite WAL · 可读写')}</b>
          <div style="font-size:11px;color:var(--ink-3)">${$t('readyz 正常')} · ${(d.db_size || 0) ? (d.db_size / 1048576).toFixed(1) + ' MB' : '—'}</div></div>
          <span class="st st--ok" style="margin-left:auto"><i></i>ok</span></div>
        <div class="card card-body tight" style="display:flex;align-items:center;gap:10px">
          <span class="tbadge" style="background:var(--accent-tint);color:var(--accent-ink);border-color:var(--accent-line)">API</span>
          <div><b style="font-size:12.5px;font-weight:600">${$t('全局 QPS')} ${(d.qps || 0).toFixed(1)} / ${d.qps_limit || 10}</b>
          <div style="font-size:11px;color:var(--ink-3)">${$t('最近 1 分钟')}</div></div>
          <span class="st st--ok" style="margin-left:auto"><i></i>${$t('宽松')}</span></div>
        <div class="card card-body tight" style="display:flex;align-items:center;gap:10px">
          <span class="tbadge">v1</span>
          <div><b style="font-size:12.5px;font-weight:600">notify-hub ${esc(state.me.version)}</b>
          <div style="font-size:11px;color:var(--ink-3)">${$t('单实例')} · ${esc(state.me.timezone)}</div></div>
          <a href="#/token" class="st st--plain" style="margin-left:auto;font-size:11.5px">${$t('Token →')}</a></div>
      </div>
    </div></div></section>`;

  $$('#dash-range button').forEach((b) => b.addEventListener('click', () => { state.range = b.dataset.r; navigate('#/dashboard'); }));
  $('#dash-refresh').addEventListener('click', () => navigate('#/dashboard'));
  $('#dash-probe').addEventListener('click', runProbe);
  $$('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
    try { await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } }); toast($t('通道状态已更新')); }
    catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
  }));
}

async function runProbe() {
  toast($t('正在执行自检…'), 'warn');
  try {
    const r = await api('/fallback/probe', { method: 'POST' });
    toast(r.status === 'ok' ? $t('自检成功') : $t('自检{status}：{msg}', { status: r.status === 'failed' ? $t('失败') : $t('跳过'), msg: r.error_msg || r.status }), r.status === 'ok' ? 'ok' : 'err');
    refreshShellMeta();
    navigate(location.hash || '#/fallback');
  } catch (e) { toast(e.message, 'err'); }
}

/* ---------------- 通道 ---------------- */

async function viewChannels(host) {
  const pl = await api('/providers?lang=' + encodeURIComponent(NH_LANG())).catch(() => ({ providers: [] }));
  const [ch, gr] = await Promise.all([api('/channels'), api('/groups')]);
  state.channels = ch.channels; state.groups = gr.groups; state.providers = pl.providers || [];
  const all = ch.channels;
  const typeOpts = (state.providers || []).filter((p) => p.sender)
    .map((p) => `<option value="${esc(p.channel_type)}">${esc(p.display_name)}</option>`).join('');
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: $t('投递 / 通道'), title: $t('通道管理'), sub: $t('一个通道 = 某个群里的一个机器人。名称与分组共用命名空间，全局唯一。'),
      actions: `<button class="btn btn-primary" id="ch-add">${icon('i-plus')}${$t('新增通道')}</button>` })}
    <div class="content"><div class="wrap">
      <div class="card">
        <div class="filters">
          <div class="field field--grow">${icon('i-search')}<input placeholder="${$t('搜索通道名称…')}" id="f-q" value="${esc(state.filters.q)}"></div>
          <div class="field"><select id="f-type"><option value="">${$t('全部类型')}</option>${typeOpts}</select></div>
          <div class="seg" id="f-tab">
            <button data-st="" class="${state.filters.tab === '' ? 'on' : ''}">${$t('全部 {n}', { n: all.length })}</button>
            <button data-st="ok" class="${state.filters.tab === 'ok' ? 'on' : ''}">${$t('正常 {n}', { n: all.filter((c) => c.enabled && c.status === 'ok').length })}</button>
            <button data-st="bad" class="${state.filters.tab === 'bad' ? 'on' : ''}">${$t('异常 {n}', { n: all.filter((c) => c.enabled && c.status !== 'ok').length })}</button>
            <button data-st="off" class="${state.filters.tab === 'off' ? 'on' : ''}">${$t('已禁用 {n}', { n: all.filter((c) => !c.enabled).length })}</button>
          </div>
        </div>
        <div class="tbl-wrap"><table class="tbl" id="tbl-channels"><thead><tr>
          <th style="width:22%">${$t('通道')}</th><th style="width:10%">${$t('类型')}</th><th style="width:14%">${$t('状态')}</th>
          <th style="width:10%">${$t('最近成功')}</th><th style="width:12%">${$t('近 7 日成功率')}</th><th style="width:13%">${$t('最近错误')}</th>
          <th class="r" style="width:13%">${$t('操作')}</th><th class="r" style="width:6%">${$t('启用')}</th></tr></thead>
          <tbody id="ch-rows"></tbody></table></div>
        <div class="card-foot" style="display:flex;align-items:center;gap:10px">
          <span>${$t('共 {n} 个通道 · {e} 个启用', { n: all.length, e: all.filter((c) => c.enabled).length })}</span>
          <span class="dim">|</span><span>${$t('命名空间占用：{c} 通道 + {g} 分组', { c: all.length, g: gr.groups.length })}</span>
          <span style="margin-left:auto" class="dim">${$t('密钥字段始终打码，留空表示不修改')}</span></div>
      </div>
      <div class="notice notice--plain" style="margin-top:14px">${icon('i-info')}
        <div><b>${$t('健康状态口径：')}</b>${$t('正常 = 最近一次投递成功；异常 = 最近一次因配置或参数失败；未激活 = 从未成功。状态取自真实投递与自检。')}</div></div>
    </div></div></section>`;

  const render = () => {
    const q = state.filters.q.toLowerCase();
    const tab = state.filters.tab;
    const list = all.filter((c) => {
      if (q && !c.name.toLowerCase().includes(q)) return false;
      if (state.filters.type && c.type !== state.filters.type) return false;
      if (tab === 'ok' && !(c.enabled && c.status === 'ok')) return false;
      if (tab === 'bad' && !(c.enabled && c.status !== 'ok')) return false;
      if (tab === 'off' && c.enabled) return false;
      return true;
    });
    $('#ch-rows').innerHTML = list.length ? list.map((c) => {
      const total = c.success_7d + c.failed_7d;
      const rate = total ? (c.success_7d / total) * 100 : null;
      return `<tr data-row="${c.id}">
        <td><div class="name">${typeBadge(c.type)}<div style="min-width:0"><b>${esc(c.name)}</b>
          <div class="mono" style="font-size:10.5px;color:var(--ink-4)">${c.is_fallback ? $t('兜底通道') : c.groups.length ? $t('属于 {groups}', { groups: c.groups.map((g) => esc(g.name)).join($t('、')) }) : $t('未加入分组')}</div></div></div></td>
        <td class="muted">${typeLabel(c.type)}</td>
        <td>${channelHealth(c)}${c.probe_last_status === 'failed' ? $t(' <span class="st st--warn"><i></i>自检失败</span>') : ''}</td>
        <td class="muted num">${relTime(c.last_ok_at)}</td>
        <td>${rate === null ? '<span class="dim">—</span>' : `<div class="inline" style="gap:7px"><span class="num" style="font-size:11.5px;color:var(--ink-2)">${rate.toFixed(0)}%</span><span class="bar" style="width:44px"><i class="${rate >= 99 ? 'ok' : rate >= 90 ? 'warn' : 'err'}" style="width:${rate}%"></i></span></div>`}</td>
        <td>${c.last_error ? `<span class="trunc" title="${esc(c.last_error)}">${esc(c.last_error)}</span>` : '<span class="dim">—</span>'}</td>
        <td class="r"><div class="row-act">
          <button class="icon-btn" title="${$t('复制调用 curl')}" data-copy="${copyAttr(notifyCurl(c.name))}">${icon('i-copy')}</button>
          <button class="icon-btn" title="${$t('测试发送')}" data-test="${c.id}">${icon('i-send')}</button>
          <button class="icon-btn" title="${$t('编辑')}" data-edit="${c.id}">${icon('i-edit')}</button>
          <button class="icon-btn" title="${$t('删除')}" data-del="${c.id}">${icon('i-trash')}</button></div></td>
        <td class="r"><label class="sw"><input type="checkbox" ${c.enabled ? 'checked' : ''} data-toggle="${c.id}"><span class="sw-track"></span></label></td>
      </tr>`;
    }).join('') : `<tr><td colspan="8"><div class="hint" style="padding:18px 0">${$t('没有匹配的通道')}</div></td></tr>`;
    bindRows();
  };

  const bindRows = () => {
    $$('[data-test]').forEach((b) => b.addEventListener('click', async () => {
      b.disabled = true;
      toast($t('正在发送测试消息…'), 'warn');
      try {
        const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
        toast(r.errcode === 0 ? $t('测试消息已送达') : $t('测试失败：{msg}', { msg: r.errmsg }), r.errcode === 0 ? 'ok' : 'err');
        navigate('#/channels');
      } catch (e) { toast(e.message, 'err'); b.disabled = false; }
    }));
    $$('[data-edit]').forEach((b) => b.addEventListener('click', () => {
      const c = all.find((x) => x.id === b.dataset.edit);
      if (c) openChannelPage(c, 'edit');
    }));
    // 行内非交互区域：打开只读明细（复用平台管理页面的表单，仅去掉可编辑能力）
    $$('#ch-rows tr[data-row]').forEach((tr) => tr.addEventListener('click', (e) => {
      if (e.target.closest('button, a, input, select, label')) return;
      const c = all.find((x) => x.id === tr.dataset.row);
      if (c) openChannelPage(c, 'view');
    }));
    $$('[data-del]').forEach((b) => b.addEventListener('click', () => {
      const c = all.find((x) => x.id === b.dataset.del);
      const refs = c.groups.length;
      confirmDialog($t('删除通道 {name}？', { name: c.name }),
        refs ? $t('该通道被 {n} 个分组引用，删除后会级联移除成员关系，但不会删除分组。', { n: refs }) : $t('删除后名称会被释放，投递记录仍可追溯。'),
        async () => {
          await api(`/channels/${c.id}`, { method: 'DELETE' });
          toast($t('通道已删除')); navigate('#/channels');
        });
    }));
    $$('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
      try { await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } }); toast($t('已更新，2s 内生效')); }
      catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
    }));
  };

  $('#ch-add').addEventListener('click', openProviderPicker);
  $('#f-q').addEventListener('input', (e) => { state.filters.q = e.target.value; render(); });
  $('#f-type').addEventListener('change', (e) => { state.filters.type = e.target.value; render(); });
  $$('#f-tab button').forEach((b) => b.addEventListener('click', () => {
    state.filters.tab = b.dataset.st;
    $$('#f-tab button').forEach((x) => x.classList.toggle('on', x === b));
    render();
  }));
  render();
}

/* ---------------- 平台选择 ---------------- */

// 新增通道统一走各 Provider 自己的管理页面：主 UI 不感知平台字段。
function openProviderPicker() {
  const provs = (state.providers || []).filter((p) => p.admin_ui);
  if (!provs.length) {
    toast($t('当前没有带管理页面的渠道平台'), 'err');
    return;
  }
  $('#prov-pick').innerHTML = provs.map((p) => `<button class="prov-card" data-prov="${esc(p.name)}">
    ${providerBadge(p)}
    <span class="prov-card-b"><b>${esc(p.display_name)}</b><span>${esc(p.description || '')}</span></span>
    ${icon('i-chev')}
  </button>`).join('');
  $$('#prov-pick [data-prov]').forEach((b) => b.addEventListener('click', () => {
    closeModals();
    location.hash = '#/p/' + encodeURIComponent(b.dataset.prov) + '?new=1';
  }));
  openModal('md-pick-provider');
}

/* ---------------- 分组 ---------------- */

async function viewGroups(host) {
  const [gr, ch] = await Promise.all([api('/groups'), api('/channels')]);
  state.groups = gr.groups; state.channels = ch.channels;
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: $t('投递 / 分组'), title: $t('分组管理'), sub: $t('把多个通道编成一组，调用时只传组名，扇出是并发执行的。'),
      actions: `<button class="btn btn-primary" id="g-add">${icon('i-plus')}${$t('新增分组')}</button>` })}
    <div class="content"><div class="wrap">
      <div class="card">
        <div class="filters"><div class="field field--grow">${icon('i-search')}<input placeholder="${$t('搜索分组名称…')}" id="gq"></div>
          <div class="spacer"></div><span class="hint">${$t('一个通道可属于多个分组，无数量上限')}</span></div>
        <div class="tbl-wrap"><table class="tbl"><thead><tr>
          <th style="width:26%">${$t('分组')}</th><th style="width:14%">${$t('成员')}</th><th style="width:14%">${$t('启用成员')}</th>
          <th style="width:16%">${$t('投递可用性')}</th><th style="width:20%">${$t('调用方式(curl)')}</th><th class="r"></th></tr></thead>
          <tbody id="g-rows"></tbody></table></div>
        <div class="card-foot">${$t('分组无独立开关；要停用整组请逐个禁用通道，或临时把调用方 target 改为其他组。')}</div>
      </div>
      <div class="grid g2" style="margin-top:14px">
        <div class="card"><div class="card-head"><h3>${$t('扇出行为')}</h3><span class="sub">${$t('并发，非串行')}</span></div>
          <div class="card-body"><p class="hint" style="font-size:12px;line-height:1.7">${$t('组内启用通道并行投递，总耗时取<b style="color:var(--ink)">最慢的通道</b>而非累加。被禁用的通道记 <span class="mono" style="font-size:11px">skipped</span>，不计为失败。')}</p>
          <div class="notice notice--plain" style="margin-top:12px">${icon('i-info')}<div>${$t('若组内<b>所有</b>通道都失败，会触发一次兜底转投；任一成功则不触发。')}</div></div></div></div>
        <div class="card"><div class="card-head"><h3>${$t('命名空间')}</h3><span class="sub">${$t('全局唯一 · 不区分大小写')}</span></div>
          <div class="card-body"><p class="hint" style="font-size:12px;line-height:1.7">${$t('通道名与分组名共用同一命名空间，调用时只需传 <span class="mono" style="font-size:11px">target</span> 一个字段。')}</p>
          <div class="inline" style="gap:6px;margin-top:10px;flex-wrap:wrap">${gr.groups.map((g) => `<span class="tag tag--mono">${esc(g.name)}</span>`).join('') || $t('<span class="hint">暂无分组</span>')}</div></div></div>
      </div>
    </div></div></section>`;

  const render = (q = '') => {
    const list = gr.groups.filter((g) => !q || g.name.toLowerCase().includes(q));
    $('#g-rows').innerHTML = list.length ? list.map((g) => `<tr data-row="${g.id}">
      <td><div class="name"><span class="tbadge" style="background:var(--surface-3)">${$t('组')}</span>
        <div><b>${esc(g.name)}</b><div style="font-size:11px;color:var(--ink-3)">${esc(g.description || '—')}</div></div></div></td>
      <td><div class="inline" style="gap:4px">${g.members.slice(0, 4).map((m) => typeBadge(m.type, true)).join('')}
        <span class="muted" style="font-size:11.5px;margin-left:3px">${$t('{n} 个', { n: g.total })}</span></div></td>
      <td><div class="inline" style="gap:7px"><span class="num" style="font-size:12px">${g.enabled_count} / ${g.total}</span>
        <span class="bar" style="width:56px"><i class="${g.health === 'ok' ? 'ok' : g.health === 'warn' ? 'warn' : 'err'}" style="width:${g.total ? (g.enabled_count / g.total) * 100 : 0}%"></i></span></div></td>
      <td>${g.health === 'none' ? $t('<span class="st st--err"><i></i>不可投递</span>') : g.health === 'warn' ? $t('<span class="st st--warn"><i></i>存在异常通道</span>') : $t('<span class="st st--ok"><i></i>可投递</span>')}</td>
      <td><div class="inline" style="gap:6px"><span class="mono" style="font-size:11px;background:var(--surface-3);padding:2px 6px;border-radius:4px">"target": "${esc(g.name)}"</span>
        <button class="icon-btn" title="${$t('复制调用 curl')}" data-copy="${copyAttr(notifyCurl(g.name))}">${icon('i-copy')}</button></div></td>
      <td class="r"><div class="row-act">
        <button class="icon-btn" title="${$t('编辑')}" data-gedit="${g.id}">${icon('i-edit')}</button>
        <button class="icon-btn" title="${$t('删除')}" data-gdel="${g.id}">${icon('i-trash')}</button></div></td>
    </tr>`).join('') : `<tr><td colspan="6"><div class="hint" style="padding:18px 0">${$t('还没有分组')}</div></td></tr>`;
    $$('[data-gedit]').forEach((b) => b.addEventListener('click', () => openGroup(b.dataset.gedit)));
    // 整行非交互区域：打开只读详情（复用编辑分组抽屉，仅去掉可编辑能力）
    $$('#g-rows tr[data-row]').forEach((tr) => tr.addEventListener('click', (e) => {
      if (e.target.closest('button, a, input, select, label')) return;
      if (gr.groups.find((x) => x.id === tr.dataset.row)) openGroup(tr.dataset.row, true);
    }));
    $$('[data-gdel]').forEach((b) => b.addEventListener('click', () => {
      const g = gr.groups.find((x) => x.id === b.dataset.gdel);
      confirmDialog($t('删除分组 {name}？', { name: g.name }), $t('仅删除成员关系，不会删除通道本身。'), async () => {
        await api(`/groups/${g.id}`, { method: 'DELETE' });
        toast($t('分组已删除')); navigate('#/groups');
      });
    }));
  };
  $('#g-add').addEventListener('click', () => openGroup(null));
  $('#gq').addEventListener('input', (e) => render(e.target.value.trim().toLowerCase()));
  render();
}

// 只读态：控件禁用、保存按钮隐藏、取消改「关闭」；复制 curl 仍可用
function applyGroupReadonly(on) {
  const dw = $('#dw-group');
  dw.classList.toggle('ro', on);
  $$('.drawer-body input, .drawer-body select, .drawer-body textarea', dw).forEach((el) => { el.disabled = on; });
  $$('.drawer-foot .btn', dw).forEach((b) => {
    if (b.hasAttribute('data-close')) { b.textContent = on ? $t('关闭') : $t('取消'); return; }
    b.style.display = on ? 'none' : '';
  });
  const headP = dw.querySelector('.drawer-head p');
  if (headP) {
    headP.dataset.orig = headP.dataset.orig || headP.textContent;
    headP.textContent = on ? $t('只读明细。需要修改请在分组列表中点「编辑」。') : headP.dataset.orig;
  }
}

function openGroup(id, readonly = false) {
  const g = id ? state.groups.find((x) => x.id === id) : null;
  if (id && !g) { toast($t('分组不存在'), 'err'); return; }
  state.editingGroup = g;
  $('#dw-group-t').textContent = readonly && g ? $t('分组详情 · {name}', { name: g.name }) : (g ? $t('编辑分组 · {name}', { name: g.name }) : $t('新增分组'));
  $('#g-name').value = g ? g.name : '';
  $('#g-desc').value = g ? g.description : '';
  $('#g-search').value = '';
  // 调用示例跟随组名：新增时用占位名，编辑/只读时用真实组名
  const curl = notifyCurl(g ? g.name : 'ops');
  $('#g-curl').textContent = curl;
  $('#g-curl-copy').dataset.copy = curl;
  const draw = (q = '') => {
    const list = state.channels.filter((c) => !q || c.name.toLowerCase().includes(q));
    $('#g-members').innerHTML = list.length ? list.map((c) => {
      const on = g ? g.members.some((m) => m.id === c.id) : false;
      return `<tr><td style="width:34px"><label class="check"><input type="checkbox" value="${c.id}" ${on ? 'checked' : ''}></label></td>
        <td><div class="name">${typeBadge(c.type, true)}<b>${esc(c.name)}</b></div></td>
        <td class="r">${channelHealth(c)}</td></tr>`;
    }).join('') : `<tr><td><div class="hint">${$t('没有通道')}</div></td></tr>`;
    updateCount();
    $$('#g-members input[type=checkbox]').forEach((x) => x.addEventListener('change', updateCount));
  };
  const updateCount = () => {
    const n = $$('#g-members input[type=checkbox]:checked').length;
    $('#g-count').textContent = $t('{n} 已选', { n });
  };
  draw();
  $('#g-search').oninput = (e) => draw(e.target.value.trim().toLowerCase());
  applyGroupReadonly(readonly);
  openDrawer('dw-group');
}

async function saveGroup() {
  if ($('#dw-group').classList.contains('ro')) return; // 只读明细态禁止保存
  const name = $('#g-name').value.trim();
  if (!name) return toast($t('请填写组名'), 'err');
  const ids = $$('#g-members input[type=checkbox]:checked').map((x) => x.value);
  const body = { name, description: $('#g-desc').value.trim(), member_ids: ids };
  try {
    if (state.editingGroup) await api(`/groups/${state.editingGroup.id}`, { method: 'PUT', body });
    else await api('/groups', { method: 'POST', body });
    closeDrawers(); toast($t('分组已保存')); state.editingGroup = null;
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
    ${pageHead({ eyebrow: $t('投递 / 兜底'), title: $t('兜底通道'), sub: $t('只在所有目标通道全部失败时投递一次，不重试。它的可用性必须是可被观测的事实。'),
      actions: `<button class="btn btn-line" id="fb-probe">${icon('i-play')}${$t('立即自检')}</button>
        <button class="btn btn-primary" id="fb-save">${$t('保存设置')}</button>` })}
    <div class="content"><div class="wrap">
      ${f.probe_last_status === 'failed' ? `<div class="notice notice--warn" style="margin-bottom:14px">${icon('i-alert')}
        <div><b>${$t('兜底当前不可信。')}</b>${$t('{name} 最近一次自检返回失败，距今 {time}。主通道全挂时，这条防线也会一起失效。', { name: esc(f.channel_name || ''), time: days === null ? $t('未知') : $t('{n} 天', { n: days }) })}</div></div>` : ''}
      <div class="split">
        <div class="stack">
          <div class="card"><div class="card-head"><h3>${$t('兜底通道')}</h3><span class="sub">${$t('全局唯一')}</span>
            <div class="r">${f.channel_id ? (f.probe_last_status === 'failed' ? $t('<span class="st st--warn"><i></i>自检失败</span>') : $t('<span class="st st--ok"><i></i>已设置</span>')) : $t('<span class="st st--idle"><i></i>未设置</span>')}</div></div>
            <div class="card-body">
              <div class="form-grid c2">
                <div class="f"><label for="fb-ch">${$t('选择通道')}</label>
                  <select class="select" id="fb-ch"><option value="">${$t('不设置兜底')}</option>
                    ${(f.channels || []).map((c) => `<option value="${c.id}" ${c.id === f.channel_id ? 'selected' : ''}>${esc(c.name)} · ${typeLabel(c.type)}${c.enabled ? '' : $t('（已禁用）')}</option>`).join('')}
                  </select>
                  <span class="hint">${$t('建议选择能主动推送的通道。')}</span></div>
                <div class="f"><label>${$t('兜底触发')}</label>
                  <input class="input" value="${$t('全部目标失败时转投 1 次')}" disabled style="background:var(--surface-2);color:var(--ink-3)">
                  <span class="hint">${$t('兜底本身不重试，失败即终态。')}</span></div>
              </div>
              <div class="hr"></div>
              <div class="inline" style="align-items:flex-start;gap:10px"><span class="st st--idle" style="flex:none">${$t('语义')}</span>
                <div style="font-size:11.5px;color:var(--ink-3);line-height:1.7">${$t('兜底是<b style="color:var(--ink-2)">转投</b>同一条消息，不是发「发送失败」告警。若兜底通道本身已在本次目标集合中，跳过不重复投递（记 <span class="mono" style="font-size:10.5px">fallback_skipped</span>）。')}</div></div>
            </div></div>

          <div class="card"><div class="card-head"><h3>${$t('定时自检')}</h3><span class="sub">${$t('进程内调度器 · 每 30 秒检查一次')}</span>
            <div class="r"><label class="sw"><input type="checkbox" id="fb-enabled" ${f.probe_enabled ? 'checked' : ''}><span class="sw-track"></span></label></div></div>
            <div class="card-body"><div class="form-grid">
              <div class="form-grid c2">
                <div class="f"><span class="f-label">${$t('周期')}</span>
                  <div class="seg seg--lg" style="width:100%;justify-content:stretch" id="fb-cycle">
                    <button type="button" data-cycle="daily" class="${period === 'daily' ? 'on' : ''}" style="flex:1">${$t('每天')}</button>
                    <button type="button" data-cycle="weekly" class="${period === 'weekly' ? 'on' : ''}" style="flex:1">${$t('每周')}</button>
                    <button type="button" data-cycle="monthly" class="${period === 'monthly' ? 'on' : ''}" style="flex:1">${$t('每月')}</button></div>
                  <span class="hint">${$t('每天 1 条可能打扰生产群；每周是推荐值。')}</span></div>
                <div class="form-grid c2" style="gap:10px">
                  <div class="f" id="fb-when-wrap"><label for="fb-when" id="fb-when-label">${$t('星期')}</label>
                    <select class="select" id="fb-when"></select></div>
                  <div class="f"><label for="fb-time">${$t('时间')}</label>
                    <input class="input mono" id="fb-time" value="${esc(f.probe_time || '09:00')}" placeholder="HH:mm"></div>
                </div>
              </div>
              <div class="f"><label for="fb-content">${$t('自检内容')}</label>
                <textarea class="textarea" id="fb-content" maxlength="500">${esc(f.probe_content || '')}</textarea>
                <div class="inline" style="justify-content:space-between"><span class="hint">${$t('纯文本，≤ 500 字符。周期内容相同也不会被重复抑制拦截。')}</span>
                  <span class="hint num" id="fb-count">0 / 500</span></div></div>
              <div class="notice notice--plain" style="padding:9px 11px">${icon('i-globe')}
                <div style="font-size:11.5px">${$t('时区：<b>{tz}</b> · 跟随服务进程 TZ，停机错过不补发，仅记录一条 <span class="mono" style="font-size:10.5px">missed</span>。', { tz: esc(f.timezone) })}</div></div>
            </div></div>
            <div class="card-foot" style="display:flex;align-items:center;gap:10px">
              <span>${$t('下次自检')} <b style="color:var(--ink)" id="fb-next">—</b></span><span class="dim">·</span>
              <span>${$t('连续失败将升级为 error 级日志')}</span></div>
          </div>

          <div class="card"><div class="card-head"><h3>${$t('自检历史')}</h3><span class="sub">${$t('最近 10 次')}</span></div>
            <div class="tbl-wrap"><table class="tbl"><thead><tr><th>${$t('时间')}</th><th>${$t('结果')}</th><th class="r">${$t('耗时')}</th><th>${$t('错误摘要')}</th></tr></thead>
              <tbody>${probes.length ? probes.map((p) => `<tr>
                <td class="num muted">${fmtTime(p.created_at, false)}</td>
                <td>${p.status === 'ok' ? $t('<span class="st st--ok"><i></i>成功</span>') : p.status === 'missed' ? $t('<span class="st st--idle"><i></i>错过</span>') : p.status === 'skipped' ? $t('<span class="st st--warn"><i></i>跳过</span>') : $t('<span class="st st--err"><i></i>失败</span>')}</td>
                <td class="r num muted">${p.status === 'ok' ? fmtDur(p.latency_ms) : '—'}</td>
                <td>${p.error_msg ? `<span class="trunc" title="${esc(p.error_msg)}">${esc(p.error_msg)}</span>` : '<span class="dim">—</span>'}</td></tr>`).join('')
                : $t('<tr><td colspan="4"><div class="hint" style="padding:14px 0">还没有自检记录</div></td></tr>')}</tbody></table></div></div>
        </div>

        <div class="stack">
          <div class="card"><div class="card-head"><h3>${$t('可信度')}</h3><div class="r">${days === null ? $t('<span class="st st--idle"><i></i>从未成功</span>') : days > 7 ? $t('<span class="st st--warn"><i></i>需处理</span>') : $t('<span class="st st--ok"><i></i>可信</span>')}</div></div>
            <div class="card-body">
              <div style="font-size:32px;font-weight:620;letter-spacing:-.04em;line-height:1.1" class="num"><span style="font-size:14px;font-weight:500;color:var(--ink-3);letter-spacing:0">${$t('{n} 天未验证', { n: days === null ? '—' : days })}</span></div>
              <p class="hint" style="margin-top:6px">${$t('目标要求：≤ 自检周期（{p}）。', { p: period === 'daily' ? $t('1 天') : period === 'monthly' ? $t('30 天') : $t('7 天') })}</p>
              <div class="bar" style="margin-top:12px"><i class="${days !== null && days <= 7 ? 'ok' : 'err'}" style="width:${days === null ? 100 : Math.min(100, (days / 30) * 100)}%"></i></div>
              <div class="hr"></div>
              <dl class="kv" style="grid-template-columns:88px minmax(0,1fr)">
                <dt>${$t('最近成功')}</dt><dd>${lastOK ? fmtFull(lastOK) : '—'}</dd>
                <dt>${$t('连续失败')}</dt><dd>${$t('{n} 次', { n: f.consecutive_failures || 0 })}</dd>
                <dt>${$t('自检通道')}</dt><dd class="mono" style="font-size:11px">${esc(f.channel_name || '—')}</dd>
                <dt>${$t('最近状态')}</dt><dd>${esc(f.probe_last_status || '—')}</dd>
              </dl>
              <button class="btn btn-primary" style="width:100%;margin-top:14px;justify-content:center" id="fb-probe2" ${f.channel_id ? '' : 'disabled'}>${icon('i-play')}${$t('立即自检')}</button>
              <p class="hint" style="margin-top:8px;text-align:center">${$t('自检记录 kind=probe，不计入成功率与兜底触发率。')}</p>
            </div></div>
          <div class="card"><div class="card-head"><h3>${$t('为什么会失败')}</h3></div>
            <div class="card-body" style="font-size:11.5px;color:var(--ink-3);line-height:1.75">
              <p>${$t('兜底平时一条消息都不发，机器人可能已被移出群、密钥被轮换——而页面仍显示「从未失败」，因为它从未被调用过。')}</p>
              <div class="hr" style="margin:12px 0"></div>
              <p style="color:var(--ink-2)"><b>${$t('排查建议：')}</b>${$t('先点「立即自检」，再对照失败摘要检查 AppSecret、群 openid 与机器人是否在群内。')}</p>
              <a class="btn btn-line btn-sm" style="width:100%;justify-content:center;margin-top:12px" href="#/channels">${icon('i-edit')}${$t('去通道管理')}</a>
            </div></div>
        </div>
      </div>
    </div></div></section>`;

  // 星期 / 日期选择
  const fillWhen = () => {
    const p = $('#fb-cycle button.on').dataset.cycle;
    const sel = $('#fb-when');
    if (p === 'weekly') {
      $('#fb-when-label').textContent = $t('星期');
      sel.innerHTML = [$t('周一'), $t('周二'), $t('周三'), $t('周四'), $t('周五'), $t('周六'), $t('周日')]
        .map((n, i) => `<option value="${i + 1}" ${i + 1 === f.probe_weekday ? 'selected' : ''}>${n}</option>`).join('');
      $('#fb-when-wrap').style.display = '';
    } else if (p === 'monthly') {
      $('#fb-when-label').textContent = $t('日期');
      sel.innerHTML = Array.from({ length: 28 }, (_, i) => i + 1)
        .map((n) => `<option value="${n}" ${n === f.probe_monthday ? 'selected' : ''}>${$t('{n} 日', { n })}</option>`).join('');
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
    $('#fb-next').textContent = d.toLocaleString(NH_LOCALE(), { month: '2-digit', day: '2-digit', weekday: 'short', hour: '2-digit', minute: '2-digit' });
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
      toast($t('兜底设置已保存，2s 内生效'));
      navigate('#/fallback'); refreshShellMeta();
    } catch (e) { toast(e.message, 'err'); }
  });
}

/* ---------------- 投递日志 ---------------- */

// 页码序列：固定显示前 5 页和末 2 页，当前页附近展开，其余用省略号
function pagerTokens(cur, total) {
  if (total <= 9) return Array.from({ length: total }, (_, i) => i + 1);
  const set = new Set([1, 2, 3, 4, 5, total - 1, total]);
  for (let p = cur - 1; p <= cur + 1; p++) if (p > 1 && p < total) set.add(p);
  const nums = [...set].filter((p) => p >= 1 && p <= total).sort((a, b) => a - b);
  const out = [];
  nums.forEach((p, i) => {
    if (i && p - nums[i - 1] > 1) out.push('…');
    out.push(p);
  });
  return out;
}

async function viewLogs(host) {
  const [ch, gr] = await Promise.all([api('/channels'), api('/groups')]);
  state.channels = ch.channels; state.groups = gr.groups;
  const f = state.filters;
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: $t('投递 / 日志'), title: $t('投递日志'), sub: $t('每次 API 调用一条消息记录，每次通道尝试一条投递记录。只读，不可编辑或单条删除。'),
      actions: `<button class="btn btn-line" id="log-export">${icon('i-download')}${$t('导出 CSV')}</button>` })}
    <div class="content"><div class="wrap">
      <div class="card">
        <div class="tbl-wrap"><table class="tbl" id="tbl-logs"><thead><tr>
          <th style="width:11%">${$t('时间')}</th><th style="width:14%">request_id</th><th style="width:12%">target</th>
          <th style="width:13%">${$t('状态')}</th><th style="width:11%">${$t('成功 / 失败 / 跳过')}</th><th style="width:8%" class="r">${$t('耗时')}</th>
          <th style="width:9%">${$t('来源')}</th><th style="width:9%">${$t('兜底')}</th><th class="r"></th></tr>
        <tr class="filter-row">
          <td><div class="field">${icon('i-clock')}<select id="lg-range">
            <option value="today" ${f.logRange === 'today' ? 'selected' : ''}>${$t('今天')}</option>
            <option value="7d" ${f.logRange === '7d' ? 'selected' : ''}>${$t('近 7 天')}</option>
            <option value="30d" ${f.logRange === '30d' ? 'selected' : ''}>${$t('近 30 天')}</option></select></div></td>
          <td><div class="field">${icon('i-search')}<input placeholder="${$t('搜索 id / target')}" class="mono" style="font-size:11.5px" id="lg-q" value="${esc(f.logQ)}"></div></td>
          <td><div class="field"><select id="lg-target"><option value="">${$t('全部 target')}</option>
            ${gr.groups.map((g) => `<option value="${esc(g.name)}" ${f.logTarget === g.name ? 'selected' : ''}>${esc(g.name)}${$t('（组）')}</option>`).join('')}
            ${ch.channels.map((c) => `<option value="${esc(c.name)}" ${f.logTarget === c.name ? 'selected' : ''}>${esc(c.name)}</option>`).join('')}</select></div></td>
          <td><div class="field"><select id="lg-status"><option value="">${$t('全部状态')}</option>
            <option value="ok" ${f.logStatus === 'ok' ? 'selected' : ''}>${$t('成功')}</option>
            <option value="partial_failed" ${f.logStatus === 'partial_failed' ? 'selected' : ''}>${$t('部分失败')}</option>
            <option value="failed" ${f.logStatus === 'failed' ? 'selected' : ''}>${$t('全部失败')}</option>
            <option value="fallback_succeeded" ${f.logStatus === 'fallback_succeeded' ? 'selected' : ''}>${$t('兜底成功')}</option>
            <option value="rejected" ${f.logStatus === 'rejected' ? 'selected' : ''}>${$t('被拒绝')}</option></select></div></td>
          <td colspan="2"><div class="field"><select id="lg-kind">
            <option value="" ${f.logKind === '' ? 'selected' : ''}>${$t('默认（调用 + 测试 + 自检）')}</option>
            <option value="notify" ${f.logKind === 'notify' ? 'selected' : ''}>${$t('API 调用')}</option>
            <option value="manual_retry" ${f.logKind === 'manual_retry' ? 'selected' : ''}>${$t('测试（重发）')}</option>
            <option value="probe" ${f.logKind === 'probe' ? 'selected' : ''}>${$t('自检')}</option>
            <option value="suppressed" ${f.logKind === 'suppressed' ? 'selected' : ''}>${$t('被抑制')}</option></select></div></td>
          <td colspan="3" class="r"><button class="btn btn-line btn-sm" id="lg-clear">${icon('i-x')}${$t('清除筛选')}</button></td>
        </tr></thead>
          <tbody id="lg-rows"><tr><td colspan="9"><div class="hint">${$t('加载中…')}</div></td></tr></tbody></table></div>
        <div class="card-foot log-foot">
          <span id="lg-total">—</span>
          <div class="pager" id="lg-pager">
            <button class="btn btn-line btn-sm" id="lg-prev" disabled>${$t('上一页')}</button>
            <span class="pg-pages" id="lg-pages"></span>
            <button class="btn btn-line btn-sm" id="lg-next">${$t('下一页')}</button>
            <span class="pg-jump"><span class="dim">${$t('跳至')}</span>
              <input id="lg-jump" class="pg-input num" type="number" min="1" step="1" inputmode="numeric" aria-label="${$t('跳转页码')}">
              <span class="dim">${$t('页')}</span><button class="btn btn-line btn-sm" id="lg-go">${$t('跳转')}</button></span>
          </div></div>
      </div>
      <div class="inline" style="gap:14px;margin-top:12px;font-size:11.5px;color:var(--ink-3)">
        <span class="inline" style="gap:5px"><span class="dot dot--ok"></span>${$t('成功')}</span>
        <span class="inline" style="gap:5px"><span class="dot dot--warn"></span>${$t('部分失败 / 被抑制')}</span>
        <span class="inline" style="gap:5px"><span class="dot dot--err"></span>${$t('全部失败')}</span>
        <span style="margin-left:auto">${$t('默认展示 API 调用 / 测试（重发）/ 自检；「被抑制」需在类型筛选器中显式选择')}</span></div>
    </div></div></section>`;

  const load = async (page = 1) => {
    const qs = new URLSearchParams({ range: f.logRange, page: String(page), page_size: '50' });
    if (f.logTarget) qs.set('target', f.logTarget);
    if (f.logStatus) qs.set('status', f.logStatus);
    if (f.logKind) qs.set('kind', f.logKind);
    if (f.logQ) qs.set('q', f.logQ);
    const d = await api('/messages?' + qs.toString());
    state.logs = d;
    const pages = Math.max(1, Math.ceil(d.total / d.page_size));
    const cur = Math.min(Math.max(1, d.page), pages);
    $('#lg-total').innerHTML = $t('共 <b class="num" style="color:var(--ink)">{total}</b> 条 · 第 {from} – {to} 条 · 每页 {size} · 共 {pages} 页', {
      total: fmtNum(d.total), from: (cur - 1) * d.page_size + 1,
      to: Math.min(cur * d.page_size, d.total), size: d.page_size, pages });
    $('#lg-pages').innerHTML = pagerTokens(cur, pages).map((p) =>
      p === '…' ? '<span class="pg-ellipsis">…</span>'
        : `<button class="pg-num${p === cur ? ' on' : ''}" data-page="${p}" title="${$t('第 {n} 页', { n: p })}">${p}</button>`).join('');
    $$('#lg-pages [data-page]').forEach((b) => { b.onclick = () => load(Number(b.dataset.page)); });
    $('#lg-prev').disabled = cur <= 1;
    $('#lg-next').disabled = cur >= pages;
    $('#lg-prev').onclick = () => load(cur - 1);
    $('#lg-next').onclick = () => load(cur + 1);
    const jump = $('#lg-jump');
    jump.max = String(pages);
    jump.placeholder = String(cur);
    const jumpTo = () => {
      const raw = jump.value.trim();
      if (!raw) return;
      const n = Number(raw);
      if (!Number.isFinite(n)) return;
      const p = Math.min(pages, Math.max(1, Math.floor(n)));
      jump.value = '';
      load(p);
    };
    $('#lg-go').onclick = jumpTo;
    jump.onkeydown = (e) => { if (e.key === 'Enter') { e.preventDefault(); jumpTo(); } };
    const items = d.items || [];
    $('#lg-rows').innerHTML = items.length ? items.map((m) => `<tr data-row="${esc(m.id)}">
      <td class="num muted">${fmtTime(m.created_at)}</td>
      <td><span class="mono" style="font-size:11px;color:var(--ink-2)">${esc(m.id.slice(0, 12))}…</span></td>
      <td class="mono" style="font-size:11.5px">${esc(m.target)}</td>
      <td>${msgStatus(m.status)}${m.kind === 'notify' ? $t(' <span class="tag" title="由 API 调用产生">api调用</span>') : ''}${m.kind === 'manual_retry' ? $t(' <span class="tag" title="手动重发产生的记录（测试）">测试</span>') : ''}${m.kind === 'probe' ? $t(' <span class="tag tag--accent" title="系统自动兜底自检产生">自检</span>') : ''}</td>
      <td><span class="num" style="font-size:11.5px"><b style="color:var(--ok-ink)">${m.channel_success}</b> / <b style="color:var(--err-ink)">${m.channel_failed}</b> / <span class="dim">${m.channel_skipped}</span></span></td>
      <td class="r num muted">${fmtDur(m.duration_ms)}</td>
      <td>${m.source ? `<span class="tag tag--mono">${esc(m.source)}</span>` : '<span class="dim">—</span>'}</td>
      <td>${m.fallback_used ? `<span class="tag tag--accent">${esc(m.fallback_name || $t('已触发'))}</span>` : (m.fallback_name ? `<span class="dim">${esc(m.fallback_name)}</span>` : '<span class="dim">—</span>')}</td>
      <td class="r"><button class="icon-btn" title="${$t('查看详情')}" data-log="${m.id}">${icon('i-chev')}</button></td>
    </tr>`).join('') : `<tr><td colspan="9"><div class="hint" style="padding:18px 0">${$t('该条件下没有记录')}</div></td></tr>`;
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

  // 即时筛选：每个筛选项变化后自动应用，无需点按钮
  const apply = () => {
    f.logRange = $('#lg-range').value; f.logTarget = $('#lg-target').value;
    f.logStatus = $('#lg-status').value; f.logKind = $('#lg-kind').value;
    f.logQ = $('#lg-q').value.trim();
    load(1);
  };
  ['lg-range', 'lg-target', 'lg-status', 'lg-kind'].forEach((id) => {
    $('#' + id).addEventListener('change', apply);
  });
  let qTimer = null;
  $('#lg-q').addEventListener('input', () => {
    clearTimeout(qTimer); qTimer = setTimeout(apply, 250); // 输入防抖，避免逐字请求
  });
  $('#lg-q').addEventListener('keydown', (e) => { if (e.key === 'Enter') { clearTimeout(qTimer); apply(); } });
  $('#lg-clear').addEventListener('click', () => {
    f.logRange = 'today'; f.logTarget = ''; f.logStatus = ''; f.logKind = ''; f.logQ = '';
    $('#lg-range').value = 'today'; $('#lg-target').value = ''; $('#lg-status').value = '';
    $('#lg-kind').value = ''; $('#lg-q').value = '';
    load(1);
  });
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
      <button class="icon-btn" style="width:22px;height:22px" data-copy="${esc(m.id)}" title="${$t('复制 request id')}">${icon('i-copy')}</button></div>
    <h2 style="font-size:14px">${esc(m.title || (m.content || '').split('\n')[0].slice(0, 40) || $t('(无标题)'))}</h2>
    <p>${fmtFull(m.created_at)} · target <span class="mono" style="font-size:11px">${esc(m.target)}</span> · ${$t('耗时 {d}', { d: fmtDur(m.duration_ms) })}${m.fallback_used ? $t(' · 兜底已触发') : ''}</p>`;

  const ds = d.deliveries || [];
  const attempts = ds.length;
  const okCount = ds.filter((x) => x.status === 'success').length;
  const failCount = ds.filter((x) => x.status === 'failed').length;
  const notice = failCount ? `<div class="notice ${m.fallback_used ? 'notice--warn' : 'notice--err'}" style="margin-bottom:14px">${icon('i-alert')}
      <div><b>${$t('{n} 个通道失败{fb}。', { n: failCount, fb: m.fallback_used ? $t('，已转投兜底通道 {name}', { name: esc(m.fallback_name || '') }) : '' })}</b>
      ${$t('调用方收到')} <span class="mono" style="font-size:11px">${m.status === 'partial_failed' ? '207 / errcode 2001' : m.fallback_used ? '200 / errcode 0' : '500 / errcode 6002'}</span>。</div></div>` : '';

  // 最终由兜底通道送达时，在正文尾部另起一行标注，避免只看正文时分不清来源
  const bodyText = (m.title ? '【' + m.title + '】\n' : '') + (m.content || '') + (m.link ? '\n\n' + m.link : '');
  const fbNote = m.fallback_used
    ? $t('\n\n—— 本条消息经兜底通道「{name}」送达{time}', { name: m.fallback_name || m.fallback_channel || $t('兜底'), time: m.finished_at ? ' · ' + fmtFull(m.finished_at) : '' })
    : '';

  $('#log-body').innerHTML = `
    ${notice}
    <div class="msg-block" style="margin-bottom:6px">
      <div class="h">${icon('i-send')}${$t('消息全文 · 纯文本 · {n} 字符', { n: m.content_len })}
        <div class="r"><button class="btn btn-sm btn-quiet" data-copy="${esc(m.content)}">${$t('复制')}</button></div></div>
      <pre>${esc(bodyText + fbNote)}</pre>
    </div>
    <div class="inline" style="gap:6px;margin-bottom:18px;flex-wrap:wrap">
      ${m.title ? `<span class="tag">title</span><span class="muted" style="font-size:11.5px">${esc(m.title)}</span>` : ''}
      ${m.link ? `<span class="tag">link</span><span class="mono dim" style="font-size:11px">${esc(m.link)}</span>` : ''}
      <span class="tag">wait</span><span class="mono dim" style="font-size:11px">${esc(m.wait_level || 'normal')} (${m.wait_applied_ms}ms)</span>
      ${m.retry_of ? `<span class="tag">retry_of</span><span class="mono dim" style="font-size:11px">${esc(m.retry_of)}</span>` : ''}</div>

    <div class="sec-t" style="margin-top:0"><h2>${$t('投递明细')}</h2><span class="sub">${$t('{a} 次尝试 · {o} 成功 · {f} 失败', { a: attempts, o: okCount, f: failCount })}</span></div>
    <div class="tl">${ds.map((x) => `<div class="tl-item">
      <div class="tl-rail"><span class="tl-dot ${x.status === 'success' ? 'ok' : x.status === 'failed' ? 'err' : 'warn'}"></span></div>
      <div class="tl-body"><div class="tl-top">${typeBadge(x.channel_type, true)}<b>${esc(x.channel_name || $t('(已删除)'))}</b>
        <span class="tag">${esc(x.phase)}</span><span class="tag tag--mono">#${x.attempt}</span>
        ${x.status === 'success' ? $t('<span class="st st--ok"><i></i>成功</span>') : x.status === 'failed' ? $t('<span class="st st--err"><i></i>失败</span>') : `<span class="st st--idle"><i></i>${esc(x.skip_reason || $t('跳过'))}</span>`}
        <span class="tl-ms">${fmtDur(x.latency_ms)}</span></div>
      <div class="tl-meta">${x.http_status ? 'HTTP ' + x.http_status : 'HTTP —'}${x.platform_msg_id ? ' · msgid ' + esc(x.platform_msg_id) : ''}${x.truncated ? $t(' · 已截断') : ''}${x.error_code ? ' · error_code ' + esc(x.error_code) : ''}</div>
      ${x.error_msg ? `<div class="tl-err">${esc(x.error_msg)}</div>` : ''}</div></div>`).join('') || $t('<div class="hint">没有投递记录</div>')}</div>

    <div class="hr"></div>
    <dl class="kv">
      <dt>request_id</dt><dd class="mono">${esc(m.id)}</dd>
      <dt>kind</dt><dd>${esc(m.kind)}</dd>
      <dt>${$t('来源 IP')}</dt><dd class="mono">${esc(m.source_ip || '—')}</dd>
      <dt>X-Source</dt><dd class="mono">${esc(m.source || '—')}</dd>
      <dt>User-Agent</dt><dd class="mono" style="font-size:11px">${esc(m.user_agent || '—')}</dd>
      <dt>${$t('关联重发')}</dt><dd>${(d.retries || []).length ? (d.retries || []).map((x) => `<a href="#" data-relog="${esc(x)}">${esc(x.slice(0, 12))}…</a>`).join('、') : '—'}</dd>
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
    toast($t('打开明细失败：') + (e && e.message ? e.message : $t('未知错误')), 'err');
  }
}

async function retryLog(id, scope) {
  const label = scope === 'failed' ? $t('仅失败通道') : $t('全部通道');
  confirmDialog($t('确认重发？'), $t('将向{label}重新投递同一条消息，生成一条新的日志记录（retry_of 指向原记录）。', { label }), async () => {
    toast($t('正在重发…'), 'warn');
    const r = await api(`/messages/${id}/retry`, { method: 'POST', body: { scope } });
    toast(r.errcode === 0 ? $t('重发完成') : $t('重发结果：{msg}', { msg: r.errmsg }), r.errcode === 0 ? 'ok' : 'err');
    closeDrawers();
    navigate('#/logs');
  }, $t('重发'));
}

/* ---------------- Token ---------------- */

async function viewToken(host) {
  const t = await api('/token');
  const origin = location.origin;
  let plain = '';
  const getPlain = async () => {
    if (!plain) {
      const r = await api('/token/reveal', { method: 'POST', body: {} });
      plain = r.token;
    }
    return plain;
  };
  // 示例需要内置 Token，进入页面时取一次明文（写入一次查看审计）
  if (t.set) { try { await getPlain(); } catch (_) { /* 取不到时用占位符 */ } }
  const tok = plain || 'YOUR_TOKEN';
  const exApiUrl = `${origin}/api/v1/notify`;
  const exApiPlain = `POST ${exApiUrl}`;
  const exAuth = `Bearer ${tok}`;
  const exFields = [
    ['target', 'ops'],
    ['title', $t('构建失败')],
    ['content', `${$t('仓库: demo-api')}\n${$t('分支: main')}\n${$t('耗时: 2m14s')}`],
    ['link', 'https://ci.example.com/build/1287'],
    ['wait', 'high'],
  ];
  const jq = (v) => JSON.stringify(v);
  const exHeadersPlain = `{
  "Authorization": ${jq(exAuth)},
  "Content-Type": "application/json",
  "X-Source": "ci"
}`;
  const exPayloadPlain = '{\n' + exFields.map(([k, v]) => `  ${jq(k)}: ${jq(v)}`).join(',\n') + '\n}';
  const exJsonPlain = `{
  "api": ${jq(exApiPlain)},
  "headers": {
    "Authorization": ${jq(exAuth)},
    "Content-Type": "application/json",
    "X-Source": "ci"
  },
  "payload": {
${exFields.map(([k, v]) => `    ${jq(k)}: ${jq(v)}`).join(',\n')}
  }
}`;
  const exJsonHtml = `{
  <span class="k">"api"</span>: <span class="s">${esc(jq(exApiPlain))}</span>,
  <span class="k">"headers"</span>: {
    <span class="k">"Authorization"</span>: <span class="s">${esc(jq(exAuth))}</span>,
    <span class="k">"Content-Type"</span>: <span class="s">"application/json"</span>,
    <span class="k">"X-Source"</span>: <span class="s">"ci"</span>
  },
  <span class="k">"payload"</span>: {
${exFields.map(([k, v]) => `    <span class="k">${esc(jq(k))}</span>: <span class="s">${esc(jq(v))}</span>`).join(',\n')}
  }
}`;
  const exPyPlain = `import requests

resp = requests.post(
    "${exApiUrl}",
    headers={
        "Authorization": "Bearer ${tok}",
        "Content-Type": "application/json",
        "X-Source": "ci",
    },
    json={
${exFields.map(([k, v]) => `        ${jq(k)}: ${jq(v)},`).join('\n')}
    },
    timeout=40,
)
print(resp.status_code, resp.text)`;
  const exPayloadHtml = '{\n' + exFields.map(([k, v]) => `  <span class="k">${esc(jq(k))}</span>: <span class="s">${esc(jq(v))}</span>`).join(',\n') + '\n}';
  const exCurlPlain = `export NH_TOKEN='${tok}'
curl -X POST ${exApiUrl} \\
  -H "Authorization: Bearer $NH_TOKEN" \\
  -H "Content-Type: application/json" \\
  -H "X-Source: ci" \\
  -d '${exPayloadPlain}'`;
  const exCurlHtml = `<span class="k">export</span> NH_TOKEN=<span class="s">'${esc(tok)}'</span>
<span class="k">curl</span> -X POST ${esc(exApiUrl)} \\
  -H <span class="s">"Authorization: Bearer $NH_TOKEN"</span> \\
  -H <span class="s">"Content-Type: application/json"</span> \\
  -H <span class="s">"X-Source: ci"</span> \\
  -d '${exPayloadHtml}'`;
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: $t('配置 / Token'), title: $t('Token 与调用'), sub: $t('一份 Token 管住谁能调用，一个端点吸收所有平台差异。下面的字段、响应与错误码就是完整契约。'),
      actions: `<a class="btn btn-line" href="#/platforms">${icon('i-plug')}${$t('平台接入')}</a>` })}
    <div class="content"><div class="wrap">
      <div class="card"><div class="card-head"><h3>${$t('当前 Token')}</h3>
        <div class="r">${t.set ? $t('<span class="st st--ok"><i></i>已设置</span>') : $t('<span class="st st--err"><i></i>未生成</span>')}</div></div>
        <div class="card-body">
          <div class="tok-row">
            <div class="tok-box">
              <span class="tok-val mono" id="tk-val" role="button" tabindex="0" title="${$t('点击复制 Token')}"><span id="tk-body">${esc(t.masked)}</span></span>
              <span class="tok-acts">
                <button class="icon-btn" id="tk-eye" type="button" title="${$t('显示 Token')}" aria-label="${$t('显示 Token')}" aria-pressed="false"${t.set ? '' : ' disabled'}>${icon('i-eye')}</button>
                <button class="icon-btn" id="tk-copy" type="button" title="${$t('复制 Token')}" aria-label="${$t('复制 Token')}"${t.set ? '' : ' disabled'}>${icon('i-copy')}</button>
              </span>
            </div>
            <button class="btn btn-line" id="tk-env" type="button" title="${$t('复制 export NH_TOKEN=\'nh_…\'')}"${t.set ? '' : ' disabled'}>${icon('i-key')}${$t('复制 export')}</button>
            <button class="btn btn-danger" id="tk-reset">${icon('i-refresh')}${$t('重置 Token')}</button>
          </div>
          <p class="hint" style="margin-top:8px">${$t('默认隐藏；点眼睛显示明文，点 Token 本体即可复制裸 Token（不含 <span class="mono" style="font-size:11px">Bearer </span> 前缀）。点「复制 export」得到 <span class="mono" style="font-size:11px">export NH_TOKEN=\'nh_…\'</span>。每次查看明文都会写入审计日志。')}</p>
          <div class="hr"></div>
          <div class="grid g4" style="gap:18px">
            <div><div class="kpi-t">${$t('创建时间')}</div><div style="font-size:13px;font-weight:550;margin-top:5px">${t.created_at ? fmtFull(t.created_at) : '—'}</div>
              <div class="hint" style="margin-top:1px">${relTime(t.created_at)}</div></div>
            <div><div class="kpi-t">${$t('最后使用')}</div><div style="font-size:13px;font-weight:550;margin-top:5px">${t.last_used_at ? relTime(t.last_used_at) : '—'}</div>
              <div class="hint" style="margin-top:1px">${t.last_used_at ? fmtFull(t.last_used_at) : $t('尚无调用')}</div></div>
            <div><div class="kpi-t">${$t('最后来源 IP')}</div><div class="mono" style="font-size:13px;font-weight:550;margin-top:5px">${esc(t.last_used_ip || '—')}</div>
              <div class="hint" style="margin-top:1px">${$t('用于判断是否被滥用')}</div></div>
            <div><div class="kpi-t">${$t('累计调用')}</div><div class="num" style="font-size:20px;font-weight:600;letter-spacing:-.03em;margin-top:1px">${fmtNum(t.call_count)}</div>
              <div class="hint" style="margin-top:1px">${$t('首次使用至今')}</div></div>
          </div></div></div>

      <div class="card" style="margin-top:14px"><div class="card-head"><h3>${$t('最近 10 次调用来源')}</h3><span class="sub">${$t('用于判断是否被滥用')}</span></div>
        <div class="tbl-wrap"><table class="tbl"><thead><tr><th>${$t('时间')}</th><th>${$t('来源 IP')}</th><th>X-Source</th><th class="r">${$t('结果')}</th></tr></thead>
          <tbody>${(t.recent || []).length ? t.recent.map((r) => `<tr><td class="num muted">${fmtTime(r.created_at)}</td>
            <td class="mono" style="font-size:11.5px">${esc(r.ip || '—')}</td>
            <td>${r.source ? `<span class="tag tag--mono">${esc(r.source)}</span>` : '<span class="dim">—</span>'}</td>
            <td class="r">${msgStatus(r.status)}</td></tr>`).join('') : $t('<tr><td colspan="4"><div class="hint" style="padding:14px 0">暂无调用记录</div></td></tr>')}</tbody></table></div></div>

      <div class="split" style="margin-top:14px;grid-template-columns:minmax(0,1fr) 260px">
        <div class="stack">
          <div class="card"><div class="card-head"><h3>${$t('调用示例')}</h3><span class="sub">POST /api/v1/notify</span>
            <div class="r">
              <div class="seg" id="tk-ex-tabs" role="tablist">
                <button type="button" role="tab" data-ex="json" aria-selected="false" aria-controls="tk-ex">JSON</button>
                <button type="button" role="tab" data-ex="curl" aria-selected="true" aria-controls="tk-ex" class="on">curl</button>
                <button type="button" role="tab" data-ex="python" aria-selected="false" aria-controls="tk-ex">Python</button>
              </div>
            </div></div>
            <div class="card-body"><div class="code" id="tk-ex" role="tabpanel"></div>
              <div class="inline" style="gap:6px;margin-top:8px;flex-wrap:wrap;justify-content:space-between;width:100%">
                <button type="button" class="btn btn-line btn-sm" id="tk-ex-copy" data-copy="${copyAttr(exCurlPlain)}">${$t('复制')}</button>
                <div class="inline" style="gap:6px;flex-wrap:wrap">
                  <button type="button" class="btn btn-line btn-sm" id="tk-ex-token"${t.set ? '' : ' disabled'}>${$t('复制 Token')}</button>
                  <button type="button" class="btn btn-line btn-sm" data-copy="${copyAttr(exApiUrl)}">${$t('复制接口 URL')}</button>
                  <div class="inline" id="tk-ex-json-parts" style="gap:6px">
                    <button type="button" class="btn btn-line btn-sm" data-copy="${copyAttr(exHeadersPlain)}">${$t('复制 headers')}</button>
                    <button type="button" class="btn btn-line btn-sm" data-copy="${copyAttr(exPayloadPlain)}">${$t('复制 payload')}</button>
                  </div>
                </div>
              </div>
              <p class="hint" style="margin-top:10px">${$t('示例已内置当前 Token，可整段复制直接运行。target 不用说明是通道还是分组，系统按命名空间自动识别；写组名则向组内所有启用通道并发投递。')}</p></div></div>

          <div class="card"><div class="card-head"><h3>${$t('请求字段')}</h3></div>
            <div class="tbl-wrap"><table class="tbl"><thead><tr><th style="width:18%">${$t('字段')}</th><th style="width:14%">${$t('类型')}</th><th style="width:10%">${$t('必填')}</th><th>${$t('说明')}</th></tr></thead>
              <tbody>
                <tr><td class="mono" style="font-size:11.5px">target</td><td class="muted">string</td><td><span class="st st--warn"><i></i>${$t('是')}</span></td><td class="hint" style="font-size:11.5px">${$t('1–64 字符。分组名或通道名，全局唯一，不区分大小写。')}</td></tr>
                <tr><td class="mono" style="font-size:11.5px">content</td><td class="muted">string</td><td><span class="st st--warn"><i></i>${$t('是')}</span></td><td class="hint" style="font-size:11.5px">${$t('1–4000 字符，纯文本，不做标记解析。仅空格视为缺失。')}</td></tr>
                <tr><td class="mono" style="font-size:11.5px">title</td><td class="muted">string</td><td><span class="dim">${$t('否')}</span></td><td class="hint" style="font-size:11.5px">${$t('≤ 120 字符。群聊拼在正文首行。')}</td></tr>
                <tr><td class="mono" style="font-size:11.5px">link</td><td class="muted">string</td><td><span class="dim">${$t('否')}</span></td><td class="hint" style="font-size:11.5px">${$t('≤ 2048 字符，必须 http(s)，追加在正文末尾。')}</td></tr>
                <tr><td class="mono" style="font-size:11.5px">wait</td><td class="muted">enum</td><td><span class="dim">${$t('否')}</span></td><td class="hint" style="font-size:11.5px"><span class="mono" style="font-size:10.5px">low / normal / high</span>${$t('，默认 normal。令牌桶打满时的等待档位。')}</td></tr>
                <tr><td class="mono" style="font-size:11.5px">content_type</td><td class="muted">string</td><td><span class="dim">${$t('否')}</span></td><td class="hint" style="font-size:11.5px">${$t('仅接受 <span class="mono" style="font-size:10.5px">text</span>，传其他值返回 400。')}</td></tr>
              </tbody></table></div>
            <div class="card-foot">${$t('未知字段一律忽略，不会报错；<span class="mono" style="font-size:11px">target_type</span> 与 <span class="mono" style="font-size:11px">wait_ms</span> 会被静默忽略。')}</div></div>

          <div class="card"><div class="card-head"><h3>${$t('响应与元信息')}</h3><span class="sub">${$t('body 极简，元信息走响应头')}</span></div>
            <div class="card-body"><div class="grid g2" style="gap:12px">
              <div><div class="hint" style="margin-bottom:5px">${$t('成功 · 200')}</div><div class="code" style="font-size:10.5px">{<span class="k">"errcode"</span>: 0, <span class="k">"errmsg"</span>: <span class="s">"ok"</span>}</div></div>
              <div><div class="hint" style="margin-bottom:5px">${$t('部分失败 · 207')}</div><div class="code" style="font-size:10.5px">{<span class="k">"errcode"</span>: 2001,
 <span class="k">"errmsg"</span>: <span class="s">"partial failed: qq-main"</span>}</div></div></div>
              <div class="hr"></div>
              <div class="grid g2" style="gap:10px">
                <div class="inline" style="gap:8px;align-items:flex-start"><span class="tag tag--mono">X-Request-Id</span><span class="hint">${$t('每个响应的可读 ID，用于在日志页检索全链路。')}</span></div>
                <div class="inline" style="gap:8px;align-items:flex-start"><span class="tag tag--mono">X-Fallback-Used</span><span class="hint">${$t('仅触发兜底时出现，值为兜底通道名。')}</span></div>
                <div class="inline" style="gap:8px;align-items:flex-start"><span class="tag tag--mono">Retry-After</span><span class="hint">${$t('仅 429，正整数秒。')}</span></div>
                <div class="inline" style="gap:8px;align-items:flex-start"><span class="tag tag--mono">X-Source</span><span class="hint">${$t('请求头，可选，≤32 字符，仅用于日志归因。')}</span></div></div></div></div>

          <div class="card"><div class="card-head"><h3>${$t('错误码')}</h3><span class="sub">${$t('判断 errcode == 0 即可')}</span></div>
            <div class="tbl-wrap"><table class="tbl"><thead><tr><th style="width:12%">errcode</th><th style="width:10%">HTTP</th><th style="width:30%">errmsg</th><th>${$t('含义')}</th></tr></thead>
              <tbody>
                ${[
                  ['0', '200', 'ok', $t('全部成功（含兜底成功）')],
                  ['2001', '207', 'partial failed: a, b', $t('部分通道失败，errmsg 列出失败通道')],
                  ['1004', '400', 'content too long (max 4000)', $t('正文超长，截断后重试')],
                  ['1008', '400', 'invalid wait', $t('档位不在 low / normal / high 内')],
                  ['3002', '401', 'invalid token', $t('Token 不匹配，检查是否已重置')],
                  ['4001', '404', 'target not found', $t('用 /api/v1/targets 核对名称')],
                  ['5002', '429', 'duplicate suppressed (4/60s)', $t('窗口内同内容超上限，读 Retry-After')],
                  ['6002', '500', 'all channels failed', $t('含兜底在内全部失败，查日志')],
                ].map(([c, h, m, d]) => `<tr><td class="mono">${c}</td>
                  <td><span class="st st--${h === '200' ? 'ok' : h === '207' || h === '429' ? 'warn' : h === '401' ? 'err' : h === '404' ? 'idle' : 'err'}"><i></i>${h}</span></td>
                  <td class="mono" style="font-size:11px">${esc(m)}</td><td class="hint" style="font-size:11.5px">${d}</td></tr>`).join('')}
              </tbody></table></div></div>

          <div class="card"><div class="card-head"><h3>${$t('发送前自检')}</h3><span class="sub">GET /api/v1/targets</span></div>
            <div class="card-body"><p class="hint" style="margin-bottom:10px;font-size:12px">${$t('避免因拼错名字吃 404。返回扁平列表，用 <span class="mono" style="font-size:11px">kind</span> 区分通道与分组，不含任何密钥。')}</p>
              <div class="code" style="font-size:10.5px">{ <span class="k">"targets"</span>: [
  { <span class="k">"name"</span>: <span class="s">"ops"</span>, <span class="k">"kind"</span>: <span class="s">"group"</span>, <span class="k">"total_channels"</span>: 2, <span class="k">"enabled_channels"</span>: 2 },
  { <span class="k">"name"</span>: <span class="s">"qq-main"</span>, <span class="k">"kind"</span>: <span class="s">"channel"</span>, <span class="k">"type"</span>: <span class="s">"qq_bot"</span>, <span class="k">"status"</span>: <span class="s">"ok"</span> }
] }</div></div></div>
        </div>

        <div class="stack" style="position:sticky;top:100px">
          <div class="card"><div class="card-head"><h3>${$t('安全建议')}</h3></div>
            <div class="card-body" style="font-size:11.5px;color:var(--ink-3);line-height:1.8">
              <div class="inline" style="align-items:flex-start;gap:8px;margin-bottom:8px"><span class="dot dot--ok" style="margin-top:6px"></span><span>${$t('Token 泄露影响全通道，怀疑泄露请立即重置。')}</span></div>
              <div class="inline" style="align-items:flex-start;gap:8px;margin-bottom:8px"><span class="dot dot--ok" style="margin-top:6px"></span><span>${$t('反向代理叠加 IP 白名单或 Basic Auth 双保险。')}</span></div>
              <div class="inline" style="align-items:flex-start;gap:8px"><span class="dot dot--ok" style="margin-top:6px"></span><span>${$t('来源 IP 出现陌生地址时，先查审计日志再决定。')}</span></div></div></div>
          <div class="card"><div class="card-head"><h3>${$t('调用约定')}</h3></div>
            <div class="card-body tight"><p class="hint" style="font-size:11.5px;line-height:1.7">${$t('调用方 HTTP 超时应设为 <b style="color:var(--ink)">≥ 40 秒</b>：单通道预算 15s，重试与兜底后最坏约 30s。')}</p>
              <div class="hr" style="margin:10px 0"></div>
              <p class="hint" style="font-size:11.5px;line-height:1.7">${$t('超时后重试会产生重复消息——平台不支持幂等。网关以「重复内容抑制」封顶。')}</p></div></div>
          <div class="card"><div class="card-head"><h3>${$t('平台凭据')}</h3></div>
            <div class="card-body tight"><p class="hint" style="font-size:11.5px;line-height:1.7">${$t('Token 只有一份；各平台自己的 app_id / bot_token 在「通道」页配置。')}</p>
              <a class="btn btn-quiet btn-sm" style="width:100%;justify-content:center;margin-top:10px" href="#/platforms">${$t('平台接入步骤')}${icon('i-chev')}</a></div></div>
        </div>
      </div>
    </div></div></section>`;

  const exCode = $('#tk-ex');
  const exCopy = $('#tk-ex-copy');
  const exJsonParts = $('#tk-ex-json-parts');
  const exTabs = $$('#tk-ex-tabs [data-ex]');
  const exPanels = { json: [exJsonHtml, exJsonPlain], curl: [exCurlHtml, exCurlPlain], python: [esc(exPyPlain), exPyPlain] };
  const setExTab = (name) => {
    const [html, text] = exPanels[name] || exPanels.curl;
    exCode.innerHTML = html;
    exCopy.dataset.copy = text;
    exJsonParts.hidden = name !== 'json';
    exTabs.forEach((b) => {
      const on = b.dataset.ex === name;
      b.classList.toggle('on', on);
      b.setAttribute('aria-selected', on ? 'true' : 'false');
    });
  };
  exTabs.forEach((b) => b.addEventListener('click', () => setExTab(b.dataset.ex)));
  setExTab('curl');

  const tkVal = $('#tk-val');
  const tkBody = $('#tk-body');
  const tkEye = $('#tk-eye');
  const revealed = { on: false };
  const show = (on) => {
    revealed.on = on;
    tkBody.textContent = on ? plain : t.masked;
    tkVal.classList.toggle('on', on);
    tkEye.innerHTML = icon(on ? 'i-eye-off' : 'i-eye');
    tkEye.title = on ? $t('隐藏 Token') : $t('显示 Token');
    tkEye.setAttribute('aria-label', tkEye.title);
    tkEye.setAttribute('aria-pressed', on ? 'true' : 'false');
  };
  const toggle = async () => {
    if (revealed.on) { show(false); return; }
    try { await getPlain(); show(true); }
    catch (e) { toast(e.message, 'err'); }
  };
  // 只复制裸 Token，不带 Bearer 前缀
  const copy = async () => {
    try { copyText(await getPlain()); }
    catch (e) { toast(e.message, 'err'); }
  };
  tkEye.addEventListener('click', toggle);
  tkVal.addEventListener('click', copy);
  tkVal.addEventListener('keydown', (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); copy(); } });
  $('#tk-copy').addEventListener('click', copy);
  $('#tk-ex-token').addEventListener('click', copy);
  // 复制环境变量：裸 token，供 curl 示例直接引用
  $('#tk-env').addEventListener('click', async () => {
    try { copyText(`export NH_TOKEN='${await getPlain()}'`); }
    catch (e) { toast(e.message, 'err'); }
  });
  $('#tk-reset').addEventListener('click', () => { $('#reset-word').value = ''; $('#reset-err').style.display = 'none'; openModal('md-token-reset'); });
  $('#do-reset').addEventListener('click', async () => {
    if ($('#reset-word').value.trim() !== 'RESET') { $('#reset-err').style.display = 'flex'; return; }
    try {
      const r = await api('/token/reset', { method: 'POST', body: { confirm: 'RESET' } });
      plain = '';
      closeModals();
      $('#reveal-token').textContent = r.token;
      $('#reveal-copy').onclick = () => copyText(r.token);
      // .txt 保留裸 token（供脚本落盘）
      $('#reveal-download').onclick = () => downloadText('notify-hub-token.txt', r.token + '\n');
      openModal('md-reveal');
      toast($t('Token 已重置，旧值立即失效'), 'warn');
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
    ${pageHead({ eyebrow: $t('配置 / 系统'), title: $t('系统设置'), sub: $t('全部设置均为热加载，保存后 2 秒内生效，无需重启。兜底与自检已迁至独立页面。'),
      actions: `<a class="btn btn-line" href="#/fallback">${icon('i-shield')}${$t('兜底设置')}</a>` })}
    <div class="content"><div class="wrap">
      <div class="card" style="padding:0 20px">
        <div class="set-sec"><div class="l"><h3>${$t('投递与重试')}</h3><p>${$t('控制在平台失败时重试几次、每次等多久，以及单通道的总时间预算。')}</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>${$t('默认重试次数')}</b><span>${$t('0–5。按错误类型分级：限流与超时重试，配置类错误不重试。')}</span></div>
              <div class="ctl"><input class="input num" style="width:80px" id="s-retry" value="${num('retry_max')}"><span class="unit">${$t('次')}</span></div></div>
            <div class="set-row"><div class="info"><b>${$t('退避序列')}</b><span>${$t('固定值，与重试次数配合使用。')}</span></div>
              <div class="ctl"><span class="mono" style="font-size:11.5px;background:var(--surface-2);border:1px solid var(--line-2);border-radius:6px;padding:4px 10px">${esc(s.retry_backoff || '1s,3s')}</span></div></div>
            <div class="set-row"><div class="info"><b>${$t('单次请求超时')}</b><span>${$t('一次 HTTP 尝试的上限，必须小于总预算。')}</span></div>
              <div class="ctl"><input class="input num" style="width:80px" id="s-timeout" value="${num('channel_timeout_ms') / 1000}"><span class="unit">${$t('秒')}</span></div></div>
            <div class="set-row"><div class="info"><b>${$t('单通道投递预算')}</b><span>${$t('等待 + 请求 + 退避共用这一份预算，超出即放弃该通道并记 <span class="mono" style="font-size:10.5px">budget_exhausted</span>。')}</span></div>
              <div class="ctl"><input class="input num" style="width:80px" id="s-budget" value="${num('channel_budget_ms') / 1000}"><span class="unit">${$t('秒')}</span></div></div>
            <div class="set-row"><div class="info"><b>${$t('全局 QPS 上限')}</b><span>${$t('落在 API 入口，与通道级令牌桶相互独立。')}</span></div>
              <div class="ctl"><input class="input num" style="width:80px" id="s-qps" value="${num('global_qps')}"><span class="unit">QPS</span></div></div>
          </div></div>

        <div class="set-sec"><div class="l"><h3>${$t('限流等待档位')}</h3><p>${$t('调用方只能选 low / normal / high，填不了毫秒。档位值由这里维护。')}</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>low</b><span>${$t('拿不到令牌立刻失败，适合批量脚本。')}</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-low" value="${num('wait_low_ms')}"><span class="unit">ms</span></div></div>
            <div class="set-row"><div class="info"><b>normal</b><span>${$t('默认档位，缺省等 2 秒。')}</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-normal" value="${num('wait_normal_ms')}"><span class="unit">ms</span></div></div>
            <div class="set-row"><div class="info"><b>high</b><span>${$t('紧急告警使用，可等到约 2 个令牌。')}</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-high" value="${num('wait_high_ms')}"><span class="unit">ms</span></div></div>
            <div class="set-row"><div class="info"><b>${$t('默认档位')}</b><span>${$t('调用方未传 <span class="mono" style="font-size:10.5px">wait</span> 时使用。')}</span></div>
              <div class="ctl"><select class="select" style="width:120px" id="s-waitlevel">
                ${['low', 'normal', 'high'].map((x) => `<option ${s.wait_default_level === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div></div>
            <div class="notice notice--warn" style="margin-top:8px;padding:8px 10px">${icon('i-alert')}
              <div style="font-size:11.5px">${$t('校验规则：<span class="mono" style="font-size:10.5px">0 ≤ low &lt; normal &lt; high ≤ 预算</span>。违反时拒绝保存并指出越界项。')}</div></div>
          </div></div>

        <div class="set-sec"><div class="l"><h3>${$t('重复内容抑制')}</h3><p>${$t('不是幂等：窗口内允许重复，但超出上限直接拒绝，封住失控重试。')}</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>${$t('启用抑制')}</b><span>${$t('关闭后不再有任何拦截行为。')}</span></div>
              <div class="ctl"><label class="sw"><input type="checkbox" id="s-dedup" ${s.dedup_enabled === 'true' ? 'checked' : ''}><span class="sw-track"></span></label></div></div>
            <div class="set-row"><div class="info"><b>${$t('窗口长度')}</b><span>${$t('10–3600 秒。')}</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-window" value="${num('dedup_window_s')}"><span class="unit">${$t('秒')}</span></div></div>
            <div class="set-row"><div class="info"><b>${$t('窗口内上限')}</b><span>${$t('1–20 次，第 n+1 次返回 429 / 5002。')}</span></div>
              <div class="ctl"><input class="input num" style="width:90px" id="s-dedupmax" value="${num('dedup_max')}"><span class="unit">${$t('次')}</span></div></div>
            <div class="set-row"><div class="info"><b>${$t('豁免')}</b><span>${$t('兜底投递、手动重发、兜底自检不计数也不被抑制。')}</span></div>
              <div class="ctl"><span class="tag tag--accent">${$t('已内置')}</span></div></div>
          </div></div>

        <div class="set-sec"><div class="l"><h3>${$t('日志与存储')}</h3><p>${$t('告警正文常含手机号、身份证、邮箱，落库时间越长，PII 留存越多。')}</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>${$t('日志级别')}</b><span>${$t('debug 会增加请求级细节，排障后建议调回。')}</span></div>
              <div class="ctl"><select class="select" style="width:110px" id="s-loglevel">
                ${['debug', 'info', 'warn', 'error'].map((x) => `<option ${s.log_level === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div></div>
            <div class="set-row"><div class="info"><b>${$t('保留天数')}</b><span>${$t('到期由后台任务每日 03:00 清理。')}</span></div>
              <div class="ctl"><select class="select" style="width:110px" id="s-retention">
                ${[7, 30, 90, 180].map((x) => `<option value="${x}" ${num('retention_days') === x ? 'selected' : ''}>${$t('{n} 天', { n: x })}</option>`).join('')}</select></div></div>
            <div class="set-row"><div class="info"><b>${$t('记录消息正文')}</b><span>${$t('关闭后仅记长度，内容敏感场景使用（关闭后无法手动重发）。')}</span></div>
              <div class="ctl"><label class="sw"><input type="checkbox" id="s-logcontent" ${s.log_content === 'true' ? 'checked' : ''}><span class="sw-track"></span></label></div></div>
          </div></div>

        <div class="set-sec"><div class="l"><h3>${$t('安全与访问')}</h3><p>${$t('改密会立即使所有现存会话失效；trust_proxy 需要重启进程。')}</p></div>
          <div class="set-rows">
            <div class="set-row"><div class="info"><b>${$t('WebUI 密码')}</b><span>${$t('≥ 12 字符，需含字母与数字。bcrypt cost 10 存储。')}</span></div>
              <div class="ctl"><button class="btn btn-line btn-sm" id="s-pw">${$t('修改密码')}</button></div></div>
            <div class="set-row"><div class="info"><b>${$t('可信代理 trust_proxy')}</b><span>${$t('开启后从 X-Forwarded-For 取首个非私有地址，用于反代后还原真实 IP。')}<span class="hint--warn">${$t('保存即生效')}</span></span></div>
              <div class="ctl"><label class="sw"><input type="checkbox" id="s-trust" ${s.trust_proxy === 'true' ? 'checked' : ''}><span class="sw-track"></span></label></div></div>
          </div></div>
      </div>

      <div class="save-bar">
        <span class="st st--info"><i></i>${$t('修改后点击保存')}</span>
        <span class="hint">${$t('保存后 2s 内热加载，无需重启。')}</span>
        <div style="margin-left:auto;display:flex;gap:8px">
          <button class="btn btn-quiet" id="s-reload">${$t('放弃')}</button>
          <button class="btn btn-primary" id="s-save">${$t('保存更改')}</button></div>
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
    try { await api('/settings', { method: 'PUT', body }); toast($t('设置已保存，2s 内生效')); }
    catch (e) { toast(e.message, 'err'); }
  });
}

/* ---------------- 审计 ---------------- */

async function viewAudit(host) {
  const a = state.audit;
  const d = await api(`/audit?range=${a.range}&object_type=${encodeURIComponent(a.object_type)}&actor=${encodeURIComponent(a.actor)}`);
  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: $t('配置 / 审计'), title: $t('审计日志'), sub: $t('所有写操作留痕：通道、分组、兜底、Token、密码、登录。只读，保留 180 天。') })}
    <div class="content"><div class="wrap">
      <div class="card">
        <div class="filters">
          <div class="field"><select id="a-type"><option value="">${$t('全部对象')}</option>
            ${['channel', 'group', 'setting', 'token', 'session', 'message'].map((x) => `<option ${a.object_type === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div>
          <div class="field"><select id="a-actor"><option value="">${$t('全部操作人')}</option>
            ${['webui', 'api', 'system'].map((x) => `<option ${a.actor === x ? 'selected' : ''}>${x}</option>`).join('')}</select></div>
          <div class="field">${icon('i-clock')}<select id="a-range">
            <option value="today" ${a.range === 'today' ? 'selected' : ''}>${$t('今天')}</option>
            <option value="7d" ${a.range === '7d' ? 'selected' : ''}>${$t('近 7 天')}</option>
            <option value="30d" ${a.range === '30d' ? 'selected' : ''}>${$t('近 30 天')}</option></select></div>
          <div class="spacer"></div><span class="hint">${$t('保留 180 天 · 不可通过 WebUI 删除')}</span></div>
        <div class="tbl-wrap"><table class="tbl"><thead><tr>
          <th style="width:14%">${$t('时间')}</th><th style="width:10%">${$t('操作人')}</th><th style="width:16%">${$t('动作')}</th>
          <th style="width:26%">${$t('对象')}</th><th style="width:14%">IP</th><th class="r"></th></tr></thead>
          <tbody>${d.items.length ? d.items.map((x) => `<tr>
            <td class="num muted">${fmtTime(x.created_at)}</td>
            <td><span class="tag">${esc(x.actor)}</span></td>
            <td><span class="mono" style="font-size:11.5px">${esc(x.action)}</span></td>
            <td>${esc(x.object_type)} <span class="dim">${esc(x.object_id || '')}</span></td>
            <td class="mono muted" style="font-size:11.5px">${esc(x.ip || '—')}</td>
            <td class="r">${x.before_json || x.after_json ? `<button class="icon-btn" data-expand="${esc(x.id)}">${icon('i-chev')}</button>` : ''}</td></tr>
            ${x.before_json || x.after_json ? `<tr id="exp-${esc(x.id)}" style="display:none"><td colspan="6" style="padding:0 16px 14px;background:var(--surface-2)">
              <div class="grid g2" style="gap:10px">
                <div><div class="hint" style="margin-bottom:4px">${$t('变更前')}</div><div class="code" style="font-size:10.5px">${esc(x.before_json || '—')}</div></div>
                <div><div class="hint" style="margin-bottom:4px">${$t('变更后')}</div><div class="code" style="font-size:10.5px">${esc(x.after_json || '—')}</div></div></div>
              <div class="hint" style="margin-top:8px">User-Agent: ${esc(x.user_agent || '—')}</div></td></tr>` : ''}`).join('')
            : $t('<tr><td colspan="6"><div class="hint" style="padding:18px 0">该条件下没有审计记录</div></td></tr>')}</tbody></table></div>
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

/* ---------------- 平台接入 ---------------- */

// 平台清单来自已注册插件，新增插件自动出现在这里；每个平台的详细步骤在文档站。
// 只列带文档的插件：文档随插件走（webui/docs.html），缺了就点不出内容。
function viewPlatforms(host) {
  const provs = (state.providers || []).filter((p) => p.admin_ui && p.docs);
  const grid = provs.map((p) => `<button class="prov-card" data-doc="${esc(p.name)}">
      ${providerBadge(p)}
      <span class="prov-card-b"><b>${esc(p.display_name)}</b><span>${esc(p.description || '')}</span></span>
      ${icon('i-chev')}
    </button>`).join('') || `<div class="hint">${$t('还没有注册带管理页面的平台。')}</div>`;

  host.innerHTML = `<section class="view on">
    ${pageHead({ eyebrow: $t('文档 / 平台'), title: $t('平台接入'), sub: $t('各平台的凭据创建、字段说明与排错。调用方式与网关契约见「Token 与调用」，与平台无关。') })}
    <div class="content"><div class="wrap">
      <div class="card"><div class="card-body">
        <div style="display:grid;grid-template-columns:repeat(auto-fill,minmax(260px,1fr));gap:10px">${grid}</div>
        <p class="hint" style="margin-top:12px;font-size:11.5px">${$t('点平台打开该平台文档；新建通道的表单里也有同一份入口。')}</p>
      </div></div>
    </div></div></section>`;

  $$('#view [data-doc]').forEach((b) => b.addEventListener('click', () => {
    location.hash = '#/platforms/' + encodeURIComponent(b.dataset.doc);
  }));
}

/* ---------------- 平台文档（内联渲染） ----------------
 * 文档页是独立静态 HTML（自带头部与侧栏）。这里只取 main.doc-main 的正文注入主控，
 * 复用 /docs/docs.css 排版（容器本身就是 .doc-main），样式按需加载，首页不多一个请求。
 * 相比 iframe / 新标签页：URL 可分享（#/platforms/<name>）、无嵌套滚动、Ctrl+F 直接搜、
 * 主题与字体天然一致。
 */
const DOC_CACHE = new Map();
let docCssReady = null;

function loadDocCss() {
  if (docCssReady) return docCssReady;
  docCssReady = new Promise((ok, fail) => {
    const link = document.createElement('link');
    link.rel = 'stylesheet';
    link.href = '/docs/docs.css';
    link.onload = ok;
    link.onerror = () => { docCssReady = null; fail(new Error($t('文档样式加载失败'))); };
    document.head.appendChild(link);
  });
  return docCssReady;
}

async function loadDocHtml(name) {
  if (DOC_CACHE.has(name)) return DOC_CACHE.get(name);
  const res = await fetch('/docs/platforms/' + encodeURIComponent(name) + '.html', { credentials: 'same-origin' });
  if (!res.ok) throw new Error($t('没有找到该平台的接入文档。'));
  const html = await res.text();
  DOC_CACHE.set(name, html);
  return html;
}

// 解析静态页 → 返回可注入的 <main>（已按当前语言筛选、站内链接改写）。
async function buildPlatformDoc(name) {
  const safe = /^[a-z0-9_-]+$/i.test(name) ? name : '';
  if (!safe) throw new Error($t('没有找到该平台的接入文档。'));
  const [html] = await Promise.all([loadDocHtml(safe), loadDocCss()]);

  const doc = new DOMParser().parseFromString(html, 'text/html');
  const main = doc.querySelector('main.doc-main');
  if (!main) throw new Error($t('文档内容解析失败。'));

  // 正文是中英双块：只显示当前语言那一份。
  const lang = (typeof window.NH_LANG === 'function' ? window.NH_LANG() : 'zh');
  main.querySelectorAll('[data-doc-lang]').forEach((el) => { el.hidden = el.dataset.docLang !== lang; });

  // 站内绝对链接改写成主控路由，避免点一下就整页跳出控制台。
  // data-doc-go 记下目标平台：整页视图直接走 hash，浮层则自行接管（不换掉背后的插件页）。
  main.querySelectorAll('a[href]').forEach((a) => {
    const href = a.getAttribute('href') || '';
    const m = href.match(/^\/docs\/platforms\/([a-z0-9_-]+)\.html$/i);
    if (m) { a.setAttribute('href', '#/platforms/' + m[1]); a.dataset.docGo = m[1]; return; }
    if (href === '/' || href === '/docs/' || href === '/docs/index.html') {
      a.setAttribute('href', '#/platforms'); a.dataset.docGo = ''; return;
    }
    if (/^https?:\/\//i.test(href)) { a.target = '_blank'; a.rel = 'noopener'; return; }
    if (href.startsWith('/')) a.removeAttribute('href'); // 其余站内路径在控制台内无对应视图，降级为纯文本
  });
  return { main, name: safe };
}

// 整页视图：#/platforms/<name>
async function renderPlatformDoc(host, name) {
  const { main, name: safe } = await buildPlatformDoc(name);

  host.innerHTML = `<section class="view on"><div class="content"><div class="wrap" style="max-width:1180px">
    <div class="doc-embed-bar">
      <a class="btn btn-quiet btn-sm" href="#/platforms">${icon('i-arrow', ' flip')}${$t('返回平台接入')}</a>
      <span class="sp"></span>
      <a class="btn btn-quiet btn-sm" href="/docs/platforms/${esc(safe)}.html" target="_blank" rel="noopener">${$t('新窗口打开')}${icon('i-chev')}</a>
    </div>
    <div class="doc-main doc-embed"></div>
  </div></div></section>`;

  host.querySelector('.doc-embed').appendChild(main);
  window.scrollTo({ top: 0 });
}

/* ---------------- 文档浮层（插件页内打开） ----------------
 * 插件页跑在 #/p/<name> 的 iframe 里，跳整页会把「新增通道」抽屉里未提交的表单冲掉。
 * 这里用浮层盖在主控上，背后 iframe、抽屉、输入值全都不动，关掉即回。
 * 浮层内点平台互链只换浮层内容，不碰 location.hash。
 */
let docOv = null;

function ensureDocOverlay() {
  if (docOv) return docOv;
  docOv = document.createElement('div');
  docOv.className = 'doc-ov';
  docOv.id = 'doc-ov';
  docOv.hidden = true;
  docOv.innerHTML = `<div class="doc-ov-back" data-doc-close></div>
    <div class="doc-ov-panel" role="dialog" aria-modal="true" aria-labelledby="doc-ov-t">
      <div class="doc-ov-head">
        <span class="doc-ov-title" id="doc-ov-t"></span>
        <span class="sp"></span>
        <a class="btn btn-quiet btn-sm" id="doc-ov-raw" target="_blank" rel="noopener" hidden>${$t('新窗口打开')}${icon('i-chev')}</a>
        <button class="icon-btn" type="button" data-doc-close aria-label="${esc($t('关闭'))}" title="${esc($t('关闭'))}">${icon('i-x')}</button>
      </div>
      <div class="doc-ov-body" id="doc-ov-body"></div>
    </div>`;
  document.body.appendChild(docOv);
  docOv.addEventListener('click', (e) => {
    if (e.target.closest('[data-doc-close]')) { closeDocOverlay(); return; }
    const go = e.target.closest('[data-doc-go]');
    if (!go) return;
    e.preventDefault(); // 浮层里不跳 hash，否则整页视图会盖在插件页上面
    if (go.dataset.docGo) openDocOverlay(go.dataset.docGo);
    else closeDocOverlay();
  });
  return docOv;
}

async function openDocOverlay(name) {
  const el = ensureDocOverlay();
  const body = $('#doc-ov-body');
  const title = $('#doc-ov-t');
  el.hidden = false;
  document.body.style.overflow = 'hidden';
  title.textContent = '';
  const raw = $('#doc-ov-raw');
  raw.hidden = true;
  body.innerHTML = `<div class="hint" style="padding:48px 0;text-align:center">${$t('加载中…')}</div>`;
  try {
    const { main, name: safe } = await buildPlatformDoc(name);
    body.innerHTML = '';
    body.appendChild(main);
    body.scrollTop = 0;
    const shown = main.querySelector('[data-doc-lang]:not([hidden])') || main;
    const h1 = shown.querySelector('h1');
    title.textContent = h1 ? h1.textContent.trim() : safe;
    raw.href = '/docs/platforms/' + encodeURIComponent(safe) + '.html';
    raw.hidden = false;
  } catch (e) {
    body.innerHTML = `<div style="padding:24px"><div class="notice notice--err">${icon('i-alert')}<div>${esc(e.message)}</div></div></div>`;
  }
  const close = el.querySelector('.icon-btn');
  if (close) close.focus();
}

function closeDocOverlay() {
  if (!docOv || docOv.hidden) return false;
  docOv.hidden = true;
  document.body.style.overflow = document.querySelector('.drawer.on, .modal.on') ? 'hidden' : '';
  return true;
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

function confirmDialog(title, desc, onOk, okLabel = $t('确认')) {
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
    navigator.clipboard.writeText(text).then(() => toast($t('已复制'))).catch(() => fallbackCopy(text));
  } else fallbackCopy(text);
}
function fallbackCopy(text) {
  const ta = document.createElement('textarea');
  ta.value = text; ta.style.position = 'fixed'; ta.style.opacity = '0';
  document.body.appendChild(ta); ta.select();
  try { document.execCommand('copy'); toast($t('已复制')); } catch (_) { toast($t('复制失败，请手动选择'), 'err'); }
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
  const langBtn = e.target.closest('[data-lang]');
  if (langBtn) { NH_SET_LANG(langBtn.dataset.lang); return; }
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
      reveal.textContent = show ? $t('隐藏') : $t('显示');
    }
    return;
  }
  const revealEl = e.target.closest('[data-reveal-el]');
  if (revealEl) {
    const input = document.getElementById(revealEl.dataset.revealEl);
    if (input) {
      const show = input.type === 'password';
      input.type = show ? 'text' : 'password';
      const use = revealEl.querySelector('use');
      if (use) use.setAttribute('href', '/assets/icons.svg#' + (show ? 'i-eye-off' : 'i-eye'));
    }
    return;
  }
  const relog = e.target.closest('[data-relog]');
  if (relog) { e.preventDefault(); openLogSafe(relog.dataset.relog); return; }
});
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape') return;
  if (closeDocOverlay()) return; // 浮层开着时只关浮层，别动背后
  closeDrawers(); closeModals();
});

$('#g-save').addEventListener('click', saveGroup);

$('#pw-save').addEventListener('click', async () => {
  const oldPw = $('#pw-old').value, n1 = $('#pw-new').value, n2 = $('#pw-new2').value;
  const err = $('#pw-err');
  err.style.display = 'none';
  if (n1 !== n2) { err.textContent = $t('两次输入的新密码不一致'); err.style.display = 'flex'; return; }
  try {
    await api('/password', { method: 'POST', body: { old: oldPw, new: n1 } });
    closeModals();
    toast($t('密码已修改，请重新登录'), 'warn');
    state.me = null;
    setTimeout(() => renderLogin(), 600);
  } catch (e) { err.textContent = e.message; err.style.display = 'flex'; }
});
