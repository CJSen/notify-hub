/* 示例渠道插件页（原生 JS，无构建步骤）。
 *
 * 页面自己负责：列表怎么渲染、表单有哪些字段、保存前做什么校验。
 * 公共能力（CSRF、请求、toast、抽屉、只读态、嵌入适配）全部来自 /assets/plugin.js，
 * 复制本插件时这些都不用再抄一遍。
 */
'use strict';

const { api, papi, toast, esc, icon, qs, qsa, health } = NH;

const state = { meta: null, channels: [], editing: null };

/* ---------------- 启动 ---------------- */

async function boot() {
  NH.embed.hideBack();
  NH.drawer.wire();

  try {
    const list = await api('/providers');
    state.meta = (list.providers || []).find((p) => p.name === NH.provider) || null;
  } catch (e) { toast(e.message, 'err'); }

  if (state.meta) {
    qs('#plg-ver').textContent = 'v' + (state.meta.version || '');
    document.title = `${state.meta.display_name} · notify-hub`;
    if (state.meta.short_name) qs('.plg-title .tbadge').textContent = state.meta.short_name;
    if (state.meta.display_name) qs('.plg-title h1').textContent = state.meta.display_name;
  }
  await loadAll();
  NH.openFromQuery(openForm);
}

// 通道类型来自插件元数据，页面里不再硬编码；插件未注册时列表自然为空。
function channelType() {
  return (state.meta && state.meta.channel_type) || '';
}

async function loadAll() {
  try {
    const ch = await api('/channels');
    const want = channelType();
    state.channels = (ch.channels || []).filter((c) => c.type === want);
    renderList();
  } catch (e) { toast(e.message, 'err'); }
}

/* ---------------- 列表 ---------------- */

