/* 飞书 Bot（企业自建应用机器人）插件页（原生 JS，无构建步骤）。
 *
 * 页面自己负责：列表怎么渲染、表单有哪些字段、保存前做什么校验。
 * 公共能力（CSRF、请求、toast、浮层、只读态、嵌入适配）全部来自 /assets/plugin.js。
 *
 * 三条链路，前两条共用一个弹窗：
 *   1) 扫码创建应用 → 一次拿到 app_id / app_secret / open_id
 *   2) 选择群       → 列出机器人所在的全部群，挑一个（群聊）
 *   3) 选择接收人   → 列出应用通讯录范围里的人，挑一个（单聊）
 */
'use strict';

const { api, papi, toast, esc, icon, qs, qsa, health, relTime } = NH;
// 文案统一走词表：中文原文即 key，英文缺省回退中文。
const T = NH.t;

const state = { meta: null, channels: [], groups: [], editing: null };
// 选目标弹窗的临时态。mode 有三种：register（扫码建应用）/ group（选群）/ p2p（选人）。
// id 是后端建应用会话 id（只有 register 有）；busy 挡住重复点击；tick 是秒数计时器；
// items/prev 是候选列表与上一轮快照（用来标「刚加入」）；chatTimer 是空列表时的自动刷新。
const aux = {
  mode: '', id: '', timer: null, tick: null, fails: 0, busy: false,
  base: '', startedAt: 0,
  items: [], prev: null, chatTimer: null, chatTries: 0, empty: false,
};

const TARGET_HINTS = {
  p2p: '单聊：消息落到你和机器人的私聊，不用建群，也不用别人配合。',
  group: '群聊：消息发到指定群，可从机器人所在的群里直接挑一个。',
};

/* ---------------- 启动 ---------------- */

