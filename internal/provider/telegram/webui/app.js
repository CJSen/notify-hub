/* Telegram 插件管理页（原生 JS，无构建步骤）
   只通过主程序公共 API 与 /admin/api/providers/telegram/* 工作。 */
'use strict';

const PROVIDER = (location.pathname.match(/^\/admin\/providers\/([^/]+)/) || [])[1] || 'telegram';
const PAPI = `/admin/api/providers/${PROVIDER}`;

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
const icon = (id, cls = '') => `<svg class="i${cls ? ' ' + cls : ''}" aria-hidden="true"><use href="/assets/icons.svg#${id}"/></svg>`;
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

const state = {
  me: null,
  meta: null,
  channels: [],
  groups: [],
  editing: null,
};

/* ---------------- 基础工具 ---------------- */

function csrf() {
  const m = document.cookie.match(/(?:^|;\s*)nh_csrf=([^;]+)/);
  return m ? decodeURIComponent(m[1]) : '';
}

async function request(url, opts = {}) {
  const method = opts.method || 'GET';
  const headers = { 'Content-Type': 'application/json' };
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf();
  const res = await fetch(url, {
    method, headers, credentials: 'same-origin',
    body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
  });
  let data = null;
  try { data = await res.json(); } catch (_) { /* ignore */ }
  if (res.status === 401) { location.href = '/'; throw new Error('登录已失效'); }
  if (!res.ok || !data || data.ok === false) {
    throw new Error((data && data.error) || `HTTP ${res.status}`);
  }
  return data.data;
}

const api = (path, opts) => request('/admin/api' + path, opts);
const papi = (path, opts) => request(PAPI + path, opts);

function toast(msg, kind = 'ok') {
  const box = $('#toasts');
  const el = document.createElement('div');
  el.className = 'toast';
  el.innerHTML = `<span class="dot dot--${kind === 'err' ? 'err' : kind === 'warn' ? 'warn' : 'ok'}"></span><span>${esc(msg)}</span>`;
  box.appendChild(el);
  requestAnimationFrame(() => el.classList.add('on'));
  setTimeout(() => { el.classList.add('out'); setTimeout(() => el.remove(), 220); }, 3600);
}

// 会话类型中文化：私聊的 id 就是 user id，容易被误当成群 id。
function chatTypeText(t) {
  switch (t) {
    case 'private': return '私聊 · user id';
    case 'group': return '群组';
    case 'supergroup': return '超级群';
    case 'channel': return '频道';
    default: return t || '';
  }
}

function relTime(ts) {
  if (!ts) return '从未';
  const s = Math.floor(Date.now() / 1000) - ts;
  if (s < 60) return '刚刚';
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`;
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`;
  return `${Math.floor(s / 86400)} 天前`;
}

function health(c) {
  if (!c.enabled) return '<span class="st st--idle"><i></i>已禁用</span>';
  if (c.status === 'ok') return '<span class="st st--ok"><i></i>正常</span>';
  if (c.status === 'inactive') return '<span class="st st--idle"><i></i>未激活</span>';
  return `<span class="st st--err"><i></i>异常</span>`;
}

/* ---------------- 启动 ---------------- */

async function boot() {
  // 被主控制台以 iframe 嵌入时，侧栏已提供导航，页内不再重复「返回控制台」
  if (window.self !== window.top) {
    document.body.classList.add('plg-embed');
    const back = document.querySelector('.plg-back');
    if (back) back.remove();
  }
  try {
    state.me = await api('/me');
  } catch (_) {
    return; // api() 已跳登录页
  }
  try {
    const list = await api('/providers');
    state.meta = (list.providers || []).find((p) => p.name === PROVIDER) || null;
  } catch (_) { /* 元数据只用于展示 */ }
  if (state.meta) {
    $('#plg-ver').textContent = 'v' + (state.meta.version || '');
    document.title = `${state.meta.display_name} · notify-hub`;
    if (state.meta.short_name) $('.plg-title .tbadge').textContent = state.meta.short_name;
    if (state.meta.display_name) $('.plg-title h1').textContent = state.meta.display_name;
  }
  await loadAll();
  openFromQuery();
}

