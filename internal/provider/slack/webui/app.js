/* Slack 插件管理页（原生 JS，无构建步骤）
   只通过主程序公共 API 与 /admin/api/providers/slack/* 工作。
   公共能力（请求/CSRF/toast/浮层/只读态/嵌入适配）来自 /assets/plugin.js。 */
'use strict';

const { api, papi, toast, esc, icon, qs, qsa, relTime, health } = NH;
// 文案统一走词表：中文原文即 key，英文缺省回退中文。
const T = NH.t;

const state = {
  me: null,
  meta: null,
  channels: [],
  groups: [],
  editing: null,
  // 选择器是否已展开「成员」：刷新列表时保持当前模式，不来回跳。
  pickerMembers: false,
};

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

// 后端在 send_mode 缺省时按「填了哪个凭据」推断，列表也照同一规则展示，
// 避免存量数据在界面上显示成另一种方式。
function isWebhook(cfg) {
  if (cfg.send_mode) return cfg.send_mode === 'webhook';
  return !!cfg.webhook_url && !cfg.bot_token;
}

function modeText(cfg) {
  return isWebhook(cfg) ? 'Webhook' : 'Bot Token';
}

// webhook 地址只展示域名，避免整条凭据出现在列表里。
function targetText(cfg) {
  if (isWebhook(cfg)) {
    try { return new URL(cfg.webhook_url || '').host || T('已配置'); } catch (_) { return T('已配置'); }
  }
  return cfg.channel || '—';
}

function renderList() {
  const rows = state.channels;
  qs('#plg-count').textContent = T('{n} 个通道 · {m} 个启用', { n: rows.length, m: rows.filter((c) => c.enabled).length });
  if (!rows.length) {
    qs('#plg-rows').innerHTML = `<tr><td colspan="6"><div class="plg-empty">
      <p>${esc(T('还没有 Slack 通道'))}</p>
      <button class="btn btn-primary btn-sm" id="plg-empty-add">${icon('i-plus')}${esc(T('新增第一个通道'))}</button>
    </div></td></tr>`;
    qs('#plg-empty-add').addEventListener('click', () => openForm(null));
    return;
  }
  qs('#plg-rows').innerHTML = rows.map((c) => {
    const cfg = c.config || {};
    return `<tr data-row="${esc(c.id)}">
      <td><div class="name"><b>${esc(c.name)}</b>
        <div class="mono" style="font-size:10.5px;color:var(--ink-4)">${
          c.is_fallback ? esc(T('兜底通道')) : c.groups && c.groups.length ? esc(T('属于 {names}', { names: c.groups.map((g) => g.name).join('、') })) : esc(T('未加入分组'))
        }</div></div></td>
      <td><span class="tag">${esc(modeText(cfg))}</span></td>
      <td class="mono" style="font-size:11px;color:var(--ink-3)"><span class="trunc" title="${esc(targetText(cfg))}">${esc(targetText(cfg))}</span></td>
      <td>${health(c)}<div class="hint" style="margin-top:2px">${esc(T('最近成功'))} ${esc(relTime(c.last_ok_at))}</div></td>
      <td><label class="sw"><input type="checkbox" ${c.enabled ? 'checked' : ''} data-toggle="${esc(c.id)}"><span class="sw-track"></span></label></td>
      <td class="r"><div class="row-act">
        <button class="icon-btn" title="${esc(T('测试发送'))}" data-test="${esc(c.id)}">${icon('i-send')}</button>
        <button class="icon-btn" title="${esc(T('编辑'))}" data-edit="${esc(c.id)}">${icon('i-edit')}</button>
        <button class="icon-btn" title="${esc(T('删除'))}" data-del="${esc(c.id)}">${icon('i-trash')}</button>
      </div></td>
    </tr>`;
  }).join('');
  bindRows();
}

function bindRows() {
  qsa('[data-test]').forEach((b) => b.addEventListener('click', async () => {
    b.disabled = true;
    toast(T('正在发送测试消息…'), 'warn');
    try {
      const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? T('测试消息已送达') : T('测试失败：{msg}', { msg: r.errmsg }), r.errcode === 0 ? 'ok' : 'err');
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
    confirmDialog(T('删除通道 {name}？', { name: c.name }),
      refs ? T('该通道被 {n} 个分组引用，删除后会级联移除成员关系，但不会删除分组。', { n: refs }) : T('删除后名称会被释放，投递记录仍可追溯。'),
      async () => {
        await api(`/channels/${c.id}`, { method: 'DELETE' });
        toast(T('通道已删除'));
        await loadAll();
        NH.embed.changed();
      });
  }));
  qsa('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
    try {
      await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } });
      toast(T('已更新，2s 内生效'));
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
  const title = on ? T('隐藏 Bot Token') : T('显示 Bot Token');
  eye.innerHTML = icon(on ? 'i-eye-off' : 'i-eye');
  eye.title = title;
  eye.setAttribute('aria-label', title);
  eye.setAttribute('aria-pressed', on ? 'true' : 'false');
}

