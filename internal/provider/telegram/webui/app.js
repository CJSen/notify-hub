/* Telegram 插件管理页（原生 JS，无构建步骤）
   只通过主程序公共 API 与 /admin/api/providers/telegram/* 工作。
   公共能力（请求/CSRF/toast/浮层/只读态/嵌入适配）来自 /assets/plugin.js。 */
'use strict';

const { api, papi, toast, esc, icon, qs, qsa, relTime, health } = NH;

const state = {
  me: null,
  meta: null,
  channels: [],
  groups: [],
  editing: null,
};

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

/* ---------------- 启动 ---------------- */

async function boot() {
  NH.embed.hideBack();
  try {
    state.me = await api('/me');
  } catch (_) {
    return; // api() 已跳登录页
  }
  try {
    const list = await api('/providers');
    state.meta = (list.providers || []).find((p) => p.name === NH.provider) || null;
  } catch (_) { /* 元数据只用于展示 */ }
  if (state.meta) {
    qs('#plg-ver').textContent = 'v' + (state.meta.version || '');
    document.title = `${state.meta.display_name} · notify-hub`;
    if (state.meta.short_name) qs('.plg-title .tbadge').textContent = state.meta.short_name;
    if (state.meta.display_name) qs('.plg-title h1').textContent = state.meta.display_name;
  }
  await loadAll();
  NH.openFromQuery(openForm);
}

async function loadAll() {
  try {
    const pl = await api('/providers').catch(() => ({ providers: [] }));
    state.meta = state.meta || (pl.providers || []).find((p) => p.name === NH.provider) || null;
    const [ch, gr] = await Promise.all([api('/channels'), api('/groups')]);
    const want = state.meta && state.meta.channel_type;
    state.channels = (ch.channels || []).filter((c) => !want || c.type === want);
    state.groups = gr.groups || [];
    renderList();
  } catch (e) {
    toast(e.message, 'err');
  }
}

/* ---------------- 列表 ---------------- */

function renderList() {
  const rows = state.channels;
  qs('#plg-count').textContent = `${rows.length} 个通道 · ${rows.filter((c) => c.enabled).length} 个启用`;
  if (!rows.length) {
    qs('#plg-rows').innerHTML = `<tr><td colspan="6"><div class="plg-empty">
      <p>还没有 Telegram 通道</p>
      <button class="btn btn-primary btn-sm" id="plg-empty-add">${icon('i-plus')}新增第一个通道</button>
    </div></td></tr>`;
    qs('#plg-empty-add').addEventListener('click', () => openForm(null));
    return;
  }
  qs('#plg-rows').innerHTML = rows.map((c) => {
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
  qsa('[data-test]').forEach((b) => b.addEventListener('click', async () => {
    b.disabled = true;
    toast('正在发送测试消息…', 'warn');
    try {
      const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? '测试消息已送达' : `测试失败：${r.errmsg}`, r.errcode === 0 ? 'ok' : 'err');
      await loadAll();
    } catch (e) { toast(e.message, 'err'); }
    b.disabled = false;
  }));
  qsa('[data-edit]').forEach((b) => b.addEventListener('click', () => openForm(b.dataset.edit)));
  // 行内非交互区域 → 只读明细
  qsa('#plg-rows tr[data-row]').forEach((tr) => tr.addEventListener('click', (e) => {
    if (e.target.closest('button, a, input, select, label')) return;
    openForm(tr.dataset.row, true);
  }));
  qsa('[data-del]').forEach((b) => b.addEventListener('click', () => {
    const c = state.channels.find((x) => x.id === b.dataset.del);
    if (!c) return;
    const refs = (c.groups || []).length;
    confirmDialog(`删除通道 ${c.name}？`,
      refs ? `该通道被 ${refs} 个分组引用，删除后会级联移除成员关系，但不会删除分组。` : '删除后名称会被释放，投递记录仍可追溯。',
      async () => {
        await api(`/channels/${c.id}`, { method: 'DELETE' });
        toast('通道已删除');
        await loadAll();
        NH.embed.changed();
      });
  }));
  qsa('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
    try {
      await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } });
      toast('已更新，2s 内生效');
      await loadAll();
      NH.embed.changed();
    } catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
  }));
}

/* ---------------- 表单 ---------------- */

