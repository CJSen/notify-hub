/* 钉钉机器人插件页（原生 JS，无构建步骤）。
 *
 * 页面自己负责：列表怎么渲染、表单有哪些字段、保存前做什么校验。
 * 公共能力（CSRF、请求、toast、抽屉、浮层、只读态、嵌入适配）全部来自 /assets/plugin.js。
 *
 * 两条链路：
 *   1) 扫码创建应用 → 手机钉钉确认后拿到 Client ID / Secret（即 AppKey / AppSecret）
 *   2) 手填凭证 + 目标 id（钉钉没有「列群 / 列人」的开放接口，目标只能填或从消息里取）
 */
'use strict';

const { api, papi, toast, esc, icon, qs, qsa, health, relTime } = NH;
// 文案统一走词表：中文原文即 key，英文缺省回退中文。
const T = NH.t;

const state = { meta: null, channels: [], groups: [], editing: null };

// 扫码弹窗的临时态：id 是后端会话 id，busy 挡重复点击，tick 是秒数计时器。
const aux = { id: '', timer: null, tick: null, fails: 0, busy: false, base: '', startedAt: 0 };

// 前端 1s 问一次后端只是读内存里的会话状态，不碰钉钉，没有配额成本；
// 后端仍按钉钉给的 interval（2s）去问，这里把「最坏感知延迟」压到 1s 左右。
const POLL_MS = 1000;

const TARGET_HINTS = {
  group: '群聊：消息发到指定群，需要机器人已装进该群。',
  user: '单聊：消息发到某个成员的机器人会话，需要应用对该成员可见。',
};

const MSG_HINTS = {
  markdown: 'Markdown 会保留标题与格式；裸链接会被识别成可点链接。',
  text: '纯文本原样发送，不会解释任何 Markdown 语法。',
};

/* ---------------- 启动 ---------------- */