// 按投递方式显示对应的凭据字段；两种方式互斥，避免表单里出现用不上的必填项。
function applyMode() {
  const mode = qs('#pf-mode').value;
  qsa('.pf-bot-only').forEach((el) => { el.hidden = mode !== 'bot'; });
  qsa('.pf-webhook-only').forEach((el) => { el.hidden = mode !== 'webhook'; });
}

function openForm(id, readonly) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  if (id && !c) { toast(T('通道不存在'), 'err'); return; }
  state.editing = c || null;
  qs('#dw-channel-t').textContent = readonly && c ? T('通道详情 · {name}', { name: c.name })
    : (c ? T('编辑通道 · {name}', { name: c.name }) : T('新增 Slack 通道'));
  qs('#pf-name').value = c ? c.name : '';
  const cfg = (c && c.config) || {};
  qs('#pf-mode').value = cfg.send_mode === 'webhook' ? 'webhook' : 'bot';
  qs('#pf-token').value = '';
  qs('#pf-token').placeholder = c && c.has_secret && c.has_secret.bot_token ? T('已设置，留空表示不修改') : 'xoxb-1234567890-...';
  setTokenVisible(false);
  qs('#pf-bot-state').textContent = '';
  qs('#pf-channel').value = cfg.channel || '';
  // webhook_url 是可回填的凭证型地址（只在审计里打码），编辑态直接展示。
  qs('#pf-webhook').value = cfg.webhook_url || '';
  qs('#pf-webhook').type = 'password';
  qs('#pf-timeout').value = c && c.timeout_ms ? c.timeout_ms / 1000 : 0;
  qs('#pf-rate').value = c ? c.rate_per_min : 50;
  qs('#pf-rate-hint').textContent = T('Slack 约 {n} 条/分/频道，只能调低。', { n: (c && c.rate_limit) || 60 });
  qs('#pf-enabled').checked = c ? c.enabled : true;
  NH.groups.mount('#pf-groups', state.groups, c);
  applyMode();
  updateCurl();

  const p = qs('#dw-channel .drawer-head p');
  p.dataset.orig = p.dataset.orig || p.textContent;
  p.textContent = readonly ? T('只读明细。需要修改请在通道列表中点「编辑」。') : p.dataset.orig;
  NH.readonly('dw-channel', !!readonly);
  openDrawer('dw-channel');
}

function payload() {
  const groupIDs = NH.groups.pick('#pf-groups');
  const timeout = Math.round(parseFloat(qs('#pf-timeout').value || '0') * 1000) || 0;
  const rate = parseFloat(qs('#pf-rate').value || '0') || 0;
  const mode = qs('#pf-mode').value;
  const config = { send_mode: mode };
  if (mode === 'webhook') {
    config.webhook_url = qs('#pf-webhook').value.trim();
  } else {
    config.bot_token = qs('#pf-token').value;
    config.channel = qs('#pf-channel').value.trim();
    if (!config.bot_token) delete config.bot_token; // 留空不修改
  }
  return {
    name: qs('#pf-name').value.trim(),
    type: (state.meta && state.meta.channel_type) || '',
    enabled: qs('#pf-enabled').checked,
    timeout_ms: timeout,
    rate_per_min: rate,
    groups: groupIDs,
    config,
  };
}