function renderList() {
  qs('#plg-count').textContent = `${state.channels.length} 个通道`;
  qs('#plg-rows').innerHTML = state.channels.length ? state.channels.map((c) => `<tr data-row="${esc(c.id)}">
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

  qsa('[data-test]').forEach((b) => b.addEventListener('click', async () => {
    b.disabled = true;
    toast('正在发送测试消息…', 'warn');
    try {
      const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
      await loadAll();
    } catch (e) { toast(e.message, 'err'); } finally { b.disabled = false; }
  }));

  qsa('[data-edit]').forEach((b) => b.addEventListener('click', () => openForm(b.dataset.edit)));

  // 行内非交互区域 → 只读明细
  qsa('#plg-rows tr[data-row]').forEach((tr) => tr.addEventListener('click', (e) => {
    if (e.target.closest('button, a, input, select, label')) return;
    openForm(tr.dataset.row, true);
  }));

  qsa('[data-del]').forEach((b) => b.addEventListener('click', async () => {
    if (!confirm('删除后名称会被释放，投递记录仍可追溯。确认删除？')) return;
    try {
      await api(`/channels/${b.dataset.del}`, { method: 'DELETE' });
      toast('通道已删除'); NH.embed.changed(); await loadAll();
    } catch (e) { toast(e.message, 'err'); }
  }));

  qsa('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
    try {
      await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } });
      toast('已更新，2s 内生效');
    } catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
  }));
}

/* ---------------- 表单 ---------------- */

function openForm(id, readonly) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  state.editing = c;
  qs('#dw-channel-t').textContent = readonly && c ? `通道详情 · ${c.name}` : (c ? `编辑通道 · ${c.name}` : '新增通道');
  qs('#pf-name').value = c ? c.name : '';
  qs('#pf-url').value = c ? (c.config || {}).webhook_url || '' : '';

  // 密钥不回填明文：只提示「已配置」，留空表示不修改（主控 mergeConfig 保证）。
  const hasTok = !!(c && c.has_secret && c.has_secret.auth_token);
  const tok = qs('#pf-token');
  tok.value = '';
  tok.placeholder = hasTok ? '已配置，留空则不修改' : '可选，Bearer <token>';

  qs('#pf-rate').value = c ? c.rate_per_min || 20 : 20;
  qs('#pf-timeout').value = c ? Math.round((c.timeout_ms || 0) / 1000) : 0;
  qs('#pf-enabled').checked = c ? c.enabled : true;
  qs('#pf-probe-state').textContent = '接收方需接受 POST application/json。';

  if (readonly) {
    const p = qs('#dw-channel .drawer-head p');
    p.dataset.orig = p.dataset.orig || p.textContent;
    p.textContent = '只读明细。需要修改请在通道列表中点「编辑」。';
  } else {
    const p = qs('#dw-channel .drawer-head p');
    if (p.dataset.orig) p.textContent = p.dataset.orig;
  }
  NH.readonly('dw-channel', !!readonly);
  NH.drawer.open('dw-channel');
}

// 收集表单配置；密钥留空时不提交该键，主控据此保留旧值。
function formConfig() {
  const cfg = { webhook_url: qs('#pf-url').value.trim() };
  const tok = qs('#pf-token').value.trim();
  if (tok) cfg.auth_token = tok;
  return cfg;
}

async function saveChannel(testAfter) {
  const name = qs('#pf-name').value.trim();
  const cfg = formConfig();
  if (!name) return toast('请填写通道名称', 'err');
  if (!cfg.webhook_url) return toast('请填写 webhook_url', 'err');
  const body = {
    name,
    type: channelType(),
    config: cfg,
    rate_per_min: Number(qs('#pf-rate').value) || 0,
    timeout_ms: (Number(qs('#pf-timeout').value) || 0) * 1000,
    enabled: qs('#pf-enabled').checked,
  };
  const btn = testAfter ? qs('#pf-test') : qs('#pf-save');
  btn.disabled = true;
  try {
    let id = state.editing ? state.editing.id : null;
    if (id) await api(`/channels/${id}`, { method: 'PUT', body });
    else { const r = await api('/channels', { method: 'POST', body }); id = r.id; }
    NH.drawer.close(); state.editing = null;
    toast(testAfter ? '已保存，正在发送测试…' : '通道已保存');
    NH.embed.changed(); await loadAll();
    if (testAfter) {
      const r = await api(`/channels/${id}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
    }
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

// 保存前试发：不落库，用当前表单里的配置直接投递一条。
async function sendTest() {
  const cfg = formConfig();
  if (!cfg.webhook_url) return toast('请先填写 webhook_url', 'err');
  const btn = qs('#pf-send-test');
  btn.disabled = true;
  toast('正在试发…', 'warn');
  try {
    const r = await papi('/send-test', {
      method: 'POST',
      body: { url: cfg.webhook_url, auth_token: cfg.auth_token || '', text: `notify-hub 测试消息 · 示例渠道 · ${new Date().toLocaleString('zh-CN')}` },
    });
    if (r.ok) toast(`已送达${r.message_id ? `（message_id=${r.message_id}）` : ''}`);
    else toast(`试发失败：${r.error}`, 'err');
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* ---------------- 事件绑定 ---------------- */

qs('#plg-refresh').addEventListener('click', () => { loadAll(); toast('已刷新'); });
qs('#plg-add').addEventListener('click', () => openForm(null));
qs('#pf-save').addEventListener('click', () => saveChannel(false));
qs('#pf-test').addEventListener('click', () => saveChannel(true));
qs('#pf-send-test').addEventListener('click', sendTest);

qs('#pf-probe').addEventListener('click', async (e) => {
  const url = qs('#pf-url').value.trim();
  if (!url) return toast('请先填写 webhook_url', 'err');
  const b = e.currentTarget; b.disabled = true;
  const st = qs('#pf-probe-state');
  st.textContent = '探测中…';
  try {
    const r = await papi('/probe', { method: 'POST', body: { url } });
    st.textContent = `可连接 · HTTP ${r.status} · ${r.latency_ms}ms`;
  } catch (err) {
    st.textContent = err.message;
  } finally { b.disabled = false; }
});

boot();
