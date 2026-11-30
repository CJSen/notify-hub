/* 邮箱 SMTP 插件管理页（原生 JS，无构建步骤）
   只通过主程序公共 API 与 /admin/api/providers/email_smtp/* 工作。
   公共能力（请求/CSRF/toast/浮层/只读态/嵌入适配）来自 /assets/plugin.js。 */
'use strict';

const { api, papi, toast, esc, icon, qs, qsa, relTime, health } = NH;
// 文案统一走词表：中文原文即 key，英文缺省回退中文。
const T = NH.t;

const state = { meta: null, channels: [], groups: [], editing: null };

// 端口随加密方式联动：只在用户没手动改过时自动填，避免覆盖自定义端口。
const PORT_HINT = { starttls: '587', ssl: '465', none: '25' };
const TLS_TEXT = { starttls: 'STARTTLS', ssl: 'SSL', none: '不加密' };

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
      <p>${esc(T('还没有邮件通道'))}</p>
      <button class="btn btn-primary btn-sm" id="plg-empty-add">${icon('i-plus')}${esc(T('新增第一个通道'))}</button>
    </div></td></tr>`;
    qs('#plg-empty-add').addEventListener('click', () => openForm(null));
    return;
  }
  qs('#plg-rows').innerHTML = rows.map((c) => {
    const cfg = c.config || {};
    const to = (cfg.to || '').replace(/\s+/g, ' ');
    const server = cfg.host ? `${cfg.host}:${cfg.port || PORT_HINT[cfg.tls_mode || 'starttls']}` : '—';
    return `<tr data-row="${esc(c.id)}">
      <td><div class="name"><b>${esc(c.name)}</b>
        <div class="mono" style="font-size:10.5px;color:var(--ink-4)">${
          c.is_fallback ? esc(T('兜底通道')) : c.groups && c.groups.length ? esc(T('属于 {names}', { names: c.groups.map((g) => g.name).join('、') })) : esc(T('未加入分组'))
        }</div></div></td>
      <td class="mono" style="font-size:11px;color:var(--ink-3)"><span class="trunc" title="${esc(to)}">${esc(to || '—')}</span></td>
      <td class="mono" style="font-size:11px;color:var(--ink-3)"><span class="trunc" title="${esc(server)}">${esc(server)}</span>
        <div class="hint" style="margin-top:2px">${esc(TLS_TEXT[cfg.tls_mode] ? T(TLS_TEXT[cfg.tls_mode]) : (cfg.tls_mode || 'STARTTLS'))}${cfg.from_name ? ' · ' + esc(cfg.from_name) : ''}</div></td>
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
    toast(T('正在发送测试邮件…'), 'warn');
    try {
      const r = await api(`/channels/${b.dataset.test}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? T('测试邮件已投递') : T('测试失败：{msg}', { msg: r.errmsg }), r.errcode === 0 ? 'ok' : 'err');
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

function setPassVisible(on) {
  const input = qs('#pf-pass');
  const eye = qs('#pf-pass-eye');
  if (!input || !eye) return;
  input.type = on ? 'text' : 'password';
  const title = on ? T('隐藏密码') : T('显示密码');
  eye.innerHTML = icon(on ? 'i-eye-off' : 'i-eye');
  eye.title = title;
  eye.setAttribute('aria-label', title);
  eye.setAttribute('aria-pressed', on ? 'true' : 'false');
}

// 加密方式变化时按需补端口：用户手填的自定义端口（如 2525）不动。
function syncPortHint(prevMode) {
  const mode = qs('#pf-tls').value;
  const port = qs('#pf-port');
  qs('#pf-port-hint').textContent = T('STARTTLS 常用 587，SSL 常用 465，不加密常用 25（当前选择 {mode}）。', { mode: TLS_TEXT[mode] ? T(TLS_TEXT[mode]) : mode });
  if (!port.value || port.value === PORT_HINT[prevMode]) port.value = PORT_HINT[mode] || '';
}

function openForm(id, readonly) {
  const c = id ? state.channels.find((x) => x.id === id) : null;
  if (id && !c) { toast(T('通道不存在'), 'err'); return; }
  state.editing = c || null;
  qs('#dw-channel-t').textContent = readonly && c ? T('通道详情 · {name}', { name: c.name })
    : (c ? T('编辑通道 · {name}', { name: c.name }) : T('新增邮件通道'));
  qs('#pf-name').value = c ? c.name : '';

  const cfg = (c && c.config) || {};
  qs('#pf-host').value = cfg.host || '';
  qs('#pf-port').value = cfg.port || '';
  qs('#pf-tls').value = cfg.tls_mode || 'starttls';
  qs('#pf-user').value = cfg.username || '';
  qs('#pf-from').value = cfg.from || '';
  qs('#pf-from-name').value = cfg.from_name || '';
  qs('#pf-to').value = cfg.to || '';
  qs('#pf-cc').value = cfg.cc || '';
  qs('#pf-prefix').value = cfg.subject_prefix || '';
  qs('#pf-format').value = cfg.format || 'text';
  qs('#pf-skip-verify').checked = cfg.tls_skip_verify === 'true';

  // 密钥不回填明文：只提示「已配置」，留空表示不修改（主控 mergeConfig 保证）。
  const hasPass = !!(c && c.has_secret && c.has_secret.password);
  const pass = qs('#pf-pass');
  pass.value = '';
  pass.placeholder = hasPass ? T('已设置，留空表示不修改') : T('授权码 / 密码');
  setPassVisible(false);
  qs('#pf-probe-state').textContent = '';

  qs('#pf-timeout').value = c && c.timeout_ms ? c.timeout_ms / 1000 : 0;
  qs('#pf-rate').value = c ? c.rate_per_min : 10;
  qs('#pf-rate-hint').textContent = T('平台无明确上限，默认 {n} 封/分，避免被判为垃圾邮件源。', { n: (c && c.rate_limit) || 10 });
  qs('#pf-enabled').checked = c ? c.enabled : true;
  NH.groups.mount('#pf-groups', state.groups, c);
  updateCurl();
  syncPortHint(qs('#pf-tls').value);

  const p = qs('#dw-channel .drawer-head p');
  p.dataset.orig = p.dataset.orig || p.textContent;
  p.textContent = readonly ? T('只读明细。需要修改请在通道列表中点「编辑」。') : p.dataset.orig;
  NH.readonly('dw-channel', !!readonly);
  openDrawer('dw-channel');
}

// 表单 → 配置键；键名必须与 config.go 的 ParseConfig 一一对应。
function formConfig() {
  const cfg = {
    host: qs('#pf-host').value.trim(),
    port: qs('#pf-port').value.trim(),
    username: qs('#pf-user').value.trim(),
    from: qs('#pf-from').value.trim(),
    from_name: qs('#pf-from-name').value.trim(),
    to: qs('#pf-to').value.trim(),
    cc: qs('#pf-cc').value.trim(),
    tls_mode: qs('#pf-tls').value,
    subject_prefix: qs('#pf-prefix').value,
    format: qs('#pf-format').value,
    tls_skip_verify: qs('#pf-skip-verify').checked ? 'true' : 'false',
  };
  // 密钥留空时不提交该键，主控据此保留旧值。
  const pass = qs('#pf-pass').value;
  if (pass) cfg.password = pass;
  return cfg;
}

// 检测/试发用的请求体：带上密码与库内通道 id（编辑态密码留空时由后端补齐）。
function formBody(withSecret) {
  const cfg = formConfig();
  const body = {
    host: cfg.host,
    port: cfg.port,
    username: cfg.username,
    from: cfg.from,
    from_name: cfg.from_name,
    to: cfg.to,
    cc: cfg.cc,
    tls_mode: cfg.tls_mode,
    subject_prefix: cfg.subject_prefix,
    format: cfg.format,
    tls_skip_verify: cfg.tls_skip_verify === 'true',
  };
  if (withSecret) {
    body.password = qs('#pf-pass').value;
    if (!body.password && state.editing) body.channel_id = state.editing.id;
  }
  return body;
}

async function save(testAfter) {
  const name = qs('#pf-name').value.trim();
  const cfg = formConfig();
  if (!name) return toast(T('请填写通道名称'), 'err');
  if (!cfg.host) return toast(T('请填写 SMTP 服务器'), 'err');
  if (!cfg.to) return toast(T('请填写收件人'), 'err');
  if (!state.editing && !cfg.password && qs('#pf-user').value.trim()) return toast(T('请填写密码 / 授权码'), 'err');
  const body = {
    name,
    type: (state.meta && state.meta.channel_type) || '',
    enabled: qs('#pf-enabled').checked,
    timeout_ms: Math.round((Number(qs('#pf-timeout').value) || 0) * 1000),
    rate_per_min: Number(qs('#pf-rate').value) || 0,
    groups: NH.groups.pick('#pf-groups'),
    config: cfg,
  };
  if (!body.type) return toast(T('插件元数据未就绪，请刷新页面'), 'err');
  const btn = testAfter ? qs('#pf-test') : qs('#pf-save');
  btn.disabled = true;
  try {
    let id = state.editing ? state.editing.id : null;
    if (id) await api(`/channels/${id}`, { method: 'PUT', body });
    else { const r = await api('/channels', { method: 'POST', body }); id = r.id; }
    closeDrawers();
    toast(testAfter ? T('已保存，正在发送测试邮件…') : T('通道已保存'));
    await loadAll();
    NH.embed.changed();
    if (testAfter) {
      const r = await api(`/channels/${id}/test`, { method: 'POST' });
      toast(r.errcode === 0 ? T('测试邮件已投递') : T('测试失败：{msg}', { msg: r.errmsg }), r.errcode === 0 ? 'ok' : 'err');
    }
    state.editing = null;
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* ---------------- 平台专属动作 ---------------- */

async function probe() {
  const b = formBody(true);
  if (!b.host) return toast(T('请先填写 SMTP 服务器'), 'err');
  if (b.username && !b.password) return toast(T('请先填写密码 / 授权码'), 'err');
  const btn = qs('#pf-probe');
  const out = qs('#pf-probe-state');
  btn.disabled = true;
  out.textContent = T('连接中…');
  try {
    const r = await papi('/probe', { method: 'POST', body: b });
    out.textContent = T('已连接 {host} · {ms}ms{auth}', { host: r.host || '', ms: r.latency_ms, auth: r.auth ? T(' · 认证通过') : '' });
    toast(T('SMTP 连接与认证正常'));
  } catch (e) {
    out.textContent = e.message;
    toast(e.message, 'err');
  }
  btn.disabled = false;
}

async function sendTest() {
  const b = formBody(true);
  if (!b.host) return toast(T('请先填写 SMTP 服务器'), 'err');
  if (!b.to) return toast(T('请先填写收件人'), 'err');
  b.subject = T('notify-hub 测试邮件 · {time}', { time: new Date().toLocaleString(NH_LOCALE()) });
  b.text = T('这是一封来自 notify-hub 的测试邮件。\n\n收件人：{to}\n时间：{time}', { to: b.to, time: new Date().toLocaleString(NH_LOCALE()) });
  const btn = qs('#pf-send-test');
  btn.disabled = true;
  toast(T('正在试发…'), 'warn');
  try {
    const r = await papi('/send-test', { method: 'POST', body: b });
    if (r.ok) toast(T('已投递（Message-ID={id}）', { id: r.message_id || '—' }));
    else toast(T('试发失败：{msg}', { msg: r.error }), 'err');
  } catch (e) { toast(e.message, 'err'); }
  btn.disabled = false;
}

/* 调用示例：跟随通道名称实时更新，内容与文档里的 curl 保持一致 */
function updateCurl() {
  const el = qs('#pf-curl');
  if (!el) return;
  const name = qs('#pf-name').value.trim() || 'mail-ops';
  el.innerHTML = `<span class="k">curl</span> -X POST ${esc(location.origin)}/api/v1/notify \
  -H <span class="s">"Authorization: Bearer $NH_TOKEN"</span> \
  -H <span class="s">"Content-Type: application/json"</span> \
  -d <span class="s">'{"target":"<b class="t">${esc(name)}</b>","title":"${esc(T('构建失败'))}","content":"${esc(T('分支 main 提交 3f2a1b 构建失败'))}","link":"https://ci.example.com/b/1"}'</span>`;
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
qs('#pf-probe').addEventListener('click', probe);
qs('#pf-pass-eye').addEventListener('click', () => setPassVisible(qs('#pf-pass').type === 'password'));
qs('#pf-tls').addEventListener('change', syncPortHint);

document.addEventListener('DOMContentLoaded', boot);