async function save(testAfter) {
  const body = payload();
  if (!body.type) return toast(T('插件元数据未就绪，请刷新页面'), 'err');
  if (!body.name) return toast(T('请填写通道名称'), 'err');
  const mode = body.config.send_mode;
  if (mode === 'bot') {
    if (!state.editing && !body.config.bot_token) return toast(T('请填写 Bot Token'), 'err');
    if (!body.config.channel) return toast(T('请填写频道'), 'err');
  } else if (!body.config.webhook_url) {
    return toast(T('请填写 Incoming Webhook URL'), 'err');
  }
  const btn = testAfter ? qs('#pf-test') : qs('#pf-save');
  btn.disabled = true;
  try {
    let id = state.editing ? state.editing.id : null;
    if (id) await api(`/channels/${id}`, { method: 'PUT', body });
    else { const r = await api('/channels', { method: 'POST', body }); id = r.id; }
    closeDrawers();
    toast(testAfter ? T('已保存，正在发送测试…') : T('通道已保存'));
    await loadAll();
    NH.embed.changed();
    if (testAfter) {
      const r = await api(`/channels/${id}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? T('测试消息已送达') : T('测试失败：{msg}', { msg: r.errmsg }), r.errcode === 0 ? 'ok' : 'err');
    }
    state.editing = null;
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* ---------------- 平台专属动作 ---------------- */

// 编辑态不重填 token 时，带上已保存通道的 id，让后端从库里取回凭据。
function credBody() {
  const body = { bot_token: qs('#pf-token').value.trim() };
  if (!body.bot_token && state.editing) body.channel_id = state.editing.id;
  return body;
}

async function checkBot() {
  const btn = qs('#pf-bot-check');
  const out = qs('#pf-bot-state');
  btn.disabled = true;
  out.textContent = T('检测中…');
  try {
    const r = await papi('/bot/check', { method: 'POST', body: credBody() });
    out.textContent = T('已连接 {name}', { name: `${r.team || ''}${r.user ? ' · ' + r.user : ''}` });
    toast(T('Bot Token 有效'));
  } catch (e) {
    out.textContent = e.message;
    toast(e.message, 'err');
  }
  btn.disabled = false;
}

function testBody() {
  const mode = qs('#pf-mode').value;
  const body = { send_mode: mode };
  if (mode === 'webhook') {
    body.webhook_url = qs('#pf-webhook').value.trim();
  } else {
    Object.assign(body, credBody());
    body.channel = qs('#pf-channel').value.trim();
    if (state.editing) body.config_channel_id = state.editing.id;
  }
  return body;
}

async function sendTest() {
  const body = testBody();
  body.text = T('notify-hub 测试消息 · {target} · {time}', { target: body.channel || 'webhook', time: new Date().toLocaleString(NH_LOCALE()) });
  if (body.send_mode === 'bot' && !body.channel) return toast(T('请先填写频道'), 'err');
  if (body.send_mode === 'webhook' && !body.webhook_url) return toast(T('请先填写 Webhook URL'), 'err');
  const btn = qs('#pf-send-test');
  btn.disabled = true;
  toast(T('正在试发…'), 'warn');
  try {
    const r = await papi('/send-test', { method: 'POST', body });
    if (r.ok) toast(r.message_id ? T('已送达（ts={id}）', { id: r.message_id }) : T('已送达'));
    else toast(T('试发失败：{msg}', { msg: r.error }), 'err');
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

// 选择器两种模式：默认只列频道/私聊；点「找人」才额外请求成员（需要 users:read）。
// 成员是可选能力，不该在每次打开弹窗时都去拉一遍。
async function openChatPicker(withMembers) {
  if (withMembers === undefined) withMembers = state.pickerMembers;
  state.pickerMembers = !!withMembers;
  const list = qs('#plg-chats');
  list.innerHTML = `<div class="hint">${esc(T('正在读取…'))}</div>`;
  openModal('md-chats');
  try {
    const body = credBody();
    if (withMembers) body.with_members = true;
    const r = await papi('/channels', { method: 'POST', body });
    // 服务端已按 ID 去重，这里再兜一层：Slack 分页/共享频道场景会重复返回同一会话。
    const seen = new Set();
    const convs = (r.channels || []).filter((c) => (seen.has(c.id) ? false : seen.add(c.id)));
    const members = r.members || [];

    const parts = [];
    (r.notes || []).forEach((n) => parts.push(`<div class="notice notice--warn" style="margin:0 0 8px"><div>${esc(n)}</div></div>`));
    if (r.truncated) parts.push(`<div class="notice notice--warn" style="margin:0 0 8px"><div>${esc(T('频道数量较多，只列出了前面的部分；其余请手填频道 ID。'))}</div></div>`);
    if (!convs.length) {
      parts.push(`<div class="notice notice--plain" style="margin:0 0 8px"><div>${T('没有可列出的频道（可能缺 channels:read）。可以点下面「找人」选自己或同事，也可以直接手填 ID。')}</div></div>`);
    }
    parts.push(convs.map((c) => `<button type="button" class="plg-chat" data-chat="${esc(c.id)}" data-label="${esc(c.name)}">
      <span class="plg-chat-t">${esc(c.name)}</span>
      <span class="mono">${esc(c.id)}</span>
      <span class="tag${c.kind === '私聊' ? ' tag--accent' : ''}">${esc(T(c.kind))}</span>
      <span class="tag${c.is_member ? ' tag--accent' : ''}">${esc(c.is_member ? T('已加入') : T('未加入'))}</span>
    </button>`).join(''));

    if (members.length) {
      parts.push(`<div class="plg-chat-sec">${esc(T('成员 · 点一下填入用户 ID（含你自己）'))}</div>`);
      parts.push(`<input class="input" id="plg-chat-filter" placeholder="${esc(T('搜索名字或用户 ID…'))}" autocomplete="off" style="margin:0 0 6px">`);
      parts.push('<div id="plg-chat-mem">' + members.map((m) => `<button type="button" class="plg-chat" data-chat="${esc(m.id)}" data-label="${esc(m.name)}">
      <span class="plg-chat-t">${esc(m.name)}</span>
      <span class="mono">${esc(m.id)}</span>
      <span class="tag tag--accent">${esc(T('私聊'))}</span>
    </button>`).join('') + '</div>');
    } else if (!withMembers) {
      // 默认不显示成员，只留一个入口；点它才会去请求 users.list。
      parts.push(`<button type="button" class="btn btn-line btn-sm plg-find" id="plg-chat-find">${esc(T('找人（可直接选自己）'))}</button>`);
    }
    if (r.member_note) {
      parts.push(`<div class="notice notice--plain" style="margin:8px 0 0"><div>${esc(r.member_note)}</div></div>`);
    }

    if (!convs.length && !members.length && withMembers) {
      list.innerHTML = `<div class="notice notice--plain"><div>${T('没读到频道或成员：请确认应用已添加 channels:read / users:read 并重新安装，或直接在输入框手填 ID。')}</div></div>`;
      return;
    }
    list.innerHTML = parts.join('');

    qsa('.plg-chat').forEach((b) => b.addEventListener('click', () => {
      qs('#pf-channel').value = b.dataset.chat;
      qs('#pf-channel').classList.add('flash');
      setTimeout(() => qs('#pf-channel').classList.remove('flash'), 1200);
      closeModals();
      toast(T('已填入 {name}，记得保存通道', { name: b.dataset.label || b.dataset.chat }));
    }));
    const find = qs('#plg-chat-find');
    if (find) find.addEventListener('click', () => openChatPicker(true));
    const filter = qs('#plg-chat-filter');
    if (filter) {
      filter.addEventListener('input', () => {
        const q = filter.value.trim().toLowerCase();
        qsa('#plg-chat-mem .plg-chat').forEach((b) => {
          const label = (b.dataset.label || '').toLowerCase();
          const id = (b.dataset.chat || '').toLowerCase();
          b.style.display = !q || label.includes(q) || id.includes(q) ? '' : 'none';
        });
      });
    }
  } catch (e) {
    list.innerHTML = `<div class="notice notice--err"><div>${esc(e.message)}</div></div>`;
  }
}

/* 调用示例：跟随通道名称实时更新，内容与文档里的 curl 保持一致 */
function updateCurl() {
  const el = qs('#pf-curl');
  if (!el) return;
  const name = qs('#pf-name').value.trim() || 'slack-main';
  el.innerHTML = `<span class="k">curl</span> -X POST ${esc(location.origin)}/api/v1/notify \
  -H <span class="s">"Authorization: Bearer $NH_TOKEN"</span> \
  -H <span class="s">"Content-Type: application/json"</span> \
  -d <span class="s">'{"target":"<b class="t">${esc(name)}</b>","title":"${esc(T('连通性测试'))}","content":"${esc(T('来自 notify-hub 的测试消息 · {target}', { target: T('通道「{name}」', { name }) }))}"}'</span>`;
}

async function copyCurl() {
  const el = qs('#pf-curl');
  if (!el) return;
  const ok = await NH.copy(el.innerText);
  toast(ok ? T('已复制') : T('复制失败，请手动选择'), ok ? 'ok' : 'err');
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

function confirmDialog(title, desc, onOk, okLabel = T('确认')) {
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
qs('#plg-refresh').addEventListener('click', async () => { await loadAll(); toast(T('已刷新')); });
qs('#pf-name').addEventListener('input', updateCurl);
qs('#pf-mode').addEventListener('change', applyMode);
qs('#pf-curl-copy').addEventListener('click', copyCurl);
qs('#pf-save').addEventListener('click', () => save(false));
qs('#pf-test').addEventListener('click', () => save(true));
qs('#pf-send-test').addEventListener('click', sendTest);
qs('#pf-bot-check').addEventListener('click', checkBot);
qs('#pf-channel-fetch').addEventListener('click', () => openChatPicker(false));
qs('#pf-token-eye').addEventListener('click', () => setTokenVisible(qs('#pf-token').type === 'password'));
qs('#md-chats-reload').addEventListener('click', () => openChatPicker());

document.addEventListener('DOMContentLoaded', boot);
