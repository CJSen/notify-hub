/* Discord 插件管理页（原生 JS，无构建步骤）
   只通过主程序公共 API 与 /admin/api/providers/discord/* 工作。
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

function renderList() {
  const rows = state.channels;
  qs('#plg-count').textContent = T('{n} 个通道 · {m} 个启用', { n: rows.length, m: rows.filter((c) => c.enabled).length });
  if (!rows.length) {
    qs('#plg-rows').innerHTML = `<tr><td colspan="6"><div class="plg-empty">
      <p>${esc(T('还没有 Discord 通道'))}</p>
      <button class="btn btn-primary btn-sm" id="plg-empty-add">${icon('i-plus')}${esc(T('新增第一个通道'))}</button>
    </div></td></tr>`;
    qs('#plg-empty-add').addEventListener('click', () => openForm(null));
    return;
  }
  qs('#plg-rows').innerHTML = rows.map((c) => {
    const cfg = c.config || {};
    // disable_mentions 默认 true → 界面上「@提及」显示关闭
    const mentionsOff = cfg.disable_mentions !== 'false';
    return `<tr data-row="${esc(c.id)}">
      <td><div class="name"><b>${esc(c.name)}</b>
        <div class="mono" style="font-size:10.5px;color:var(--ink-4)">${
          c.is_fallback ? esc(T('兜底通道')) : c.groups && c.groups.length ? esc(T('属于 {names}', { names: c.groups.map((g) => g.name).join('、') })) : esc(T('未加入分组'))
        }</div></div></td>
      <td class="mono" style="font-size:11px;color:var(--ink-3)"><span class="trunc" title="${esc(cfg.channel_id || '')}">${esc(cfg.channel_id || '—')}</span></td>
      <td class="muted">${esc(mentionsOff ? T('静音') : T('保留'))}</td>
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

function openForm(id, readonly) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  if (id && !c) { toast(T('通道不存在'), 'err'); return; }
  state.editing = c || null;
  qs('#dw-channel-t').textContent = readonly && c ? T('通道详情 · {name}', { name: c.name })
    : (c ? T('编辑通道 · {name}', { name: c.name }) : T('新增 Discord 通道'));
  qs('#pf-name').value = c ? c.name : '';
  qs('#pf-token').value = '';
  qs('#pf-token').placeholder = c && c.has_secret && c.has_secret.bot_token ? T('已设置，留空表示不修改') : 'MTIzNDU2Nzg5.GAbCdE.xxxx';
  setTokenVisible(false);
  qs('#pf-bot-state').textContent = '';
  const cfg = (c && c.config) || {};
  qs('#pf-chat-id').value = cfg.channel_id || '';
  qs('#pf-mentions').checked = cfg.disable_mentions === 'false';
  qs('#pf-timeout').value = c && c.timeout_ms ? c.timeout_ms / 1000 : 0;
  qs('#pf-rate').value = c ? c.rate_per_min : 45;
  qs('#pf-rate-hint').textContent = T('Discord 约 {n} 条/分/频道，只能调低。', { n: (c && c.rate_limit) || 60 });
  qs('#pf-enabled').checked = c ? c.enabled : true;
  NH.groups.mount('#pf-groups', state.groups, c);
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
  const body = {
    name: qs('#pf-name').value.trim(),
    type: (state.meta && state.meta.channel_type) || '',
    enabled: qs('#pf-enabled').checked,
    timeout_ms: timeout,
    rate_per_min: rate,
    groups: groupIDs,
    config: {
      bot_token: qs('#pf-token').value,
      channel_id: qs('#pf-chat-id').value.trim(),
      disable_mentions: qs('#pf-mentions').checked ? 'false' : 'true',
    },
  };
  if (!body.config.bot_token) delete body.config.bot_token;
  return body;
}

async function save(testAfter) {
  const body = payload();
  if (!body.type) return toast(T('插件元数据未就绪，请刷新页面'), 'err');
  if (!body.name) return toast(T('请填写通道名称'), 'err');
  if (!state.editing && !body.config.bot_token) return toast(T('请填写 Bot Token'), 'err');
  if (!body.config.channel_id) return toast(T('请填写 channel_id'), 'err');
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
    const who = r.name ? `${r.name} (@${r.username})` : `@${r.username}`;
    out.textContent = T('已连接 {who} · 在 {n} 个服务器', { who, n: r.guild_count });
    toast(T('Bot Token 有效'));
  } catch (e) {
    out.textContent = e.message;
    toast(e.message, 'err');
  }
  btn.disabled = false;
}

async function sendTest() {
  const body = credBody();
  body.channel_id = qs('#pf-chat-id').value.trim();
  body.disable_mentions = !qs('#pf-mentions').checked;
  if (state.editing) body.config_channel_id = state.editing.id;
  body.text = T('notify-hub 测试消息 · {target} · {time}', { target: body.channel_id || '', time: new Date().toLocaleString(NH_LOCALE()) });
  if (!body.channel_id) return toast(T('请先填写 channel_id'), 'err');
  const btn = qs('#pf-send-test');
  btn.disabled = true;
  toast(T('正在试发…'), 'warn');
  try {
    const r = await papi('/send-test', { method: 'POST', body });
    if (r.ok) toast(T('已送达（message_id={id}）', { id: r.message_id || '—' }));
    else toast(T('试发失败：{msg}', { msg: r.error }), 'err');
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

async function openChatPicker() {
  const list = qs('#plg-chats');
  list.innerHTML = `<div class="hint">${esc(T('正在读取…'))}</div>`;
  openModal('md-chats');
  try {
    const body = { bot_token: qs('#pf-token').value.trim() };
    if (!body.bot_token && state.editing) body.channel_id = state.editing.id;
    const r = await papi('/channels', { method: 'POST', body });
    const chats = r.channels || [];
    if (!chats.length) {
      list.innerHTML = `<div class="notice notice--plain"><div>${esc(T('机器人还没加入任何服务器，或还读不到频道。请先用 OAuth2 邀请链接把机器人拉进服务器，再点「刷新列表」；也可以手填 channel_id。'))}</div></div>`;
      return;
    }
    // 按服务器分组渲染：私聊归到「私聊」，其余按 guild 名排序。
    const groups = new Map();
    chats.forEach((c) => {
      const k = c.guild || T('未分组');
      if (!groups.has(k)) groups.set(k, []);
      groups.get(k).push(c);
    });
    const warn = (r.warnings || []).map((w) => `<div class="notice notice--warn" style="margin:0 0 8px"><div>${esc(w)}</div></div>`).join('');
    list.innerHTML = warn + Array.from(groups.entries()).map(([guild, items]) => `
      <div class="plg-chat-group">
        <div class="plg-chat-gt">${esc(guild)} <span class="tag">${items.length}</span></div>
        ${items.map((c) => `<button type="button" class="plg-chat" data-chat="${esc(c.id)}">
          <span class="plg-chat-t">${esc(c.name || c.id)}</span>
          <span class="mono">${esc(c.id)}</span>
          <span class="tag${c.kind === 'dm' ? ' tag--accent' : ''}">${esc(c.kind === 'dm' ? T('私聊') : T('频道'))}</span>
        </button>`).join('')}
      </div>`).join('');
    qsa('.plg-chat').forEach((b) => b.addEventListener('click', () => {
      qs('#pf-chat-id').value = b.dataset.chat;
      qs('#pf-chat-id').classList.add('flash');
      setTimeout(() => qs('#pf-chat-id').classList.remove('flash'), 1200);
      closeModals();
      toast(T('已填入 channel_id，记得保存通道'));
    }));
  } catch (e) {
    list.innerHTML = `<div class="notice notice--err"><div>${esc(e.message)}</div></div>`;
  }
}

/* 调用示例：跟随通道名称实时更新，内容与文档里的 curl 保持一致 */
function updateCurl() {
  const el = qs('#pf-curl');
  if (!el) return;
  const name = qs('#pf-name').value.trim() || 'dc-main';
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
qs('#pf-curl-copy').addEventListener('click', copyCurl);
qs('#pf-save').addEventListener('click', () => save(false));
qs('#pf-test').addEventListener('click', () => save(true));
qs('#pf-send-test').addEventListener('click', sendTest);
qs('#pf-bot-check').addEventListener('click', checkBot);
qs('#pf-chat-fetch').addEventListener('click', openChatPicker);
qs('#pf-token-eye').addEventListener('click', () => setTokenVisible(qs('#pf-token').type === 'password'));
qs('#md-chats-reload').addEventListener('click', openChatPicker);

document.addEventListener('DOMContentLoaded', boot);
