/* QQ 机器人 · 插件管理页（原生 JS，无构建步骤）
   页面自带业务交互：通道列表、表单、扫码创建、openid 获取。
   只通过主程序的公共 API 与 /admin/api/providers/qq/* 工作；
   请求/CSRF/toast/浮层/只读态/嵌入适配来自 /assets/plugin.js。 */
'use strict';

const { api, papi, toast, esc, icon, qs, qsa, relTime, health } = NH;

const state = {
  me: null,
  meta: null,
  channels: [],
  groups: [],
  editing: null,
};

function targetLabel(tt) {
  return tt === 'c2c' ? '单聊' : '群聊';
}

function targetTypeHint(tt) {
  return tt === 'c2c'
    ? '选择类型后点「获取 openid」，在手机 QQ 里私聊机器人发一句话即可自动填入。'
    : '选择类型后点「获取 openid」，在群里 @机器人 发一句话即可自动填入。';
}

/* ---------------- 启动 ---------------- */

async function boot() {
  NH.embed.hideBack();
  try {
    state.me = await api('/me');
  } catch (_) {
    return; // api() 已跳转登录页
  }
  try {
    const list = await api('/providers');
    state.meta = (list.providers || []).find((p) => p.name === NH.provider) || null;
  } catch (_) { /* 元数据只是展示用 */ }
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
    const [ch, gr] = await Promise.all([api('/channels'), api('/groups')]);
    state.channels = (ch.channels || []).filter((c) => !state.meta || !state.meta.channel_type || c.type === state.meta.channel_type);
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
      <p>还没有 QQ 通道</p>
      <button class="btn btn-primary btn-sm" id="plg-empty-add">${icon('i-plus')}新增第一个通道</button>
    </div></td></tr>`;
    qs('#plg-empty-add').addEventListener('click', () => openForm(null));
    return;
  }
  qs('#plg-rows').innerHTML = rows.map((c) => {
    const cfg = c.config || {};
    const tt = cfg.target_type === 'c2c' ? 'c2c' : 'group';
    return `<tr data-row="${esc(c.id)}">
      <td><div class="name"><b>${esc(c.name)}</b>
        <div class="mono" style="font-size:10.5px;color:var(--ink-4)">${
          c.is_fallback ? '兜底通道' : c.groups && c.groups.length ? '属于 ' + c.groups.map((g) => esc(g.name)).join('、') : '未加入分组'
        }</div></div></td>
      <td class="muted">${targetLabel(tt)}</td>
      <td class="mono" style="font-size:11px;color:var(--ink-3)"><span class="trunc" title="${esc(cfg.target_id || '')}">${esc(cfg.target_id || '—')}</span></td>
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

function setSecretVisible(on) {
  const input = qs('#pf-secret');
  const eye = qs('#pf-secret-eye');
  if (!input || !eye) return;
  input.type = on ? 'text' : 'password';
  const title = on ? '隐藏 AppSecret' : '显示 AppSecret';
  eye.innerHTML = icon(on ? 'i-eye-off' : 'i-eye');
  eye.title = title;
  eye.setAttribute('aria-label', title);
  eye.setAttribute('aria-pressed', on ? 'true' : 'false');
}

function currentTargetType() {
  const on = qs('#pf-target-type button.on');
  return on ? on.dataset.tt : 'group';
}

function syncTargetType(tt) {
  qsa('#pf-target-type button').forEach((b) => b.classList.toggle('on', b.dataset.tt === tt));
  qs('#pf-target-label').textContent = tt === 'c2c' ? '用户 openid' : '群 openid';
  qs('#pf-target-id').placeholder = tt === 'c2c' ? 'user_openid' : 'group_openid';
  const h = qs('#pf-target-hint');
  if (h) h.textContent = targetTypeHint(tt);
}

function openForm(id, readonly) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  if (id && !c) { toast('通道不存在', 'err'); return; }
  state.editing = c || null;
  qs('#dw-channel-t').textContent = readonly && c ? `通道详情 · ${c.name}` : (c ? `编辑通道 · ${c.name}` : '新增 QQ 通道');
  qs('#pf-name').value = c ? c.name : '';
  qs('#pf-appid').value = c && c.config ? c.config.app_id || '' : '';
  qs('#pf-secret').value = '';
  qs('#pf-secret').placeholder = c && c.has_secret && c.has_secret.app_secret ? '已设置，留空表示不修改' : '';
  setSecretVisible(false);
  qs('#pf-target-id').value = c && c.config ? c.config.target_id || '' : '';
  syncTargetType(c && c.config && c.config.target_type === 'c2c' ? 'c2c' : 'group');
  clearTargetGuide();
  qs('#pf-timeout').value = c && c.timeout_ms ? c.timeout_ms / 1000 : 5;
  qs('#pf-rate').value = c ? c.rate_per_min : 16;
  qs('#pf-rate-hint').textContent = `平台上限 ${c ? c.rate_limit || 20 : 20} 条/分，只能调低。`;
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
      app_id: qs('#pf-appid').value.trim(),
      app_secret: qs('#pf-secret').value,
      target_type: currentTargetType(),
      target_id: qs('#pf-target-id').value.trim(),
    },
  };
  if (!body.config.app_secret) delete body.config.app_secret;
  return body;
}