async function loadAll() {
  try {
    const pl = await api('/providers').catch(() => ({ providers: [] }));
    state.meta = state.meta || (pl.providers || []).find((p) => p.name === PROVIDER) || null;
    const [ch, gr] = await Promise.all([api('/channels'), api('/groups')]);
    const want = state.meta && state.meta.channel_type;
    state.channels = (ch.channels || []).filter((c) => !want || c.type === want);
    state.groups = gr.groups || [];
    renderList();
  } catch (e) {
    toast(e.message, 'err');
  }
}

// 被主控 iframe 嵌入时，增删改后通知外壳刷新侧栏计数（独立打开时无副作用）。
function notifyHost() {
  if (window.self === window.top) return;
  try { window.parent.postMessage({ type: 'nh:meta-changed' }, location.origin); } catch (_) { /* ignore */ }
}

function openFromQuery() {
  const q = new URLSearchParams(location.search);
  if (q.has('edit')) openForm(q.get('edit'));
  else if (q.has('view')) openForm(q.get('view'), true); // 主控制台点行打开只读明细
  else if (q.has('new')) openForm(null);
  if (q.has('edit') || q.has('view') || q.has('new')) history.replaceState(null, '', location.pathname);
}

/* ---------------- 列表 ---------------- */

function renderList() {
  const rows = state.channels;
  $('#plg-count').textContent = `${rows.length} 个通道 · ${rows.filter((c) => c.enabled).length} 个启用`;
  if (!rows.length) {
    $('#plg-rows').innerHTML = `<tr><td colspan="6"><div class="plg-empty">
      <p>还没有 Telegram 通道</p>
      <button class="btn btn-primary btn-sm" id="plg-empty-add">${icon('i-plus')}新增第一个通道</button>
    </div></td></tr>`;
    $('#plg-empty-add').addEventListener('click', () => openForm(null));
    return;
  }
  $('#plg-rows').innerHTML = rows.map((c) => {
    const cfg = c.config || {};
    return `<tr data-row="${esc(c.id)}">
      <td><div class="name"><b>${esc(c.name)}</b>
        <div class="mono" style="font-size:10.5px;color:var(--ink-4)">${
          c.is_fallback ? '兜底通道' : c.groups && c.groups.length ? '属于 ' + c.groups.map((g) => esc(g.name)).join('、') : '未加入分组'
        }</div></div></td>
      <td class="mono" style="font-size:11px;color:var(--ink-3)"><span class="trunc" title="${esc(cfg.chat_id || '')}">${esc(cfg.chat_id || '—')}</span></td>
      <td class="muted num">${cfg.thread_id ? esc(cfg.thread_id) : '—'}</td>
      <td>${health(c)}<div class="hint" style="margin-top:2px">最近成功 ${relTime(c.last_ok_at)}</div></td>
      <td><label class="sw"><input type="checkbox" ${c.enabled ? 'checked' : ''} data-toggle="${esc(c.id)}"><span class="sw-track"></span></label></td>
      <td class="r"><div class="row-act">
        <button class="icon-btn" title="测试发送" data-test="${esc(c.id)}">${icon('i-send')}</button>
        <button class="icon-btn" title="编辑" data-edit="${esc(c.id)}">${icon('i-edit')}</button>
        <button class="icon-btn" title="删除" data-del="${esc(c.id)}">${icon('i-trash')}</button>
      </div></td>
    </tr>`;
  }).join('');
  bindRows();
}

function bindRows() {
  $$('[data-test]').forEach((b) => b.addEventListener('click', async () => {
    b.disabled = true;
    toast('正在发送测试消息…', 'warn');
    try {
      const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
      await loadAll();
    } catch (e) { toast(e.message, 'err'); }
    b.disabled = false;
  }));
  $$('[data-edit]').forEach((b) => b.addEventListener('click', () => openForm(b.dataset.edit)));
  // 行内非交互区域 → 只读明细
  $$('#plg-rows tr[data-row]').forEach((tr) => tr.addEventListener('click', (e) => {
    if (e.target.closest('button, a, input, select, label')) return;
    openForm(tr.dataset.row, true);
  }));
  $$('[data-del]').forEach((b) => b.addEventListener('click', () => {
    const c = state.channels.find((x) => x.id === b.dataset.del);
    if (!c) return;
    const refs = (c.groups || []).length;
    confirmDialog(`删除通道 ${c.name}？`,
      refs ? `该通道被 ${refs} 个分组引用，删除后会级联移除成员关系，但不会删除分组。` : '删除后名称会被释放，投递记录仍可追溯。',
      async () => {
        await api(`/channels/${c.id}`, { method: 'DELETE' });
        toast('通道已删除');
        await loadAll();
        notifyHost();
      });
  }));
  $$('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
    try {
      await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } });
      toast('已更新，2s 内生效');
      await loadAll();
      notifyHost();
    } catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
  }));
}