async function boot() {
  NH.embed.hideBack();
  NH.overlay.wire({ onClose: dismissAux });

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

// 通道类型来自插件元数据，页面里不再硬编码。
function channelType() {
  return (state.meta && state.meta.channel_type) || '';
}

async function loadAll() {
  try {
    // 分组是主控侧的数据，和通道一起取：表单里的多选胶囊要用它。
    const [ch, gr] = await Promise.all([api('/channels'), api('/groups')]);
    const want = channelType();
    state.channels = (ch.channels || []).filter((c) => c.type === want);
    state.groups = gr.groups || [];
    renderList();
  } catch (e) { toast(e.message, 'err'); }
}

/* ---------------- 列表 ---------------- */

// 目标值前 9 位足以区分会话，完整值放在 title 里供悬停查看。
function targetCell(cfg) {
  const c = cfg || {};
  const id = c.target_id || c.chat_id || c.email || '';
  if (!id) return '<span class="hint">—</span>';
  const group = c.target_type === 'group' || (!c.target_type && !!c.chat_id);
  if (group) {
    return `<span class="mono" style="font-size:11px" title="${esc(id)}">${esc(T('群'))} · ${esc(id.slice(0, 9))}…</span>`;
  }
  return `<span class="mono" style="font-size:11px" title="${esc(id)}">${esc(T('单聊'))} · ${esc(id)}</span>`;
}

function renderList() {
  const rows = state.channels;
  qs('#plg-count').textContent = T('{n} 个通道 · {m} 个启用', { n: rows.length, m: rows.filter((c) => c.enabled).length });
  if (!rows.length) {
    qs('#plg-rows').innerHTML = `<tr><td colspan="6"><div class="plg-empty">
      <p>${esc(T('还没有飞书通道'))}</p>
      <button class="btn btn-primary btn-sm" id="plg-empty-add">${icon('i-plus')}${esc(T('新增第一个通道'))}</button>
    </div></td></tr>`;
    qs('#plg-empty-add').addEventListener('click', () => openForm(null));
    return;
  }
  qs('#plg-rows').innerHTML = rows.map((c) => `<tr data-row="${esc(c.id)}">
    <td><div class="name"><b>${esc(c.name)}</b>
      <div class="mono" style="font-size:10.5px;color:var(--ink-4)">${
        c.is_fallback ? esc(T('兜底通道')) : c.groups && c.groups.length ? esc(T('属于 {names}', { names: c.groups.map((g) => g.name).join('、') })) : esc(T('未加入分组'))
      }</div></div></td>
    <td>${targetCell(c.config)}</td>
    <td><span class="mono" style="font-size:11px">${esc((c.config || {}).app_id || '—')}</span></td>
    <td>${health(c)}<div class="hint" style="margin-top:2px">${esc(T('最近成功'))} ${esc(relTime(c.last_ok_at))}</div></td>
    <td><label class="sw"><input type="checkbox" data-toggle="${esc(c.id)}" ${c.enabled ? 'checked' : ''}><span class="sw-track"></span></label></td>
    <td class="r"><div class="row-act">
      <button class="icon-btn" title="${esc(T('测试发送'))}" data-test="${esc(c.id)}">${icon('i-send')}</button>
      <button class="icon-btn" title="${esc(T('编辑'))}" data-edit="${esc(c.id)}">${icon('i-edit')}</button>
      <button class="icon-btn" title="${esc(T('删除'))}" data-del="${esc(c.id)}">${icon('i-trash')}</button>
    </div></td>
  </tr>`).join('');

  qsa('[data-test]').forEach((b) => b.addEventListener('click', async () => {
    b.disabled = true;
    toast(T('正在发送测试消息…'), 'warn');
    try {
      const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? T('测试消息已送达') : T('测试失败：{msg}', { msg: r.errmsg }), r.errcode === 0 ? 'ok' : 'err');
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
    if (!confirm(T('删除后名称会被释放，投递记录仍可追溯。确认删除？'))) return;
    try {
      await api(`/channels/${b.dataset.del}`, { method: 'DELETE' });
      toast(T('通道已删除')); NH.embed.changed(); await loadAll();
    } catch (e) { toast(e.message, 'err'); }
  }));

  qsa('[data-toggle]').forEach((el) => el.addEventListener('change', async () => {
    try {
      await api(`/channels/${el.dataset.toggle}/enabled`, { method: 'POST', body: { enabled: el.checked } });
      toast(T('已更新，2s 内生效'));
    } catch (e) { toast(e.message, 'err'); el.checked = !el.checked; }
  }));
}

/* ---------------- 接收方式 ---------------- */

function currentTargetType() {
  const on = qs('#pf-target-type [data-tt].on');
  return on && on.dataset.tt === 'group' ? 'group' : 'p2p';
}

// 切换接收方式时同步标签、占位符、提示与右侧按钮文案。
// 两种方式都支持「一键选目标」：群聊列群，单聊列人，差的只是文案。
function syncTargetType(tt) {
  const type = tt === 'group' ? 'group' : 'p2p';
  qsa('#pf-target-type [data-tt]').forEach((b) => b.classList.toggle('on', b.dataset.tt === type));
  const group = type === 'group';
  qs('#pf-target-label').textContent = group ? T('群 chat_id') : T('单聊 open_id 或邮箱');
  qs('#pf-target-id').placeholder = group ? 'oc_xxxxxxxxxxxxxxxx' : T('ou_xxxxxxxxxxxxxxxx 或 you@example.com');
  qs('#pf-target-hint').textContent = T(TARGET_HINTS[type]);
  qs('#pf-target-id-hint').textContent = group
    ? T('点「选择群」从机器人所在的群里挑一个；还没有群就扫码把它拉进群。')
    : T('点「选择接收人」从应用可发的范围里挑一个；也可以手填同事的 open_id 或邮箱。');
  qs('#pf-qr').textContent = group ? T('选择群') : T('选择接收人');
  qs('#pf-qr').style.display = '';
}

/* ---------------- 表单 ---------------- */

function openForm(id, readonly) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  state.editing = c;
  qs('#dw-channel-t').textContent = readonly && c ? T('通道详情 · {name}', { name: c.name })
    : (c ? T('编辑通道 · {name}', { name: c.name }) : T('新增通道'));
  qs('#pf-name').value = c ? c.name : '';
  qs('#pf-app-id').value = c ? (c.config || {}).app_id || '' : '';

  // 老通道可能还是 chat_id / email 字段，回显时统一折算到 target_id。
  const cfg = (c && c.config) || {};
  const legacyChat = cfg.chat_id || '';
  qs('#pf-target-id').value = cfg.target_id || legacyChat || cfg.open_id || cfg.email || '';
  syncTargetType(cfg.target_type === 'group' || (!cfg.target_type && !!legacyChat) ? 'group' : 'p2p');

  // 密钥不回填明文：只提示「已配置」，留空表示不修改（主控 mergeConfig 保证）。
  const hasSecret = !!(c && c.has_secret && c.has_secret.app_secret);
  const sec = qs('#pf-app-secret');
  sec.value = '';
  sec.placeholder = hasSecret ? T('已配置，留空则不修改') : T('开发者后台可查看');

  qs('#pf-rate').value = c ? c.rate_per_min || 100 : 100;
  qs('#pf-timeout').value = c ? Math.round((c.timeout_ms || 0) / 1000) : 0;
  qs('#pf-enabled').checked = c ? c.enabled : true;
  qs('#pf-verify-state').textContent = T('以 cli_ 开头。也可以扫码自动创建，凭证和 open_id 一次填好。');
  NH.groups.mount('#pf-groups', state.groups, c);

  if (readonly) {
    const p = qs('#dw-channel .drawer-head p');
    p.dataset.orig = p.dataset.orig || p.textContent;
    p.textContent = T('只读明细。需要修改请在通道列表中点「编辑」。');
  } else {
    const p = qs('#dw-channel .drawer-head p');
    if (p.dataset.orig) p.textContent = p.dataset.orig;
  }
  NH.readonly('dw-channel', !!readonly);
  NH.drawer.open('dw-channel');
}