function setTokenVisible(on) {
  const input = qs('#pf-token');
  const eye = qs('#pf-token-eye');
  if (!input || !eye) return;
  input.type = on ? 'text' : 'password';
  const title = on ? '隐藏 Bot Token' : '显示 Bot Token';
  eye.innerHTML = icon(on ? 'i-eye-off' : 'i-eye');
  eye.title = title;
  eye.setAttribute('aria-label', title);
  eye.setAttribute('aria-pressed', on ? 'true' : 'false');
}

function openForm(id, readonly) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  if (id && !c) { toast('通道不存在', 'err'); return; }
  state.editing = c || null;
  qs('#dw-channel-t').textContent = readonly && c ? `通道详情 · ${c.name}` : (c ? `编辑通道 · ${c.name}` : '新增 Telegram 通道');
  qs('#pf-name').value = c ? c.name : '';
  qs('#pf-token').value = '';
  qs('#pf-token').placeholder = c && c.has_secret && c.has_secret.bot_token ? '已设置，留空表示不修改' : '123456789:AA...';
  setTokenVisible(false);
  qs('#pf-bot-state').textContent = '';
  const cfg = (c && c.config) || {};
  qs('#pf-chat-id').value = cfg.chat_id || '';
  qs('#pf-thread').value = cfg.thread_id || '';
  qs('#pf-preview').checked = cfg.disable_preview !== 'false';
  qs('#pf-timeout').value = c && c.timeout_ms ? c.timeout_ms / 1000 : 0;
  qs('#pf-rate').value = c ? c.rate_per_min : 18;
  qs('#pf-rate-hint').textContent = `平台约 ${(c && c.rate_limit) || 20} 条/分/会话，只能调低。`;
  qs('#pf-enabled').checked = c ? c.enabled : true;
  qs('#pf-groups').innerHTML = state.groups.length ? state.groups.map((g) => {
    const on = c ? (c.groups || []).some((x) => x.id === g.id) : false;
    return `<button type="button" class="chip ${on ? 'on' : ''}" data-gid="${esc(g.id)}">${esc(g.name)}<span class="n">${g.total}</span></button>`;
  }).join('') : '<span class="hint">还没有分组</span>';
  qsa('#pf-groups .chip').forEach((b) => b.addEventListener('click', () => b.classList.toggle('on')));
  updateCurl();

  const p = qs('#dw-channel .drawer-head p');
  p.dataset.orig = p.dataset.orig || p.textContent;
  p.textContent = readonly ? '只读明细。需要修改请在通道列表中点「编辑」。' : p.dataset.orig;
  NH.readonly('dw-channel', !!readonly);
  openDrawer('dw-channel');
}

function payload() {
  const groupIDs = qsa('#pf-groups .chip.on').map((b) => b.dataset.gid);
  const timeout = Math.round(parseFloat(qs('#pf-timeout').value || '0') * 1000) || 0;
  const rate = parseFloat(qs('#pf-rate').value || '0') || 0;
  const body = {
    name: qs('#pf-name').value.trim(),
    type: (state.meta && state.meta.channel_type) || '',
    enabled: qs('#pf-enabled').checked,
    timeout_ms: timeout,
    rate_per_min: rate,
    groups: groupIDs,
    config: {
      bot_token: qs('#pf-token').value,
      chat_id: qs('#pf-chat-id').value.trim(),
      thread_id: String(parseInt(qs('#pf-thread').value || '0', 10) || 0),
      disable_preview: qs('#pf-preview').checked ? 'true' : 'false',
    },
  };
  if (!body.config.bot_token) delete body.config.bot_token;
  // thread_id=0 不上报，避免覆盖默认值
  if (body.config.thread_id === '0') delete body.config.thread_id;
  return body;
}

