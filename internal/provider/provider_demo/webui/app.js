/* 示例渠道插件页（原生 JS，无构建步骤）。
   只通过主程序公共 API 与 /admin/api/providers/provider_demo/* 工作。 */
'use strict';

const PROVIDER = (location.pathname.match(/^\/admin\/providers\/([^/]+)/) || [])[1] || 'provider_demo';
const PAPI = `/admin/api/providers/${PROVIDER}`;

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

const state = { meta: null, channels: [], editing: null };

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
  const el = document.createElement('div');
  el.className = 'toast';
  el.innerHTML = `<span class="dot dot--${kind === 'err' ? 'err' : kind === 'warn' ? 'warn' : 'ok'}"></span><span>${esc(msg)}</span>`;
  $('#toasts').appendChild(el);
  setTimeout(() => el.remove(), 3600);
}

function health(c) {
  if (!c.enabled) return '<span class="st st--idle"><i></i>已禁用</span>';
  if (c.status === 'ok') return '<span class="st st--ok"><i></i>正常</span>';
  if (c.status === 'inactive') return '<span class="st st--idle"><i></i>未激活</span>';
  return '<span class="st st--err"><i></i>异常</span>';
}

// 被主控 iframe 嵌入时，增删改后通知外壳刷新侧栏计数（独立打开时无副作用）。
function notifyHost() {
  if (window.self === window.top) return;
  try { window.parent.postMessage({ type: 'nh:meta-changed' }, location.origin); } catch (_) { /* ignore */ }
}

/* ---------------- 启动 ---------------- */

async function boot() {
  if (window.self !== window.top) {
    document.body.classList.add('plg-embed');
    const back = $('.plg-back');
    if (back) back.remove(); // 嵌入时侧栏已提供导航，页内不再重复
  }
  try {
    const list = await api('/providers');
    state.meta = (list.providers || []).find((p) => p.name === PROVIDER) || null;
  } catch (e) { toast(e.message, 'err'); }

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
    const ch = await api('/channels');
    const want = (state.meta && state.meta.channel_type) || 'demo_webhook';
    state.channels = (ch.channels || []).filter((c) => c.type === want);
    renderList();
  } catch (e) { toast(e.message, 'err'); }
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
  $('#plg-count').textContent = `${state.channels.length} 个通道`;
  $('#plg-rows').innerHTML = state.channels.length ? state.channels.map((c) => `<tr data-row="${esc(c.id)}">
    <td><b>${esc(c.name)}</b></td>
    <td><span class="mono" style="font-size:11px">${esc((c.config || {}).webhook_url || '—')}</span></td>
    <td>${health(c)}</td>
    <td><label class="check"><input type="checkbox" data-toggle="${c.id}" ${c.enabled ? 'checked' : ''}></label></td>
    <td class="r"><div class="row-act">
      <button class="btn btn-quiet btn-sm" data-test="${c.id}">测试</button>
      <button class="icon-btn" title="编辑" data-edit="${c.id}">${icon('i-edit')}</button>
      <button class="icon-btn" title="删除" data-del="${c.id}">${icon('i-trash')}</button>
    </div></td>
  </tr>`).join('') : `<tr><td colspan="5"><div class="hint" style="padding:22px 0;text-align:center">还没有通道，点右上角「新增通道」</div></td></tr>`;

  $$('[data-test]').forEach((b) => b.addEventListener('click', async () => {
    b.disabled = true;
    toast('正在发送测试消息…', 'warn');
    try {
      const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
      await loadAll();
    } catch (e) { toast(e.message, 'err'); } finally { b.disabled = false; }
  }));

  $$('[data-edit]').forEach((b) => b.addEventListener('click', () => openForm(b.dataset.edit)));

  // 行内非交互区域 → 只读明细
  $$('#plg-rows tr[data-row]').forEach((tr) => tr.addEventListener('click', (e) => {
    if (e.target.closest('button, a, input, select, label')) return;
    openForm(tr.dataset.row, true);
  }));

  $$('[data-del]').forEach((b) => b.addEventListener('click', async () => {
    if (!confirm('删除后名称会被释放，投递记录仍可追溯。确认删除？')) return;
    try {
      await api(`/channels/${b.dataset.del}`, { method: 'DELETE' });
      toast('通道已删除'); notifyHost(); await loadAll();
    } catch (e) { toast(e.message, 'err'); }
  }));

  $$('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
    try {
      await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } });
      toast('已更新，2s 内生效');
    } catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
  }));
}