// 收集表单配置；密钥留空时不提交该键，主控据此保留旧值。
function formConfig() {
  const cfg = {
    app_id: qs('#pf-app-id').value.trim(),
    target_type: currentTargetType(),
    target_id: qs('#pf-target-id').value.trim(),
  };
  const sec = qs('#pf-app-secret').value.trim();
  if (sec) cfg.app_secret = sec;
  return cfg;
}

function targetHintFor(cfg) {
  return cfg.target_type === 'group'
    ? T('请填写 chat_id，或点「选择群」从机器人所在的群里挑')
    : T('请填写 open_id 或邮箱，或点「扫码创建应用」自动获取');
}

async function saveChannel(testAfter) {
  const name = qs('#pf-name').value.trim();
  const cfg = formConfig();
  if (!name) return toast(T('请填写通道名称'), 'err');
  if (!cfg.app_id) return toast(T('请填写 App ID，或点「扫码创建应用」'), 'err');
  if (!cfg.target_id) return toast(targetHintFor(cfg), 'err');
  if (!channelType()) return toast(T('插件元数据未就绪，请刷新页面'), 'err');
  const body = {
    name,
    type: channelType(),
    config: cfg,
    groups: NH.groups.pick('#pf-groups'),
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
    toast(testAfter ? T('已保存，正在发送测试…') : T('通道已保存'));
    NH.embed.changed(); await loadAll();
    if (testAfter) {
      const r = await api(`/channels/${id}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? T('测试消息已送达') : T('测试失败：{msg}', { msg: r.errmsg }), r.errcode === 0 ? 'ok' : 'err');
    }
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

// 保存前试发：不落库，用当前表单里的配置直接投递一条。
async function sendTest() {
  const cfg = formConfig();
  if (!cfg.app_id) return toast(T('请先填写 App ID'), 'err');
  if (!cfg.target_id) return toast(targetHintFor(cfg), 'err');
  const btn = qs('#pf-send-test');
  btn.disabled = true;
  toast(T('正在试发…'), 'warn');
  try {
    const r = await papi('/send-test', {
      method: 'POST',
      body: {
        app_id: cfg.app_id,
        app_secret: cfg.app_secret || '',
        target_type: cfg.target_type,
        target_id: cfg.target_id,
        channel_id: state.editing ? state.editing.id : '',
        text: T('notify-hub 测试消息 · 飞书 Bot · {time}', { time: new Date().toLocaleString(NH_LOCALE()) }),
      },
    });
    if (r.ok) toast(T('已送达，请到飞书确认'));
    else toast(T('试发失败：{msg}', { msg: r.error }), 'err');
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* ---------------- 凭证检测 ---------------- */

qs('#pf-verify').addEventListener('click', async (e) => {
  const appID = qs('#pf-app-id').value.trim();
  const secret = qs('#pf-app-secret').value.trim();
  if (!appID) return toast(T('请先填写 App ID'), 'err');
  if (!secret && !state.editing) return toast(T('请先填写 App Secret'), 'err');
  const b = e.currentTarget; b.disabled = true;
  const st = qs('#pf-verify-state');
  st.textContent = T('检测中…');
  try {
    const r = await papi('/verify', {
      method: 'POST',
      body: { app_id: appID, app_secret: secret, channel_id: state.editing ? state.editing.id : '' },
    });
    // message 里已带机器人名；取不到名字时会附一条 hint，说明是没开机器人能力。
    st.textContent = (r.message || T('凭证有效')) + (r.bot_hint && !r.bot_name ? '（' + r.bot_hint + '）' : '');
    toast(st.textContent);
  } catch (err) {
    st.textContent = err.message;
  } finally { b.disabled = false; }
});

/* ---------------- 扫码：建应用 / 找群 ---------------- */

// 回填后闪一下，告诉用户「这个字段刚被自动填好了」。
function flash(el) {
  if (!el) return;
  el.classList.add('flash');
  setTimeout(() => el.classList.remove('flash'), 1200);
}

/* 为什么固定 1s 问一次后端？
 * 之前前端用的是后端返回的 interval（飞书给的多半是 5s），于是「后端每 5s 问一次
 * 飞书」+「前端每 5s 问一次后端」两个间隔错峰叠加，最坏要等 10s 界面才变。
 * 前端这一跳只是读后端内存里的会话状态，不碰飞书，没有配额成本，降到 1s 即可
 * 把最坏延迟压到约等于后端那一个间隔。 */
const POLL_MS = 1000;
// 群列表为空时的自动刷新间隔。每次会真的打一次飞书（token 有缓存），
// 所以给 2s 并设上限，见 startChatPolling。
const CHAT_MS = 2000;

// 阶段全部由 #fs-qr 的 data-stage 驱动，动画写在 app.css 里；JS 只切阶段 + 换文案。
// preparing：正在请求后端出码/校验凭证；waiting：等手机确认；error：失败待重试。
function setStage(stage, text) {
  qs('#fs-qr').setAttribute('data-stage', stage);
  const pill = qs('#fs-qr-state').closest('.st');
  if (pill) pill.className = 'st ' + (stage === 'error' ? 'st--err' : 'st--info');
  if (text != null) qs('#fs-qr-state').textContent = text;
}

// 秒数递增：只要还在等，数字就在涨，用户能确认页面没卡死。
function startTicker(base) {
  aux.base = base;
  aux.startedAt = Date.now();
  stopTicker();
  aux.tick = setInterval(() => {
    const s = Math.round((Date.now() - aux.startedAt) / 1000);
    qs('#fs-qr-state').textContent = `${aux.base} · ${s}s`;
  }, 1000);
}

function stopTicker() {
  if (aux.tick) { clearInterval(aux.tick); aux.tick = null; }
}

function modalReset(title, desc, tip, stageText) {
  qs('#fs-qr-t').textContent = title;
  qs('#fs-qr-d').textContent = desc;
  qs('#fs-qr-tip').textContent = tip;
  qs('#fs-qr-retry').style.display = 'none';
  qs('#fs-qr-link').style.display = 'none';
  qs('#fs-qr-img').removeAttribute('src');
  qs('#fs-chats-list').innerHTML = '';
  setStage('preparing', stageText);
  aux.fails = 0;
}

function showQR(png, url) {
  qs('#fs-qr-img').src = png;
  const a = qs('#fs-qr-link');
  a.href = url;
  a.style.display = '';
}

// 建应用：请求后端出码，然后轮询后端状态。
// busy 兼作重复点击闸门：请求还没回来时再点一次会生成第二个会话，
// 两个会话抢同一个弹窗，用户看到的就是「乱」。
async function beginRegister() {
  if (aux.busy || aux.id) return;
  aux.mode = 'register';
  modalReset(T('扫码创建应用'), T('用手机飞书扫码并在手机上确认，凭证会自动填好。'),
    T('二维码 10 分钟内有效；同一账号重复扫码返回同一个应用。'), T('正在向飞书申请二维码…'));
  NH.overlay.open('fs-qr');
  aux.busy = true;
  try {
    const r = await papi('/register/start', { method: 'POST', body: {} });
    aux.id = r.id;
    showQR(r.qr_png, r.qr_url);
    const base = T('请用手机飞书扫码并在手机上确认');
    setStage('waiting', base);
    startTicker(base);
    clearInterval(aux.timer);
    aux.timer = setInterval(pollRegister, POLL_MS);
  } catch (e) {
    stopAuxTimers();
    setStage('error', e.message);
    qs('#fs-qr-retry').style.display = '';
  } finally {
    aux.busy = false;
  }
}

async function pollRegister() {
  if (!aux.id) return;
  let r;
  try {
    r = await papi(`/register/${aux.id}`);
    aux.fails = 0;
  } catch (e) {
    aux.fails += 1;
    qs('#fs-qr-state').textContent = e.message;
    if (aux.fails >= 3) stopQR(true);
    return;
  }
  if (r.status === 'running') return;

  stopTicker();
  if (r.status === 'found') { onRegisterFound(r); return; }
  setStage('error', r.message || T('未完成'));
  stopQR(true);
}

function onRegisterFound(r) {
  stopQR(false);
  qs('#pf-app-id').value = r.app_id || '';
  flash(qs('#pf-app-id'));
  if (r.app_secret) {
    qs('#pf-app-secret').value = r.app_secret;
    flash(qs('#pf-app-secret'));
  }

  // 群聊还要再走一步选群：同一弹窗换成列表，用户不用再点一次按钮。
  if (currentTargetType() === 'group') {
    toast(T('应用已就绪，接着挑一个群'));
    beginPick();
    return;
  }

  const openID = r.open_id || '';
  if (openID) {
    qs('#pf-target-id').value = openID;
    flash(qs('#pf-target-id'));
  }
  NH.overlay.close('.modal.on');
  if (openID) toast(T('应用已就绪，单聊目标已填好，保存即可发'));
  else toast(T('应用已就绪，但没拿到 open_id，请手填目标'), 'warn');
}

/* ---- 选目标：群聊列群，单聊列人 ---- */

// 两种接收方式共用一条流程，只是数据源不同：
//   群聊 → POST /chats  列机器人所在的全部群
//   单聊 → POST /users  列应用通讯录范围里的人
// 都是「全量列举 + 用户点选」，而不是「等目标出现」——机器人已经在的群、
// 应用本来就能发的人，都该一眼可见，而不是等到超时。
async function beginPick() {
  if (aux.busy) return;
  const appID = qs('#pf-app-id').value.trim();
  const secret = qs('#pf-app-secret').value.trim();
  if (!appID) return toast(T('请先填写 App ID，或点「扫码创建应用」'), 'err');
  if (!secret && !state.editing) return toast(T('请先填写 App Secret'), 'err');

  const group = currentTargetType() === 'group';
  aux.mode = group ? 'group' : 'p2p';
  aux.items = [];
  aux.prev = null;
  aux.empty = false;
  aux.busy = true;
  modalReset(
    group ? T('选择接收群') : T('选择接收人'),
    group ? T('下面列出机器人当前所在的全部群，点一个作为通知目标。')
      : T('下面列出这个应用能发给的人，点一个作为单聊目标。'),
    group ? T('列表为空时会显示二维码：扫码把机器人拉进群，列表会自动刷新。')
      : T('范围由应用的通讯录权限决定，可在开发者后台的「权限管理」里调整。'),
    group ? T('正在读取群列表…') : T('正在读取可见用户…'));
  NH.overlay.open('fs-qr');
  try {
    await loadTargets(true);
  } catch (e) {
    stopAuxTimers();
    setStage('error', e.message);
    qs('#fs-qr-retry').style.display = '';
  } finally {
    aux.busy = false;
  }
}

function loadTargets(withQR) {
  return currentTargetType() === 'group' ? loadChats(withQR) : loadUsers();
}

// withQR 只在「一个群都没有」时用得上，免得每次轮询都塞几 KB 的 base64。
async function loadChats(withQR) {
  const r = await papi('/chats', {
    method: 'POST',
    body: {
      app_id: qs('#pf-app-id').value.trim(),
      app_secret: qs('#pf-app-secret').value.trim(),
      channel_id: state.editing ? state.editing.id : '',
      with_qr: !!withQR,
    },
  });
  aux.items = (r.chats || []).map((c) => ({ id: c.chat_id, name: c.name }));
  renderItems();

  if (aux.items.length) {
    stopChatPolling();
    stopTicker();
    setStage('list', T('{n} 个群 · 点一个作为目标', { n: aux.items.length }));
    qs('#fs-qr-tip').textContent = r.bot_name
      ? T('机器人「{name}」所在的群。目标不在列表里？去飞书把它拉进群，再点「刷新」。', { name: r.bot_name })
      : T('点一个群作为通知目标。目标不在列表里？去飞书把它拉进群，再点「刷新」。');
    return;
  }

  // 空列表：露二维码，边等边自动刷新（只在第一次进入空态时起计时，避免秒数跳回 0）
  if (withQR && r.qr_png) showQR(r.qr_png, r.qr_url);
  setStage('waiting', T('机器人还没有加入任何群'));
  if (!aux.empty) {
    aux.empty = true;
    startTicker(T('扫码打开机器人，把它拉进一个群'));
    startChatPolling();
  }
}

// 单聊：列出应用通讯录权限范围内的人。
// 这里不做自动刷新——普通用户没法自己把某人「加进」这个列表，那要在开发者
// 后台改可用范围，所以只留一个「刷新」按钮手动重试。
async function loadUsers() {
  const r = await papi('/users', {
    method: 'POST',
    body: {
      app_id: qs('#pf-app-id').value.trim(),
      app_secret: qs('#pf-app-secret').value.trim(),
      channel_id: state.editing ? state.editing.id : '',
    },
  });
  const users = r.users || [];
  aux.items = users.map((u, i) => ({
    id: u.open_id,
    // 缺 contact:user.base:readonly 时飞书不给姓名；只有一个人时大概率就是自己。
    name: u.name || (users.length === 1 ? T('你自己（应用创建者）') : T('未授权姓名 #{n}', { n: i + 1 })),
  }));
  renderItems();

  if (!aux.items.length) {
    setStage('error', T('应用的可发范围是空的'));
    qs('#fs-qr-tip').textContent = T('去飞书开发者后台把「可用范围」设为全员或指定的人；也可以直接手填 open_id / 邮箱。');
    qs('#fs-qr-retry').style.display = '';
    return;
  }
  setStage('list', T('{n} 个可选接收人 · 点一个作为目标', { n: aux.items.length }));
  qs('#fs-qr-tip').textContent = r.bot_name
    ? T('机器人「{name}」能发给这些人。范围可在开发者后台的「权限管理」里调整。', { name: r.bot_name })
    : T('这里列出的是应用通讯录权限范围内的人，范围可在开发者后台调整。');
}

// 自动刷新有上限：2 分钟还没等到就停手，别一直打飞书接口。仅群聊空列表时用。
function startChatPolling() {
  if (aux.chatTimer) return;
  aux.chatTries = 0;
  aux.chatTimer = setInterval(async () => {
    if (aux.chatTries++ >= 60) {
      stopChatPolling();
      stopTicker();
      setStage('error', T('还没发现机器人加入的群，可点「刷新」重试'));
      qs('#fs-qr-retry').style.display = '';
      return;
    }
    try { await loadChats(false); } catch (e) { /* 抖动就等下一轮，不打断等待 */ }
  }, CHAT_MS);
}

function stopChatPolling() {
  if (aux.chatTimer) { clearInterval(aux.chatTimer); aux.chatTimer = null; }
  aux.empty = false;
}

// 群和人都渲染成同一行：左边名字，右边 id。两者本来就是一回事——
// 选中后回填的都是那一串 id，名字只是帮人认路。
function renderItems() {
  const box = qs('#fs-chats-list');
  const group = aux.mode === 'group';
  if (!aux.items.length) {
    qs('#fs-chats-count').textContent = group ? T('机器人所在的全部群') : T('应用可发的接收人');
    box.innerHTML = `<div class="hint" style="padding:18px 0;text-align:center">${esc(group ? T('还没有可选的群') : T('没有可选的接收人'))}</div>`;
    return;
  }
  qs('#fs-chats-count').textContent = group
    ? T('共 {n} 个群，点一个作为目标', { n: aux.items.length })
    : T('共 {n} 人，点一个作为目标', { n: aux.items.length });
  const prev = aux.prev; // null 表示首屏，不做「刚加入」标记
  box.innerHTML = aux.items.map((it) => {
    const isNew = prev && !prev.has(it.id);
    return `<button type="button" class="plg-chat" data-target="${esc(it.id)}">
      <span class="plg-chat-n">${esc(it.name)}${isNew ? `<span class="plg-chat-new">${esc(T('刚加入'))}</span>` : ''}</span>
      <span class="plg-chat-id">${esc(it.id)}</span>
    </button>`;
  }).join('');
  qsa('[data-target]').forEach((b) => b.addEventListener('click', () => pickItem(b.dataset.target)));
  aux.prev = new Set(aux.items.map((it) => it.id));
}

function pickItem(id) {
  const it = aux.items.find((x) => x.id === id);
  qs('#pf-target-id').value = id;
  flash(qs('#pf-target-id'));
  stopAuxTimers();
  NH.overlay.close('.modal.on');
  toast(aux.mode === 'group'
    ? (it && it.name ? T('已选择「{name}」，保存即可发', { name: it.name }) : T('已选择目标，保存即可发'))
    : T('open_id 已填入，保存即可发'));
}

// 停掉所有计时器（建应用的轮询、群列表的自动刷新、秒数计时）。
function stopAuxTimers() {
  clearInterval(aux.timer);
  aux.timer = null;
  stopChatPolling();
  stopTicker();
}

// showRetry=false 用于成功路径；true 表示失败，需要露出「重新生成」。
// 只负责收尾（停轮询、取消会话、露重试），不清文案——失败原因要留给用户看。
function stopQR(showRetry) {
  stopAuxTimers();
  const id = aux.id;
  aux.id = '';
  if (id) papi(`/register/${id}/cancel`, { method: 'POST' }).catch(() => { /* 已结束则忽略 */ });
  qs('#fs-qr-retry').style.display = showRetry ? '' : 'none';
}

// 关闭弹窗（叉号 / 遮罩 / Esc / 抽屉）时统一收尾。
function dismissAux() {
  stopQR(false);
}

/* ---------------- 事件绑定 ---------------- */

qs('#plg-refresh').addEventListener('click', () => { loadAll(); toast(T('已刷新')); });
qs('#plg-add').addEventListener('click', () => openForm(null));
qs('#pf-save').addEventListener('click', () => saveChannel(false));
qs('#pf-test').addEventListener('click', () => saveChannel(true));
qs('#pf-send-test').addEventListener('click', sendTest);
qs('#pf-register').addEventListener('click', beginRegister);
qs('#pf-qr').addEventListener('click', beginPick);
qsa('#pf-target-type [data-tt]').forEach((b) => b.addEventListener('click', () => syncTargetType(b.dataset.tt)));
qs('#fs-chats-reload').addEventListener('click', () => {
  loadTargets(aux.items.length === 0).catch((e) => toast(e.message, 'err'));
});
// 失败后的重试：按当前模式重来（建应用 / 重新拉群列表 / 重新拉人）。
qs('#fs-qr-retry').addEventListener('click', () => (aux.mode === 'register' ? beginRegister() : beginPick()));
qs('#fs-qr-close').addEventListener('click', () => { dismissAux(); NH.overlay.close('.modal.on'); });

boot();