/* ---------------- 表单 ---------------- */

function setTokenVisible(on) {
  const input = $('#pf-token');
  const eye = $('#pf-token-eye');
  if (!input || !eye) return;
  input.type = on ? 'text' : 'password';
  const title = on ? '隐藏 Bot Token' : '显示 Bot Token';
  eye.innerHTML = icon(on ? 'i-eye-off' : 'i-eye');
  eye.title = title;
  eye.setAttribute('aria-label', title);
  eye.setAttribute('aria-pressed', on ? 'true' : 'false');
}

// 只读态：禁用表单控件、隐藏保存类按钮，标题切到「通道详情」。
function applyReadonly(on) {
  const dw = $('#dw-channel');
  if (!dw) return;
  dw.classList.toggle('ro', on);
  $$('.drawer-body input, .drawer-body select, .drawer-body textarea', dw).forEach((el) => { el.disabled = on; });
  $$('.drawer-body button', dw).forEach((b) => { if (b.id === 'pf-curl-copy') return; b.disabled = on; });
  $$('.drawer-foot .btn', dw).forEach((b) => {
    if (b.hasAttribute('data-close')) { b.textContent = on ? '关闭' : '取消'; return; }
    b.style.display = on ? 'none' : '';
  });
  const p = dw.querySelector('.drawer-head p');
  if (p) {
    p.dataset.orig = p.dataset.orig || p.textContent;
    p.textContent = on ? '只读明细。需要修改请在通道列表中点「编辑」。' : p.dataset.orig;
  }
}

function openForm(id, readonly = false) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  if (id && !c) { toast('通道不存在', 'err'); return; }
  state.editing = c || null;
  $('#dw-channel-t').textContent = readonly && c ? `通道详情 · ${c.name}` : (c ? `编辑通道 · ${c.name}` : '新增 Telegram 通道');
  $('#pf-name').value = c ? c.name : '';
  $('#pf-token').value = '';
  $('#pf-token').placeholder = c && c.has_secret && c.has_secret.bot_token ? '已设置，留空表示不修改' : '123456789:AA...';
  setTokenVisible(false);
  $('#pf-bot-state').textContent = '';
  const cfg = (c && c.config) || {};
  $('#pf-chat-id').value = cfg.chat_id || '';
  $('#pf-thread').value = cfg.thread_id || '';
  $('#pf-preview').checked = cfg.disable_preview !== 'false';
  $('#pf-timeout').value = c && c.timeout_ms ? c.timeout_ms / 1000 : 0;
  $('#pf-rate').value = c ? c.rate_per_min : 18;
  $('#pf-rate-hint').textContent = `平台约 ${(c && c.rate_limit) || 20} 条/分/会话，只能调低。`;
  $('#pf-enabled').checked = c ? c.enabled : true;
  $('#pf-groups').innerHTML = state.groups.length ? state.groups.map((g) => {
    const on = c ? (c.groups || []).some((x) => x.id === g.id) : false;
    return `<button type="button" class="chip ${on ? 'on' : ''}" data-gid="${esc(g.id)}">${esc(g.name)}<span class="n">${g.total}</span></button>`;
  }).join('') : '<span class="hint">还没有分组</span>';
  $$('#pf-groups .chip').forEach((b) => b.addEventListener('click', () => b.classList.toggle('on')));
  updateCurl();
  applyReadonly(readonly);
  openDrawer('dw-channel');
}