function icon(id) {
  return `<svg class="i" aria-hidden="true"><use href="/assets/icons.svg#${id}"/></svg>`;
}

/* ---------------- 表单 ---------------- */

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
  state.editing = c;
  $('#dw-channel-t').textContent = readonly && c ? `通道详情 · ${c.name}` : (c ? `编辑通道 · ${c.name}` : '新增通道');
  $('#pf-name').value = c ? c.name : '';
  $('#pf-url').value = c ? (c.config || {}).webhook_url || '' : '';
  $('#pf-rate').value = c ? c.rate_per_min || 20 : 20;
  $('#pf-timeout').value = c ? Math.round((c.timeout_ms || 0) / 1000) : 0;
  $('#pf-enabled').checked = c ? c.enabled : true;
  $('#pf-probe-state').textContent = '接收方需接受 POST application/json。';
  applyReadonly(readonly);
  openDrawer('dw-channel');
}

async function saveChannel(testAfter) {
  const name = $('#pf-name').value.trim();
  const url = $('#pf-url').value.trim();
  if (!name) return toast('请填写通道名称', 'err');
  if (!url) return toast('请填写 webhook_url', 'err');
  const body = {
    name, type: 'demo_webhook',
    config: { webhook_url: url },
    rate_per_min: Number($('#pf-rate').value) || 0,
    timeout_ms: (Number($('#pf-timeout').value) || 0) * 1000,
    enabled: $('#pf-enabled').checked,
  };
  const btn = testAfter ? $('#pf-test') : $('#pf-save');
  btn.disabled = true;
  try {
    let id = state.editing ? state.editing.id : null;
    if (id) await api(`/channels/${id}`, { method: 'PUT', body });
    else { const r = await api('/channels', { method: 'POST', body }); id = r.id; }
    closeDrawers(); state.editing = null;
    toast(testAfter ? '已保存，正在发送测试…' : '通道已保存');
    notifyHost(); await loadAll();
    if (testAfter) {
      const r = await api(`/channels/${id}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
    }
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

// 保存前试发：不落库，用当前表单里的地址直接投递一条。
async function sendTest() {
  const url = $('#pf-url').value.trim();
  if (!url) return toast('请先填写 webhook_url', 'err');
  const body = {
    url,
    text: `notify-hub 测试消息 · 示例渠道 · ${new Date().toLocaleString('zh-CN')}`,
  };
  const btn = $('#pf-send-test');
  btn.disabled = true;
  toast('正在试发…', 'warn');
  try {
    const r = await papi('/send-test', { method: 'POST', body });
    if (r.ok) toast(`已送达${r.message_id ? `（message_id=${r.message_id}）` : ''}`);
    else toast(`试发失败：${r.error}`, 'err');
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* ---------------- 抽屉 ---------------- */

function openDrawer(id) {
  $('#scrim').classList.add('on');
  document.getElementById(id).classList.add('on');
  document.body.style.overflow = 'hidden';
}
function closeDrawers() {
  $$('.drawer.on').forEach((d) => d.classList.remove('on'));
  $('#scrim').classList.remove('on');
  document.body.style.overflow = '';
}

/* ---------------- 事件绑定 ---------------- */

$('#plg-refresh').addEventListener('click', () => { loadAll(); toast('已刷新'); });
$('#plg-add').addEventListener('click', () => openForm(null));
$('#pf-save').addEventListener('click', () => saveChannel(false));
$('#pf-test').addEventListener('click', () => saveChannel(true));
$('#pf-send-test').addEventListener('click', sendTest);

$('#pf-probe').addEventListener('click', async (e) => {
  const url = $('#pf-url').value.trim();
  if (!url) return toast('请先填写 webhook_url', 'err');
  const b = e.currentTarget; b.disabled = true;
  const st = $('#pf-probe-state');
  st.textContent = '探测中…';
  try {
    const r = await papi('/probe', { method: 'POST', body: { url } });
    st.textContent = `可连接 · HTTP ${r.status} · ${r.latency_ms}ms`;
  } catch (err) {
    st.textContent = err.message;
  } finally { b.disabled = false; }
});

$$('[data-close]').forEach((b) => b.addEventListener('click', closeDrawers));
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeDrawers(); });

boot();