async function save(testAfter) {
  const body = payload();
  if (!body.type) return toast('插件元数据未就绪，请刷新页面', 'err');
  if (!body.name) return toast('请填写通道名称', 'err');
  if (!body.config.app_id) return toast('请填写 AppID', 'err');
  if (!body.config.target_id) return toast('请填写 openid', 'err');
  if (!state.editing && !body.config.app_secret) return toast('请填写 AppSecret', 'err');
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

// 保存前试发：不落库，用当前表单里的凭据与目标直接投递一条。
async function sendTest() {
  const appID = qs('#pf-appid').value.trim();
  const secret = qs('#pf-secret').value;
  const targetID = qs('#pf-target-id').value.trim();
  if (!appID && !state.editing) return toast('请填写 AppID', 'err');
  if (!secret && !state.editing) return toast('请填写 AppSecret', 'err');
  if (!targetID) return toast('请填写 openid', 'err');
  const body = {
    app_id: appID,
    app_secret: secret,
    channel_id: state.editing ? state.editing.id : '',
    target_type: currentTargetType(),
    target_id: targetID,
    text: `notify-hub 测试消息 · ${targetID} · ${new Date().toLocaleString('zh-CN')}`,
  };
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

/* ---------------- 扫码创建机器人 / 获取 openid ---------------- */

// pendingId：扫码完成时后端顺手建的那条连接（用于让机器人上线）。
// 用户选完类型点「获取」时优先复用它，避免撞上 discover_busy。
const aux = {
  discoverId: '', discoverTimer: null, qrTask: '', qrTimer: null, qrFails: 0,
  qrTT: 'group', pendingId: '', pendingTT: '', pendingApp: '', afterBind: false,
};

function clearTimers() {
  if (aux.discoverTimer) { clearInterval(aux.discoverTimer); aux.discoverTimer = null; }
  if (aux.qrTimer) { clearInterval(aux.qrTimer); aux.qrTimer = null; }
}

function dismissAux(cancelRemote) {
  clearTimers();
  if (cancelRemote) {
    if (aux.discoverId) papi(`/discover/${aux.discoverId}/cancel`, { method: 'POST' }).catch(() => {});
    if (aux.pendingId) papi(`/discover/${aux.pendingId}/cancel`, { method: 'POST' }).catch(() => {});
    if (aux.qrTask) papi('/qr/cancel', { method: 'POST', body: { task_id: aux.qrTask } }).catch(() => {});
  }
  aux.discoverId = ''; aux.pendingId = ''; aux.pendingTT = ''; aux.pendingApp = '';
  aux.qrTask = ''; aux.qrFails = 0; aux.afterBind = false;
  closeModals();
}

// 扫码创建成功：把注意力引到「目标类型 → 获取 openid」这一段。
function guideToTargetFetch() {
  const box = qs('#pf-get-guide');
  if (box) box.style.display = '';
  ['#pf-target-type', '#pf-target-fetch'].forEach((sel) => {
    const el = qs(sel);
    if (!el) return;
    el.classList.remove('guide-pulse');
    void el.offsetWidth; // 强制重排，保证动效可重复触发
    el.classList.add('guide-pulse');
  });
  const seg = qs('#pf-target-type');
  if (seg && seg.scrollIntoView) seg.scrollIntoView({ block: 'center', behavior: 'smooth' });
  syncTargetType(currentTargetType());
}

function clearTargetGuide() {
  const box = qs('#pf-get-guide');
  if (box) box.style.display = 'none';
  ['#pf-target-type', '#pf-target-fetch'].forEach((sel) => {
    const el = qs(sel);
    if (el) el.classList.remove('guide-pulse');
  });
}

// 取回扫码时遗留的连接：类型与 AppID 都一致、且仍在运行才复用。
async function takePendingDiscover(tt, appId) {
  const id = aux.pendingId, prevTT = aux.pendingTT, prevApp = aux.pendingApp;
  aux.pendingId = ''; aux.pendingTT = ''; aux.pendingApp = '';
  if (!id) return '';
  if (prevTT !== tt || (prevApp && appId && prevApp !== appId)) {
    try { await papi(`/discover/${id}/cancel`, { method: 'POST' }); } catch (_) { /* ignore */ }
    return '';
  }
  try {
    const r = await papi(`/discover/${id}`);
    if (r.status === 'running') return id;
  } catch (_) { /* 已结束或已过期，走新建 */ }
  return '';
}

function showDiscoverStep(tt, afterBind) {
  const isGroup = tt === 'group';
  const prefix = afterBind ? '机器人已创建，AppID / AppSecret 已回填。' : '';
  qs('#qq-disc-t').textContent = isGroup ? '下一步：在群里 @机器人 发一句话' : '下一步：私聊机器人发一句话';
  qs('#qq-disc-sub').textContent = isGroup
    ? `${prefix}请先把机器人拉进群，然后在群里 @机器人 发一句话。`
    : `${prefix}请在手机 QQ 里打开与机器人的对话，随便发一句话。`;
  qs('#qq-disc-status').textContent = '正在让机器人上线…';
  qs('#qq-disc-hint').textContent = afterBind
    ? '聊天机器人需要有一条网关连接才算「在线」，手机端从「连接中」变成「已连接服务」后会自动跳到对话。'
    : '拿到 openid 后会自动填入表单，临时连接随即关闭；120 秒内没有消息会自动结束。';
  qs('#qq-disc-retry').style.display = 'none';
  qs('#qq-disc-cancel').textContent = '取消';
  openModal('qq-discover');
}

async function startDiscover() {
  const appId = qs('#pf-appid').value.trim();
  const secret = qs('#pf-secret').value;
  const editing = state.editing;
  if (!appId) return toast('请先填写 AppID', 'err');
  if (!secret && !editing) return toast('请先填写 AppSecret', 'err');

  const tt = currentTargetType();
  const afterBind = aux.afterBind;
  aux.afterBind = false;
  clearTimers();
  aux.discoverId = '';
  showDiscoverStep(tt, afterBind);
  qs('#qq-disc-status').textContent = '正在连接 QQ 网关…';

  const adopted = await takePendingDiscover(tt, appId);
  if (adopted) {
    aux.discoverId = adopted;
    qs('#qq-disc-status').textContent = tt === 'group'
      ? '连接已就绪，等待群消息…（需要 @机器人，普通聊天不会上报）'
      : '连接已就绪，等待私聊消息…';
    aux.discoverTimer = setInterval(pollDiscover, 1500);
    return;
  }

  const body = { app_id: appId, app_secret: secret, target_type: tt };
  if (editing) body.channel_id = editing.id; // 编辑态可让后端从已存配置取 AppSecret
  try {
    const r = await papi('/discover/start', { method: 'POST', body });
    aux.discoverId = r.id;
    qs('#qq-disc-status').textContent = tt === 'group'
      ? '已连接，等待群消息…（需要 @机器人，普通聊天不会上报）'
      : '已连接，等待私聊消息…';
    aux.discoverTimer = setInterval(pollDiscover, 1500);
  } catch (e) {
    qs('#qq-disc-t').textContent = '获取失败';
    qs('#qq-disc-status').textContent = e.message;
  }
}

async function pollDiscover() {
  if (!aux.discoverId) return;
  let r;
  try {
    r = await papi(`/discover/${aux.discoverId}`);
  } catch (e) {
    clearTimers();
    aux.discoverId = '';
    qs('#qq-disc-t').textContent = '获取失败';
    qs('#qq-disc-status').textContent = e.message;
    return;
  }
  if (r.status === 'found') {
    clearTimers();
    aux.discoverId = '';
    const openid = r.openid || '';
    closeModals();
    clearTargetGuide();
    if (openid) {
      qs('#pf-target-id').value = openid;
      qs('#pf-target-id').classList.add('flash');
      setTimeout(() => qs('#pf-target-id').classList.remove('flash'), 1200);
      toast('已获取 openid，记得保存通道');
    } else {
      toast('未拿到 openid，请重新获取', 'err');
    }
    return;
  }
  if (r.status === 'timeout') {
    clearTimers();
    aux.discoverId = '';
    qs('#qq-disc-t').textContent = '等待超时';
    qs('#qq-disc-status').textContent = '120 秒内没有收到消息，临时连接已关闭。';
    qs('#qq-disc-hint').textContent = '若刚完成扫码，AppID / AppSecret 已回填，可以先保存通道，之后再点「获取 openid」补 openid。';
    qs('#qq-disc-retry').style.display = '';
    qs('#qq-disc-cancel').textContent = '关闭';
    return;
  }
  if (r.status === 'canceled') {
    clearTimers();
    aux.discoverId = '';
    qs('#qq-disc-t').textContent = '已取消';
    qs('#qq-disc-status').textContent = '临时连接已关闭。';
    return;
  }
  if (r.status === 'error') {
    clearTimers();
    aux.discoverId = '';
    qs('#qq-disc-t').textContent = '获取失败';
    qs('#qq-disc-status').textContent = r.message || '请检查 AppID / AppSecret 与事件订阅权限';
    qs('#qq-disc-hint').textContent = '若提示无法访问网关，通常是服务器出网或 QQ 开放平台 IP 白名单的问题；凭据本身已回填，不影响保存通道。';
    qs('#qq-disc-retry').style.display = '';
    qs('#qq-disc-cancel').textContent = '关闭';
    return;
  }
  qs('#qq-disc-status').textContent = '已连接，等待消息…';
}

async function startQR() {
  clearTimers();
  aux.qrTask = '';
  aux.qrFails = 0;
  aux.qrTT = currentTargetType(); // 弹窗是模态的，锁定打开时的类型
  qs('#qq-qr-retry').style.display = 'none';
  qs('#qq-qr-img').removeAttribute('src');
  qs('#qq-qr-state').textContent = '正在生成二维码…';
  openModal('qq-qr');
  try {
    const r = await papi('/qr/start', { method: 'POST' });
    aux.qrTask = r.task_id;
    qs('#qq-qr-img').src = r.qr_png;
    qs('#qq-qr-state').textContent = '请用手机 QQ 扫码并确认授权';
    const iv = Math.max(2, Number(r.interval) || 2) * 1000;
    aux.qrTimer = setInterval(pollQR, iv);
  } catch (e) {
    qs('#qq-qr-state').textContent = e.message;
    qs('#qq-qr-retry').style.display = '';
  }
}

async function pollQR() {
  if (!aux.qrTask) return;
  let r;
  try {
    const tt = encodeURIComponent(aux.qrTT || 'group');
    r = await papi(`/qr/poll?task_id=${encodeURIComponent(aux.qrTask)}&target_type=${tt}`);
    aux.qrFails = 0;
  } catch (e) {
    aux.qrFails += 1;
    qs('#qq-qr-state').textContent = e.message;
    if (aux.qrFails >= 3) {
      clearTimers();
      aux.qrTask = '';
      qs('#qq-qr-retry').style.display = '';
    }
    return;
  }
  if (r.status === 'completed') {
    clearTimers();
    aux.qrTask = '';
    if (r.app_id) qs('#pf-appid').value = r.app_id;
    if (r.app_secret) {
      qs('#pf-secret').value = r.app_secret;
      qs('#pf-secret').placeholder = '已回填，可留空表示不修改';
    }
    // 后端已用新凭据建好一条连接：它让机器人「上线」（手机端才结束“连接中”）。
    aux.pendingId = r.discover_id || '';
    aux.pendingTT = aux.qrTT || 'group';
    aux.pendingApp = (r.app_id || qs('#pf-appid').value).trim();
    aux.afterBind = true;
    closeModals();
    guideToTargetFetch();
    toast('机器人已创建，AppID / AppSecret 已回填。请选择群聊或单聊，再点「获取 openid」');
    return;
  }
  if (r.status === 'expired') {
    clearTimers();
    aux.qrTask = '';
    qs('#qq-qr-state').textContent = '二维码已过期';
    qs('#qq-qr-retry').style.display = '';
    return;
  }
  qs('#qq-qr-state').textContent = '等待手机端确认…';
}

/* 调用示例：跟随通道名称实时更新，内容与文档里的 curl 保持一致 */
function updateCurl() {
  const el = qs('#pf-curl');
  if (!el) return;
  const name = qs('#pf-name').value.trim() || 'qq-main';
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
  closeDrawers(); // 打开抽屉前先收尾上一个抽屉（含未结束的扫码/发现任务）
  NH.overlay.open(id);
}
function closeDrawers() {
  dismissAux(true);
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

// 用户主动关闭（遮罩/取消/关闭按钮/Esc）都要取消后台的临时连接
NH.overlay.wire({ onClose: () => dismissAux(true) });

qs('#plg-add').addEventListener('click', () => openForm(null));
qs('#plg-refresh').addEventListener('click', async () => { await loadAll(); toast('已刷新'); });
qs('#pf-qr-create').addEventListener('click', startQR);
qs('#pf-name').addEventListener('input', updateCurl);
qs('#pf-curl-copy').addEventListener('click', copyCurl);
qs('#pf-save').addEventListener('click', () => save(false));
qs('#pf-test').addEventListener('click', () => save(true));
qs('#pf-send-test').addEventListener('click', sendTest);
qs('#pf-secret-eye').addEventListener('click', () => setSecretVisible(qs('#pf-secret').type === 'password'));
qs('#pf-target-fetch').addEventListener('click', startDiscover);
qs('#pf-target-type').addEventListener('click', (e) => {
  const b = e.target.closest('[data-tt]');
  if (!b) return;
  syncTargetType(b.dataset.tt);
  qs('#pf-target-type').classList.remove('guide-pulse');
});
qs('#qq-disc-cancel').addEventListener('click', () => {
  const wasRunning = !!aux.discoverId;
  dismissAux(true);
  if (wasRunning) toast('已取消');
});
qs('#qq-disc-retry').addEventListener('click', startDiscover);
qs('#qq-qr-close').addEventListener('click', () => dismissAux(true));
qs('#qq-qr-retry').addEventListener('click', startQR);

document.addEventListener('DOMContentLoaded', boot);