async function boot() {
  NH.embed.hideBack();
  // 关掉浮层（叉号 / 遮罩 / Esc）时要顺手取消后端的扫码会话，否则它会一直轮询到超时。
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

// 目标 id 前 16 位足以区分会话，完整值放在 title 里供悬停查看。
function targetCell(cfg) {
  const c = cfg || {};
  const id = c.target_id || '';
  if (!id) return '<span class="hint">—</span>';
  const group = c.target_type === 'group';
  const short = id.length > 16 ? id.slice(0, 16) + '…' : id;
  const fmt = c.msg_type === 'text' ? T('纯文本') : 'Markdown';
  return `<span class="mono" style="font-size:11px" title="${esc(id)}">${esc(group ? T('群') : T('单聊'))} · ${esc(short)}</span>
    <div class="hint" style="margin-top:2px">${fmt}</div>`;
}

function renderList() {
  const rows = state.channels;
  qs('#plg-count').textContent = T('{n} 个通道 · {m} 个启用', { n: rows.length, m: rows.filter((c) => c.enabled).length });
  if (!rows.length) {
    qs('#plg-rows').innerHTML = `<tr><td colspan="6"><div class="plg-empty">
      <p>${esc(T('还没有钉钉通道'))}</p>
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
    <td><span class="mono" style="font-size:11px">${esc((c.config || {}).app_key || '—')}</span></td>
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

/* ---------------- 接收方式 / 消息格式 ---------------- */

function currentTargetType() {
  const on = qs('#pf-target-type [data-tt].on');
  return on && on.dataset.tt === 'group' ? 'group' : 'user';
}

function currentMsgType() {
  const on = qs('#pf-msg-type [data-mt].on');
  return on && on.dataset.mt === 'text' ? 'text' : 'markdown';
}

// 切换接收方式时同步标签、占位符、提示；两种方式的 id 形态完全不同，写错必错。
function syncTargetType(tt) {
  const type = tt === 'group' ? 'group' : 'user';
  qsa('#pf-target-type [data-tt]').forEach((b) => b.classList.toggle('on', b.dataset.tt === type));
  const user = type === 'user';
  qs('#pf-target-label').textContent = user ? 'userId（staffId）' : 'openConversationId';
  qs('#pf-target-id').placeholder = user ? 'manager4220' : 'cidxxxxxxxxxxxxxxxx==';
  qs('#pf-target-hint').textContent = T(TARGET_HINTS[type]);
  qs('#pf-target-id-hint').textContent = user
    ? T('成员 userId：钉钉管理后台「通讯录 → 成员详情」可查看；若扫码创建时钉钉回传了扫码人身份，这里会自动填好。')
    : T('群会话 ID：点右侧「自动发现」，在群里 @ 机器人一句就能捡回来；也可用建群接口的返回值。机器人需已装进该群。');
  // 自动发现只对群聊有意义：单聊的目标是成员的 userId，不是会话 ID。
  qs('#pf-find').style.display = user ? 'none' : '';
}

function syncMsgType(mt) {
  const type = mt === 'text' ? 'text' : 'markdown';
  qsa('#pf-msg-type [data-mt]').forEach((b) => b.classList.toggle('on', b.dataset.mt === type));
  qs('#pf-msg-type-hint').textContent = T(MSG_HINTS[type]);
}

/* ---------------- 表单 ---------------- */

function openForm(id, readonly) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  state.editing = c;
  const cfg = (c && c.config) || {};
  qs('#dw-channel-t').textContent = readonly && c ? T('通道详情 · {name}', { name: c.name })
    : (c ? T('编辑通道 · {name}', { name: c.name }) : T('新增通道'));
  qs('#pf-name').value = c ? c.name : '';
  qs('#pf-app-key').value = cfg.app_key || '';
  qs('#pf-robot-code').value = cfg.robot_code || '';
  qs('#pf-target-id').value = cfg.target_id || '';
  syncTargetType(cfg.target_type === 'group' ? 'group' : 'user');
  syncMsgType(cfg.msg_type === 'text' ? 'text' : 'markdown');

  // 密钥不回填明文：只提示「已配置」，留空表示不修改（主控 mergeConfig 保证）。
  const hasSecret = !!(c && c.has_secret && c.has_secret.app_secret);
  const sec = qs('#pf-app-secret');
  sec.value = '';
  sec.placeholder = hasSecret ? T('已配置，留空则不修改') : T('开发者后台可查看');

  qs('#pf-rate').value = c ? c.rate_per_min || 20 : 20;
  qs('#pf-timeout').value = c ? Math.round((c.timeout_ms || 0) / 1000) : 0;
  qs('#pf-enabled').checked = c ? c.enabled : true;
  qs('#pf-verify-state').textContent = T('也可以扫码自动创建：手机钉钉扫一下并确认，Client ID / Secret 会一起填好。检测只验证凭证能否换到 accessToken。');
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
    app_key: qs('#pf-app-key').value.trim(),
    robot_code: qs('#pf-robot-code').value.trim(),
    target_type: currentTargetType(),
    target_id: qs('#pf-target-id').value.trim(),
    msg_type: currentMsgType(),
  };
  const sec = qs('#pf-app-secret').value.trim();
  if (sec) cfg.app_secret = sec;
  return cfg;
}

function targetHintFor(cfg) {
  return cfg.target_type === 'group'
    ? T('请填写 openConversationId（创建企业内部群接口的返回值）')
    : T('请填写 userId（通讯录 → 成员详情可查看）');
}

async function saveChannel(testAfter) {
  const name = qs('#pf-name').value.trim();
  const cfg = formConfig();
  if (!name) return toast(T('请填写通道名称'), 'err');
  if (!cfg.app_key) return toast(T('请填写 AppKey（Client ID）'), 'err');
  if (!cfg.app_secret && !state.editing) return toast(T('请填写 AppSecret（Client Secret）'), 'err');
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
  if (!cfg.app_key) return toast(T('请先填写 AppKey'), 'err');
  if (!cfg.app_secret && !state.editing) return toast(T('请先填写 AppSecret'), 'err');
  if (!cfg.target_id) return toast(targetHintFor(cfg), 'err');
  const btn = qs('#pf-send-test');
  btn.disabled = true;
  toast(T('正在试发…'), 'warn');
  try {
    const r = await papi('/send-test', {
      method: 'POST',
      body: {
        app_key: cfg.app_key,
        app_secret: cfg.app_secret || '',
        robot_code: cfg.robot_code,
        target_type: cfg.target_type,
        target_id: cfg.target_id,
        msg_type: cfg.msg_type,
        channel_id: state.editing ? state.editing.id : '',
        text: T('notify-hub 测试消息 · 钉钉机器人 · {time}', { time: new Date().toLocaleString(NH_LOCALE()) }),
      },
    });
    if (r.ok) toast(T('已送达，请到钉钉确认'));
    else toast(T('试发失败：{msg}', { msg: r.error }), 'err');
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* ---------------- 凭证检测 ---------------- */

// quiet=true 用于扫码成功后的自动检测：不再弹「凭证有效」的第二个 toast。
async function verifyCredential(quiet) {
  const appKey = qs('#pf-app-key').value.trim();
  const secret = qs('#pf-app-secret').value.trim();
  if (!appKey) { if (!quiet) toast(T('请先填写 AppKey'), 'err'); return false; }
  if (!secret && !state.editing) { if (!quiet) toast(T('请先填写 AppSecret'), 'err'); return false; }
  const st = qs('#pf-verify-state');
  st.textContent = T('检测中…');
  try {
    const r = await papi('/verify', {
      method: 'POST',
      body: { app_key: appKey, app_secret: secret, channel_id: state.editing ? state.editing.id : '' },
    });
    st.textContent = r.message || T('凭证有效');
    if (!quiet) toast(T('凭证有效'));
    return true;
  } catch (err) {
    st.textContent = err.message;
    return false;
  }
}

qs('#pf-verify').addEventListener('click', async (e) => {
  const b = e.currentTarget; b.disabled = true;
  try { await verifyCredential(false); } finally { b.disabled = false; }
});

/* ---------------- 扫码创建应用 ---------------- */

// 回填后闪一下，告诉用户「这个字段刚被自动填好了」。
function flash(el) {
  if (!el) return;
  el.classList.add('flash');
  setTimeout(() => el.classList.remove('flash'), 1200);
}

// 阶段全部由 #dt-qr 的 data-stage 驱动，动画写在 app.css 里；JS 只切阶段 + 换文案。
// preparing：正在请求后端出码；waiting：等手机确认；error：失败待重试。
function setStage(stage, text) {
  qs('#dt-qr').setAttribute('data-stage', stage);
  const pill = qs('#dt-qr-state').closest('.st');
  if (pill) pill.className = 'st ' + (stage === 'error' ? 'st--err' : 'st--info');
  if (text != null) qs('#dt-qr-state').textContent = text;
}

// 钉钉 poll 会吐出一批没写进文档的中间态（实测扫完会先回 SCANNED），后端一律当
// 「还在走」。这里把认得出的翻译成一句人话，认不出的保持原提示，不打扰用户。
const PROGRESS_TEXT = {
  SCANNED: '已扫码，请在手机上确认创建',
  CONFIRMING: '正在创建应用…',
  CREATING: '正在创建应用…',
};

function applyProgress(p) {
  const t = T(PROGRESS_TEXT[String(p || '').toUpperCase()] || '');
  if (t && t !== aux.base) aux.base = t; // ticker 下一秒会用它重绘
}

// 秒数递增：只要还在等，数字就在涨，用户能确认页面没卡死。
function startTicker(base) {  aux.base = base;
  aux.startedAt = Date.now();
  stopTicker();
  aux.tick = setInterval(() => {
    const s = Math.round((Date.now() - aux.startedAt) / 1000);
    qs('#dt-qr-state').textContent = `${aux.base} · ${s}s`;
  }, 1000);
}

function stopTicker() {
  if (aux.tick) { clearInterval(aux.tick); aux.tick = null; }
}

function stopAuxTimers() {
  clearInterval(aux.timer);
  aux.timer = null;
  stopTicker();
}

function modalReset(title, desc, tip, stageText) {
  qs('#dt-qr-t').textContent = title;
  qs('#dt-qr-d').textContent = desc;
  qs('#dt-qr-tip').textContent = tip;
  qs('#dt-qr-retry').style.display = 'none';
  qs('#dt-qr-link').style.display = 'none';
  qs('#dt-qr-img').removeAttribute('src');
  setStage('preparing', stageText);
  aux.fails = 0;
}

function showQR(png, url) {
  qs('#dt-qr-img').src = png;
  const a = qs('#dt-qr-link');
  a.href = url;
  a.style.display = '';
}

// busy 兼作重复点击闸门：请求还没回来时再点一次会生成第二个会话，
// 两个会话抢同一个弹窗，用户看到的就是「乱」。
async function beginRegister() {
  if (aux.busy || aux.id) return;
  modalReset(T('扫码创建应用'),
    T('用手机钉钉扫码并在手机上确认：钉钉会以你的身份把应用建好，Client ID / Secret 自动填回表单。'),
    T('二维码 15 分钟内有效；扫完请在手机上点「确认创建」。'),
    T('正在向钉钉申请二维码…'));
  NH.overlay.open('dt-qr');
  aux.busy = true;
  try {
    const r = await papi('/register/start', { method: 'POST', body: {} });
    aux.id = r.id;
    showQR(r.qr_png, r.qr_url);
    const base = T('请用手机钉钉扫码并在手机上确认');
    setStage('waiting', base);
    if (r.expires_in) {
      qs('#dt-qr-tip').textContent =
        T('二维码 {n} 分钟内有效；扫完请在手机上确认创建。', { n: Math.max(1, Math.round(r.expires_in / 60)) });
    }
    startTicker(base);
    clearInterval(aux.timer);
    aux.timer = setInterval(pollRegister, POLL_MS);
  } catch (e) {
    stopAuxTimers();
    setStage('error', e.message);
    qs('#dt-qr-retry').style.display = '';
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
    qs('#dt-qr-state').textContent = e.message;
    if (aux.fails >= 3) stopQR(true);
    return;
  }
  if (r.status === 'running') { applyProgress(r.progress); return; }

  stopTicker();
  if (r.status === 'found') { onRegisterFound(r); return; }
  setStage('error', r.message || T('未完成'));
  stopQR(true);
}

function onRegisterFound(r) {
  stopQR(false);
  qs('#pf-app-key').value = r.app_key || '';
  flash(qs('#pf-app-key'));
  if (r.app_secret) {
    qs('#pf-app-secret').value = r.app_secret;
    flash(qs('#pf-app-secret'));
  }
  if (r.robot_code) {
    qs('#pf-robot-code').value = r.robot_code;
    flash(qs('#pf-robot-code'));
  }

  // 单聊目标：钉钉不保证回传扫码人身份，给了就直接填，没给就留空让用户手填。
  const uid = r.user_id || '';
  const user = currentTargetType() === 'user';
  if (uid && user) {
    qs('#pf-target-id').value = uid;
    flash(qs('#pf-target-id'));
  }

  NH.overlay.close('#dt-qr');
  const tail = uid && user ? T('单聊目标已填好，保存即可发') : T('补上接收目标就能发');
  toast(r.nick ? T('已为「{name}」创建应用，{tail}', { name: r.nick, tail }) : T('应用已就绪，{tail}', { tail }));

  // 凭证是钉钉刚下发的，顺手验一次：省掉用户再点「检测凭证」。
  verifyCredential(true);
}

/* ---------------- 群 ID 自动发现 ---------------- */
//
// 钉钉没有「列出机器人所在群」的接口，所以这里让后端临时连一条 Stream：
// 用户在群里 @ 机器人一句，消息里的 conversationId 就是 openConversationId。

const findAux = { id: '', timer: null, busy: false, fails: 0 };
const FIND_MS = 1000;

function findStage(stage, text) {
  qs('#dt-find').setAttribute('data-stage', stage);
  const pill = qs('#dt-find-state').closest('.st');
  if (pill) pill.className = 'st ' + (stage === 'error' ? 'st--err' : 'st--info');
  if (text != null) qs('#dt-find-state').textContent = text;
}

async function beginFind() {
  if (findAux.busy || findAux.id) return;
  const appKey = qs('#pf-app-key').value.trim();
  const secret = qs('#pf-app-secret').value.trim();
  if (!appKey) return toast(T('请先填写 AppKey'), 'err');
  if (!secret && !state.editing) return toast(T('请先填写 AppSecret'), 'err');

  findAux.busy = true;
  qs('#dt-find-hint').textContent = '';
  qs('#dt-find-tip').textContent = T('正在连接钉钉…');
  qs('#dt-find-retry').style.display = 'none';
  findStage('connecting', T('正在连接钉钉…'));
  NH.overlay.open('dt-find');

  try {
    const r = await papi('/discover/start', {
      method: 'POST',
      body: { app_key: appKey, app_secret: secret, channel_id: state.editing ? state.editing.id : '' },
    });
    findAux.id = r.id;
    findAux.fails = 0;
    findStage('waiting', T('正在监听群消息'));
    qs('#dt-find-tip').textContent = T('最多等 {n} 秒；先在群里 @ 机器人一句。', { n: r.expires_in || 150 });
    clearInterval(findAux.timer);
    findAux.timer = setInterval(pollFind, FIND_MS);
  } catch (e) {
    findStage('error', e.message);
    qs('#dt-find-retry').style.display = '';
  } finally {
    findAux.busy = false;
  }
}

async function pollFind() {
  if (!findAux.id) return;
  // 记下这一次属于哪个会话：请求在路上时用户可能已经关了弹窗，
  // 那样结果就该丢掉，而不是回填到一个已经关掉的表单。
  const id = findAux.id;
  let r;
  try {
    r = await papi(`/discover/${id}`);
    findAux.fails = 0;
  } catch (e) {
    if (findAux.id !== id) return;
    if (++findAux.fails >= 3) {
      stopFind(false);
      findStage('error', e.message);
      qs('#dt-find-retry').style.display = '';
    }
    return;
  }
  if (findAux.id !== id) return;
  if (r.status === 'waiting') {
    // 听到单聊消息时后端会回一句提示，直接转给用户，省得他以为没反应。
    if (r.hint) qs('#dt-find-hint').textContent = r.hint;
    return;
  }
  stopFind(false);
  if (r.status === 'found') { onGroupFound(r); return; }
  findStage('error', r.message || T('没有拿到群会话 ID'));
  qs('#dt-find-retry').style.display = '';
}

function onGroupFound(r) {
  qs('#pf-target-id').value = r.conversation_id;
  flash(qs('#pf-target-id'));
  if (r.title) {
    qs('#pf-target-id-hint').textContent = T('已识别群「{name}」，保存后消息就发到这里。', { name: r.title });
  }
  NH.overlay.close('#dt-find');
  toast(r.title ? T('已识别群「{name}」', { name: r.title }) : T('已填入群会话 ID'));
}

// cancel=true 时才通知后端取消；found 等终态已经结束，不必再打一次。
function stopFind(cancel) {
  clearInterval(findAux.timer);
  findAux.timer = null;
  const id = findAux.id;
  findAux.id = '';
  findAux.fails = 0;
  if (cancel && id) papi(`/discover/${id}/cancel`, { method: 'POST' }).catch(() => { /* 已结束则忽略 */ });
}

// showRetry=false 用于成功路径；true 表示失败，需要露出「重新生成」。
// 只负责收尾（停轮询、取消会话、露重试），不清文案——失败原因要留给用户看。
function stopQR(showRetry) {
  stopAuxTimers();
  const id = aux.id;
  aux.id = '';
  if (id) papi(`/register/${id}/cancel`, { method: 'POST' }).catch(() => { /* 已结束则忽略 */ });
  qs('#dt-qr-retry').style.display = showRetry ? '' : 'none';
}

// 关闭弹窗（叉号 / 遮罩 / Esc / 抽屉）时统一收尾：扫码会话与群监听都要停。
function dismissAux() {
  stopQR(false);
  stopFind(true);
}

/* ---------------- 事件绑定 ---------------- */

qs('#plg-refresh').addEventListener('click', () => { loadAll(); toast(T('已刷新')); });
qs('#plg-add').addEventListener('click', () => openForm(null));
qs('#pf-save').addEventListener('click', () => saveChannel(false));
qs('#pf-test').addEventListener('click', () => saveChannel(true));
qs('#pf-send-test').addEventListener('click', sendTest);
qs('#pf-register').addEventListener('click', beginRegister);
qs('#dt-qr-retry').addEventListener('click', beginRegister);
qs('#dt-qr-close').addEventListener('click', () => { dismissAux(); NH.overlay.close('#dt-qr'); });
qs('#pf-find').addEventListener('click', beginFind);
qs('#dt-find-retry').addEventListener('click', beginFind);
qs('#dt-find-close').addEventListener('click', () => { stopFind(true); NH.overlay.close('#dt-find'); });
qsa('#pf-target-type [data-tt]').forEach((b) => b.addEventListener('click', () => syncTargetType(b.dataset.tt)));
qsa('#pf-msg-type [data-mt]').forEach((b) => b.addEventListener('click', () => syncMsgType(b.dataset.mt)));

boot();