function payload() {
  const groupIDs = $$('#pf-groups .chip.on').map((b) => b.dataset.gid);
  const timeout = Math.round(parseFloat($('#pf-timeout').value || '0') * 1000) || 0;
  const rate = parseFloat($('#pf-rate').value || '0') || 0;
  const body = {
    name: $('#pf-name').value.trim(),
    type: (state.meta && state.meta.channel_type) || 'telegram_bot',
    enabled: $('#pf-enabled').checked,
    timeout_ms: timeout,
    rate_per_min: rate,
    groups: groupIDs,
    config: {
      bot_token: $('#pf-token').value,
      chat_id: $('#pf-chat-id').value.trim(),
      thread_id: String(parseInt($('#pf-thread').value || '0', 10) || 0),
      disable_preview: $('#pf-preview').checked ? 'true' : 'false',
    },
  };
  if (!body.config.bot_token) delete body.config.bot_token;
  // thread_id=0 不上报，避免覆盖默认值
  if (body.config.thread_id === '0') delete body.config.thread_id;
  return body;
}

async function save(testAfter) {
  const body = payload();
  if (!body.name) return toast('请填写通道名称', 'err');
  if (!state.editing && !body.config.bot_token) return toast('请填写 Bot Token', 'err');
  if (!$('#pf-chat-id').value.trim()) return toast('请填写 chat_id', 'err');
  const btn = testAfter ? $('#pf-test') : $('#pf-save');
  btn.disabled = true;
  try {
    let id = state.editing ? state.editing.id : null;
    if (id) await api(`/channels/${id}`, { method: 'PUT', body });
    else { const r = await api('/channels', { method: 'POST', body }); id = r.id; }
    closeDrawers();
    toast(testAfter ? '已保存，正在发送测试…' : '通道已保存');
    await loadAll();
    notifyHost();
    if (testAfter) {
      const r = await api(`/channels/${id}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
    }
    state.editing = null;
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* ---------------- 平台专属动作 ---------------- */

function tokenOrChannel() {
  const body = { bot_token: $('#pf-token').value.trim() };
  if (!body.bot_token && state.editing) body.channel_id = state.editing.id;
  return body;
}

async function checkBot() {
  const btn = $('#pf-bot-check');
  const out = $('#pf-bot-state');
  btn.disabled = true;
  out.textContent = '检测中…';
  try {
    const r = await papi('/bot/check', { method: 'POST', body: tokenOrChannel() });
    out.textContent = r.username ? `已连接 @${r.username}` : `已连接 ${r.name || ''}`;
    toast('Bot Token 有效');
  } catch (e) {
    out.textContent = e.message;
    toast(e.message, 'err');
  }
  btn.disabled = false;
}

async function sendTest() {
  const body = tokenOrChannel();
  body.chat_id = $('#pf-chat-id').value.trim();
  const thread = parseInt($('#pf-thread').value || '0', 10) || 0;
  if (thread > 0) body.thread_id = thread;
  body.disable_preview = $('#pf-preview').checked;
  body.text = `notify-hub 测试消息 · ${body.chat_id || ''} · ${new Date().toLocaleString('zh-CN')}`;
  if (!body.chat_id) return toast('请先填写 chat_id', 'err');
  const btn = $('#pf-send-test');
  btn.disabled = true;
  toast('正在试发…', 'warn');
  try {
    const r = await papi('/send-test', { method: 'POST', body });
    if (r.ok) toast(`已送达（message_id=${r.message_id || '—'}）`);
    else toast(`试发失败：${r.error}`, 'err');
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

async function openChatPicker() {
  const list = $('#plg-chats');
  list.innerHTML = '<div class="hint">正在读取…</div>';
  openModal('md-chats');
  try {
    const r = await papi('/chats', { method: 'POST', body: tokenOrChannel() });
    const chats = r.chats || [];
    if (!chats.length) {
      list.innerHTML = '<div class="notice notice--plain"><div>还没有收到过消息。请先在 Telegram 里给机器人发一句话（群/频道则把机器人拉进去发一条），再点「刷新列表」。</div></div>';
      return;
    }
    list.innerHTML = chats.map((c) => `<button type="button" class="plg-chat" data-chat="${esc(c.id)}">
      <span class="plg-chat-t">${esc(c.title || c.id)}</span>
      <span class="mono">${esc(c.id)}</span>
      <span class="tag${c.type === 'private' ? ' tag--accent' : ''}">${esc(chatTypeText(c.type))}</span>
    </button>`).join('');
    $$('.plg-chat').forEach((b) => b.addEventListener('click', () => {
      $('#pf-chat-id').value = b.dataset.chat;
      $('#pf-chat-id').classList.add('flash');
      setTimeout(() => $('#pf-chat-id').classList.remove('flash'), 1200);
      closeModals();
      toast('已填入 chat_id，记得保存通道');
    }));
  } catch (e) {
    list.innerHTML = `<div class="notice notice--err"><div>${esc(e.message)}</div></div>`;
  }
}


/* 调用示例：跟随通道名称实时更新，内容与文档里的 curl 保持一致 */
function updateCurl() {
  const el = $('#pf-curl');
  if (!el) return;
  const name = $('#pf-name').value.trim() || 'tg-main';
  el.innerHTML = `<span class="k">curl</span> -X POST ${esc(location.origin)}/api/v1/notify \
  -H <span class="s">"Authorization: Bearer $NH_TOKEN"</span> \
  -H <span class="s">"Content-Type: application/json"</span> \
  -d <span class="s">'{"target":"<b class="t">${esc(name)}</b>","title":"连通性测试","content":"来自 notify-hub 的测试消息 · 通道「${esc(name)}」"}'</span>`;
}

function copyCurl() {
  const el = $('#pf-curl');
  if (!el) return;
  const text = el.innerText;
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

/* ---------------- 通用交互 ---------------- */

function openModal(id) {
  closeModals();
  $('#scrim').classList.add('on');
  document.getElementById(id).classList.add('on');
  document.body.style.overflow = 'hidden';
}
function closeModals() {
  $$('.modal.on').forEach((m) => m.classList.remove('on'));
  if (!$('.drawer.on')) {
    $('#scrim').classList.remove('on');
    document.body.style.overflow = '';
  }
}
function openDrawer(id) {
  closeDrawers();
  $('#scrim').classList.add('on');
  document.getElementById(id).classList.add('on');
  document.body.style.overflow = 'hidden';
}
function closeDrawers() {
  $$('.drawer.on').forEach((d) => d.classList.remove('on'));
  if (!$('.modal.on')) {
    $('#scrim').classList.remove('on');
    document.body.style.overflow = '';
  }
}

function confirmDialog(title, desc, onOk, okLabel = '确认') {
  $('#md-confirm-t').textContent = title;
  $('#md-confirm-d').textContent = desc;
  $('#md-confirm-ok').textContent = okLabel;
  $('#md-confirm-ok').onclick = async () => {
    $('#md-confirm-ok').disabled = true;
    try { await onOk(); closeModals(); } catch (e) { toast(e.message, 'err'); }
    $('#md-confirm-ok').disabled = false;
  };
  openModal('md-confirm');
}

/* ---------------- 事件绑定 ---------------- */

document.addEventListener('click', (e) => {
  if (e.target.closest('[data-close]')) { closeDrawers(); closeModals(); }
});
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') { closeDrawers(); closeModals(); }
});

$('#plg-add').addEventListener('click', () => openForm(null));
$('#plg-refresh').addEventListener('click', async () => { await loadAll(); toast('已刷新'); });
$('#pf-name').addEventListener('input', updateCurl);
$('#pf-curl-copy').addEventListener('click', copyCurl);
$('#pf-save').addEventListener('click', () => save(false));
$('#pf-test').addEventListener('click', () => save(true));
$('#pf-send-test').addEventListener('click', sendTest);
$('#pf-bot-check').addEventListener('click', checkBot);
$('#pf-chat-fetch').addEventListener('click', openChatPicker);
$('#pf-token-eye').addEventListener('click', () => setTokenVisible($('#pf-token').type === 'password'));
$('#md-chats-reload').addEventListener('click', openChatPicker);
$('#scrim').addEventListener('click', () => { closeDrawers(); closeModals(); });

document.addEventListener('DOMContentLoaded', boot);