async function save(testAfter) {
  const body = payload();
  if (!body.type) return toast('插件元数据未就绪，请刷新页面', 'err');
  if (!body.name) return toast('请填写通道名称', 'err');
  if (!state.editing && !body.config.bot_token) return toast('请填写 Bot Token', 'err');
  if (!qs('#pf-chat-id').value.trim()) return toast('请填写 chat_id', 'err');
  const btn = testAfter ? qs('#pf-test') : qs('#pf-save');
  btn.disabled = true;
  try {
    let id = state.editing ? state.editing.id : null;
    if (id) await api(`/channels/${id}`, { method: 'PUT', body });
    else { const r = await api('/channels', { method: 'POST', body }); id = r.id; }
    closeDrawers();
    toast(testAfter ? '已保存，正在发送测试…' : '通道已保存');
    await loadAll();
    NH.embed.changed();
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
  const body = { bot_token: qs('#pf-token').value.trim() };
  if (!body.bot_token && state.editing) body.channel_id = state.editing.id;
  return body;
}

async function checkBot() {
  const btn = qs('#pf-bot-check');
  const out = qs('#pf-bot-state');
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
  body.chat_id = qs('#pf-chat-id').value.trim();
  const thread = parseInt(qs('#pf-thread').value || '0', 10) || 0;
  if (thread > 0) body.thread_id = thread;
  body.disable_preview = qs('#pf-preview').checked;
  body.text = `notify-hub 测试消息 · ${body.chat_id || ''} · ${new Date().toLocaleString('zh-CN')}`;
  if (!body.chat_id) return toast('请先填写 chat_id', 'err');
  const btn = qs('#pf-send-test');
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
  const list = qs('#plg-chats');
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
    qsa('.plg-chat').forEach((b) => b.addEventListener('click', () => {
      qs('#pf-chat-id').value = b.dataset.chat;
      qs('#pf-chat-id').classList.add('flash');
      setTimeout(() => qs('#pf-chat-id').classList.remove('flash'), 1200);
      closeModals();
      toast('已填入 chat_id，记得保存通道');
    }));
  } catch (e) {
    list.innerHTML = `<div class="notice notice--err"><div>${esc(e.message)}</div></div>`;
  }
}

/* 调用示例：跟随通道名称实时更新，内容与文档里的 curl 保持一致 */
function updateCurl() {
  const el = qs('#pf-curl');
  if (!el) return;
  const name = qs('#pf-name').value.trim() || 'tg-main';
  el.innerHTML = `<span class="k">curl</span> -X POST ${esc(location.origin)}/api/v1/notify \
  -H <span class="s">"Authorization: Bearer $NH_TOKEN"</span> \
  -H <span class="s">"Content-Type: application/json"</span> \
  -d <span class="s">'{"target":"<b class="t">${esc(name)}</b>","title":"连通性测试","content":"来自 notify-hub 的测试消息 · 通道「${esc(name)}」"}'</span>`;
}

async function copyCurl() {
  const el = qs('#pf-curl');
  if (!el) return;
  const ok = await NH.copy(el.innerText);
  toast(ok ? '已复制' : '复制失败，请手动选择', ok ? 'ok' : 'err');
}

/* ---------------- 浮层 ---------------- */

function openDrawer(id) {
  NH.overlay.close('.drawer.on');
  NH.overlay.open(id);
}
function closeDrawers() {
  NH.overlay.close('.drawer.on');
}
function openModal(id) {
  NH.overlay.close('.modal.on');
  NH.overlay.open(id);
}
function closeModals() {
  NH.overlay.close('.modal.on');
}

function confirmDialog(title, desc, onOk, okLabel = '确认') {
  qs('#md-confirm-t').textContent = title;
  qs('#md-confirm-d').textContent = desc;
  qs('#md-confirm-ok').textContent = okLabel;
  qs('#md-confirm-ok').onclick = async () => {
    qs('#md-confirm-ok').disabled = true;
    try { await onOk(); closeModals(); } catch (e) { toast(e.message, 'err'); }
    qs('#md-confirm-ok').disabled = false;
  };
  openModal('md-confirm');
}

/* ---------------- 事件绑定 ---------------- */

NH.overlay.wire();

qs('#plg-add').addEventListener('click', () => openForm(null));
qs('#plg-refresh').addEventListener('click', async () => { await loadAll(); toast('已刷新'); });
qs('#pf-name').addEventListener('input', updateCurl);
qs('#pf-curl-copy').addEventListener('click', copyCurl);
qs('#pf-save').addEventListener('click', () => save(false));
qs('#pf-test').addEventListener('click', () => save(true));
qs('#pf-send-test').addEventListener('click', sendTest);
qs('#pf-bot-check').addEventListener('click', checkBot);
qs('#pf-chat-fetch').addEventListener('click', openChatPicker);
qs('#pf-token-eye').addEventListener('click', () => setTokenVisible(qs('#pf-token').type === 'password'));
qs('#md-chats-reload').addEventListener('click', openChatPicker);

document.addEventListener('DOMContentLoaded', boot);
