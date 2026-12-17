/* notify-hub 插件页公共工具（主控内嵌资源，路径 /assets/plugin.js）。
 *
 * 定位：只提供无状态工具，不接管 DOM、不规定流程。
 * 插件页的列表、表单、状态机、轮询全部自己写——这样 qq 的扫码绑定、
 * telegram 的探测、示例通道的 webhook 校验都能共用一个底座而不被框住。
 * 唯一会写入 DOM 的是 NH.groups：分组是主控的数据，渲染规则也该由主控定，
 * 插件只需给一个空容器（见下）。
 *
 * 用法（插件页面里放在自己的 app.js 之前）：
 *   <script src="/assets/plugin.js"></script>
 *   <script src="app.js"></script>
 *   const { api, papi, toast, esc, qs, qsa } = NH;
 *
 * 与主控同一二进制发布：不提供版本化路径，需要旧行为请在该插件内自带实现。
 */
(function () {
  'use strict';

  const NH = {};

  // 插件页一律加载 /assets/i18n.js，$t 必然存在；万一被单独引用也不至于炸。
  const T = (k, v) => (typeof window.$t === 'function' ? window.$t(k, v) : k);
  NH.t = T;

  /* ---------------- DOM ---------------- */

  NH.qs = (sel, root) => (root || document).querySelector(sel);
  NH.qsa = (sel, root) => Array.from((root || document).querySelectorAll(sel));

  // 所有插入 innerHTML 的动态文本都要过 esc，避免通道名里的 < > 破坏结构。
  NH.esc = (s) => String(s === undefined || s === null ? '' : s)
    .replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  NH.icon = (id, cls) => `<svg class="i${cls ? ' ' + cls : ''}" aria-hidden="true"><use href="/assets/icons.svg#${id}"/></svg>`;

  /* ---------------- 插件标识 ---------------- */

  // 管理页地址固定为 /admin/providers/<name>/，插件名直接从中取，
  // 复制模板改名后无需再改一行 JS。特殊场景可覆盖 NH.provider。
  NH.provider = (location.pathname.match(/^\/admin\/providers\/([^/]+)/) || [])[1] || '';

  /* ---------------- 请求 ---------------- */

  NH.csrf = () => {
    const m = document.cookie.match(/(?:^|;\s*)nh_csrf=([^;]+)/);
    return m ? decodeURIComponent(m[1]) : '';
  };

  // 统一处理：CSRF、JSON、401 跳登录、{ok:false} 转异常。
  NH.request = async (url, opts) => {
    opts = opts || {};
    const method = opts.method || 'GET';
    const headers = { 'Content-Type': 'application/json' };
    if (method !== 'GET') headers['X-CSRF-Token'] = NH.csrf();
    const res = await fetch(url, {
      method,
      headers,
      credentials: 'same-origin',
      body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
    });
    let data = null;
    try { data = await res.json(); } catch (_) { /* 非 JSON 响应由下面统一报错 */ }
    if (res.status === 401) { location.href = '/'; throw new Error(T('登录已失效')); }
    if (!res.ok || !data || data.ok === false) {
      throw new Error((data && data.error) || ('HTTP ' + res.status));
    }
    return data.data;
  };

  // 主控公共接口：通道、分组、投递日志等。
  NH.api = (path, opts) => NH.request('/admin/api' + path, opts);

  // 本插件自己的管理接口，对应 RegisterRoutes 注册的相对路径。
  NH.papi = (path, opts) => NH.request('/admin/api/providers/' + NH.provider + path, opts);

  /* ---------------- 反馈 ---------------- */

  // 容器 #toasts 由插件页面自己放（主控样式已提供 .toasts/.toast）。
  // msg 再过一次 T()：调用点写中文原文即可，已翻译过的串查不到 key 会原样返回，幂等无害。
  NH.toast = (msg, kind) => {
    const box = document.getElementById('toasts');
    if (!box) return;
    const el = document.createElement('div');
    const tone = kind === 'err' ? 'err' : kind === 'warn' ? 'warn' : 'ok';
    el.className = 'toast';
    el.innerHTML = `<span class="dot dot--${tone}"></span><span>${NH.esc(T(msg))}</span>`;
    box.appendChild(el);
    // 出场动画由 .toast 自身负责，退场靠 .out（见主控 app.css）。
    setTimeout(() => { el.classList.add('out'); setTimeout(() => el.remove(), 220); }, 3600);
  };

  /* ---------------- 小工具 ---------------- */

  // 相对时间：通道列表里的「最近成功 3 分钟前」。
  // 语序差异交给词表：英文是 "{n} min ago"，中文是 "{n} 分钟前"。
  NH.relTime = (ts) => {
    if (!ts) return T('从未');
    const s = Math.floor(Date.now() / 1000) - ts;
    if (s < 60) return T('刚刚');
    if (s < 3600) return T('{n} 分钟前', { n: Math.floor(s / 60) });
    if (s < 86400) return T('{n} 小时前', { n: Math.floor(s / 3600) });
    return T('{n} 天前', { n: Math.floor(s / 86400) });
  };

  // 通道健康徽标：引擎的 status 只有 ok / inactive / 其它（异常）三种落点。
  NH.health = (c) => {
    if (!c.enabled) return '<span class="st st--idle"><i></i>' + T('已禁用') + '</span>';
    if (c.status === 'ok') return '<span class="st st--ok"><i></i>' + T('正常') + '</span>';
    if (c.status === 'inactive') return '<span class="st st--idle"><i></i>' + T('未激活') + '</span>';
    return '<span class="st st--err"><i></i>' + T('异常') + '</span>';
  };

  // 复制文本：优先 Clipboard API，非安全上下文或被拒时退回 execCommand。
  NH.copy = async (text) => {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (_) { /* 落到下面的兜底 */ }
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try { ok = document.execCommand('copy'); } catch (_) { ok = false; }
    ta.remove();
    return ok;
  };

  /* ---------------- 分组 ---------------- */

  // 分组是主控侧的数据（/admin/api/groups），写入靠通道表单里的 groups: [id]。
  // 每个插件页都要一模一样的「多选胶囊」，抄三份必然漂移，所以放在这里。
  //
  // 用法：
  //   <div class="chips" id="pf-groups"></div>
  //   NH.groups.mount('#pf-groups', state.groups, channel);   // channel 可为 null
  //   body.groups = NH.groups.pick('#pf-groups');
  //
  // 已选传通道对象（取其 .groups）或 id 数组都行——编辑态直接给通道最省事。

  const groupIDs = (sel) => {
    if (!sel) return [];
    const arr = Array.isArray(sel) ? sel : (sel.groups || []);
    return arr.map((x) => (typeof x === 'string' ? x : (x && x.id) || '')).filter(Boolean);
  };

  NH.groups = {
    // 渲染进容器并绑定点击；返回容器本身，方便链式调用。
    // 容器留空时什么都不做（插件页没放分组就当作没这个功能）。
    mount(target, list, selected) {
      const box = typeof target === 'string' ? NH.qs(target) : target;
      if (!box) return box;
      const on = new Set(groupIDs(selected));
      const items = list || [];
      box.innerHTML = items.length
        ? items.map((g) => {
          const n = g.total === undefined || g.total === null ? '' : `<span class="n">${NH.esc(g.total)}</span>`;
          return `<button type="button" class="chip${on.has(g.id) ? ' on' : ''}" data-gid="${NH.esc(g.id)}">${NH.esc(g.name)}${n}</button>`;
        }).join('')
        : '<span class="hint">' + T('还没有分组') + '</span>';
      NH.qsa('.chip', box).forEach((b) => b.addEventListener('click', () => b.classList.toggle('on')));
      return box;
    },

    // 当前选中的分组 id；保存时直接塞进 body.groups。
    pick(target) {
      const box = typeof target === 'string' ? NH.qs(target) : target;
      if (!box) return [];
      return NH.qsa('.chip.on', box).map((b) => b.dataset.gid);
    },
  };

  /* ---------------- 浮层（抽屉 / 模态） ---------------- */

  // 抽屉与模态共用 #scrim：只要还有一个开着，遮罩与滚动锁定就保留。
  const overlay = {
    open(id) {
      const el = document.getElementById(id);
      if (!el) return;
      el.classList.add('on');
      const scrim = document.getElementById('scrim');
      if (scrim) scrim.classList.add('on');
      document.body.style.overflow = 'hidden';
    },
    close(sel) {
      NH.qsa(sel || '.drawer.on, .modal.on').forEach((el) => el.classList.remove('on'));
      const any = document.querySelector('.drawer.on, .modal.on');
      const scrim = document.getElementById('scrim');
      if (scrim) scrim.classList.toggle('on', !!any);
      document.body.style.overflow = any ? 'hidden' : '';
    },
    // 绑定遮罩、[data-close]、Esc；需要「关闭前先收尾」的插件传 onClose。
    //
    // 关键：关闭按钮只关它所在的那一层。抽屉上叠着弹窗时（例如「选择频道」），
    // 点弹窗的关闭只该收起弹窗，底下的抽屉必须留着——否则用户刚填的表单全没了。
    wire(opts) {
      const finish = () => {
        if (opts && typeof opts.onClose === 'function') opts.onClose();
      };
      // 关最上面一层：有弹窗先关弹窗，没有才关抽屉。
      const closeTop = () => {
        if (document.querySelector('.modal.on')) {
          overlay.close('.modal.on');
          return;
        }
        finish();
        overlay.close('.drawer.on');
      };
      NH.qsa('[data-close]').forEach((b) => {
        if (b.id === 'scrim') return; // 遮罩单独绑，避免一次点击跑两遍 onClose
        b.addEventListener('click', () => {
          const box = b.closest('.modal, .drawer');
          if (box && box.classList.contains('drawer')) {
            finish();
            overlay.close('.drawer.on');
            return;
          }
          if (box) {
            // 弹窗只收自己；抽屉的收尾回调不该因为关了个弹窗而触发。
            overlay.close('.modal.on');
            return;
          }
          closeTop();
        });
      });
      const scrim = document.getElementById('scrim');
      if (scrim) scrim.addEventListener('click', closeTop);
      document.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeTop(); });
    },
  };
  NH.overlay = overlay;

  // 抽屉是浮层的一种，保留语义化别名。
  NH.drawer = {
    open: (id) => overlay.open(id),
    close: () => overlay.close('.drawer.on'),
    wire: (opts) => overlay.wire(opts),
  };

  /* ---------------- 只读态 ---------------- */

  // 把抽屉切成只读明细：禁用控件、隐藏保存类按钮、取消改「关闭」。
  // 需要保留可点的按钮加 data-keep（例如复制 cURL）。
  NH.readonly = (id, on) => {
    const dw = document.getElementById(id);
    if (!dw) return;
    dw.classList.toggle('ro', on);
    NH.qsa('input, select, textarea', dw).forEach((el) => { el.disabled = on; });
    NH.qsa('.drawer-body button', dw).forEach((b) => {
      if (b.hasAttribute('data-keep')) return;
      b.disabled = on;
    });
    NH.qsa('.drawer-foot .btn', dw).forEach((b) => {
      if (b.hasAttribute('data-close')) { b.textContent = on ? T('关闭') : T('取消'); return; }
      b.style.display = on ? 'none' : '';
    });
  };

  /* ---------------- 被主控 iframe 嵌入 ---------------- */

  NH.embed = {
    is() { return window.self !== window.top; },
    // 嵌入时侧栏已提供导航，页内不再重复「返回控制台」。
    hideBack() {
      if (!NH.embed.is()) return;
      document.body.classList.add('plg-embed');
      const back = NH.qs('.plg-back');
      if (back) back.remove();
    },
    // 增删改后通知外壳刷新侧栏计数；独立打开时是无副作用的空操作。
    changed() {
      if (!NH.embed.is()) return;
      try { window.parent.postMessage({ type: 'nh:meta-changed' }, location.origin); } catch (_) { /* ignore */ }
    },
  };

  /* ---------------- 路由意图 ---------------- */

  // 主控跳过来时带 ?new=1 / ?edit=<id> / ?view=<id>；读一次即清掉，刷新不重开。
  NH.openFromQuery = (openForm) => {
    const q = new URLSearchParams(location.search);
    if (q.has('edit')) openForm(q.get('edit'));
    else if (q.has('view')) openForm(q.get('view'), true); // 主控制台点行打开只读明细
    else if (q.has('new')) openForm(null);
    if (q.has('edit') || q.has('view') || q.has('new')) {
      history.replaceState(null, '', location.pathname);
    }
  };

  /* ---------------- 语言切换 ---------------- */

  // 复用控制台的 .lang 样式，注入到插件页头部动作区最右端。
  // 词表本身不在本文件：公共词条在 /assets/i18n.provider.js，插件专属词条在各自的 webui/i18n.js。
  NH.langSwitch = (cls) => {
    const cur = typeof window.NH_LANG === 'function' ? window.NH_LANG() : 'zh';
    const btn = (code, label) =>
      `<button type="button" data-lang="${code}" class="${cur === code ? 'on' : ''}" aria-pressed="${cur === code}">${label}</button>`;
    return `<div class="lang${cls ? ' ' + cls : ''}" role="group" aria-label="Language">${btn('zh', '中文')}${btn('en', 'EN')}</div>`;
  };

  // 兼容旧调用点（原 i18n.provider.js 暴露的全局名）。
  window.NH_LANG_SWITCH = NH.langSwitch;

  const mountLang = () => {
    document.addEventListener('click', (e) => {
      const b = e.target.closest('[data-lang]');
      if (b && typeof window.NH_SET_LANG === 'function') window.NH_SET_LANG(b.dataset.lang);
    });
    const acts = document.querySelector('.plg-acts');
    if (!acts || acts.querySelector('.lang')) return;
    const box = document.createElement('div');
    box.className = 'plg-lang';
    box.innerHTML = NH.langSwitch();
    acts.appendChild(box);
    // 嵌在主控 iframe 里时外壳（侧栏上方）已有切换器，页内不重复。
    if (window.self !== window.top) box.style.display = 'none';
  };

  /* ---------------- 插件品牌（图标 + 本地化名称） ---------------- */

  // 顶部徽标与名称统一由公共脚本填充：
  // - 名称来自 /admin/api/providers?lang=，跟随控制台语言，不再由各插件手写中文；
  // - 徽标用插件自带的 <name>.svg（文件名与插件名一致，CI 有校验），失败时退回简称文字。
  // 规则与主控 app.js 的 inlineSvgFrom 一致：解析成内联 <svg>，保留 currentColor 配色，
  // 剔除脚本、foreignObject 与事件属性，避免插件资源往自身页面注入可执行内容。

  const inlineSvg = (text) => {
    let doc;
    try { doc = new DOMParser().parseFromString(text, 'image/svg+xml'); } catch (_) { return ''; }
    if (!doc || doc.querySelector('parsererror')) return '';
    const root = doc.documentElement;
    if (!root || root.nodeName.toLowerCase() !== 'svg') return '';
    const src = doc.querySelector('symbol') || root;
    let viewBox = src.getAttribute('viewBox') || root.getAttribute('viewBox') || '';
    if (!viewBox) {
      const w = parseFloat(src.getAttribute('width') || root.getAttribute('width')) || 0;
      const h = parseFloat(src.getAttribute('height') || root.getAttribute('height')) || 0;
      if (w > 0 && h > 0) viewBox = '0 0 ' + w + ' ' + h;
    }
    if (!viewBox) return '';
    src.querySelectorAll('script, foreignObject').forEach((n) => n.remove());
    src.querySelectorAll('*').forEach((el) => {
      Array.from(el.attributes).forEach((a) => {
        const n = a.name.toLowerCase();
        if (n.startsWith('on') || ((n === 'href' || n === 'xlink:href') && /^\s*javascript:/i.test(a.value))) {
          el.removeAttribute(a.name);
        }
      });
    });
    const PRESENT = ['fill', 'fill-opacity', 'fill-rule', 'stroke', 'stroke-width', 'stroke-opacity', 'stroke-linecap', 'stroke-linejoin', 'stroke-miterlimit', 'clip-rule'];
    const attrs = PRESENT.map((a) => {
      const v = src.getAttribute(a);
      return v === null ? '' : ` ${a}="${NH.esc(v)}"`;
    }).join('');
    const body = Array.from(src.childNodes).map((n) => (n.nodeType === 1 ? n.outerHTML : '')).join('');
    if (!body) return '';
    return `<svg class="i" viewBox="${NH.esc(viewBox)}" aria-hidden="true" focusable="false"${attrs}>${body}</svg>`;
  };

  const mountBrand = async () => {
    if (!NH.provider) return;
    const lang = typeof window.NH_LANG === 'function' ? window.NH_LANG() : 'zh';
    let meta = null;
    try {
      const list = await NH.request('/admin/api/providers?lang=' + encodeURIComponent(lang));
      meta = ((list && list.providers) || []).find((p) => p.name === NH.provider) || null;
    } catch (_) { return; }
    if (!meta) return;

    const name = meta.display_name || meta.name || NH.provider;
    const h1 = NH.qs('.plg-title h1');
    if (h1 && meta.display_name) h1.textContent = meta.display_name;
    if (meta.display_name) document.title = meta.display_name + ' · notify-hub';
    const ver = NH.qs('#plg-ver');
    if (ver && meta.version) ver.textContent = 'v' + meta.version;

    const badge = NH.qs('.plg-title .tbadge');
    if (!badge) return;
    badge.title = name;
    const base = meta.admin_url || ('/admin/providers/' + encodeURIComponent(NH.provider) + '/');
    const url = base.replace(/\/$/, '') + '/' + encodeURIComponent(NH.provider) + '.svg';
    try {
      const res = await fetch(url, { credentials: 'same-origin' });
      const svg = res.ok ? inlineSvg(await res.text()) : '';
      if (svg) {
        badge.className = 'tbadge tbadge--icon';
        badge.innerHTML = svg;
        return;
      }
    } catch (_) { /* 落到文字简称兜底 */ }
    badge.textContent = meta.short_name || name;
  };

  /* ---------------- 查看文档（公共注入） ---------------- */

  // 「新增通道」抽屉右上角的文档入口过去由每个插件的 index.html 各写一份，
  // 复制模板后 href 里的插件名忘改就会跳到别人的文档。这里统一按 NH.provider
  // 生成，并且只在本插件确实带 docs.html（/providers 的 docs 字段）时才出现。
  const mountDocLink = async () => {
    if (!NH.provider) return;
    const head = NH.qs('.drawer-head');
    if (!head || head.querySelector('.btn-doc')) return; // 插件自带时尊重它
    let list;
    try { list = await NH.api('/providers'); } catch (_) { return; }
    const meta = ((list && list.providers) || []).find((p) => p.name === NH.provider);
    if (!meta || !meta.docs) return;
    const link = document.createElement('a');
    link.className = 'btn btn-doc btn-sm';
    link.href = '/#/platforms/' + encodeURIComponent(NH.provider);
    link.target = '_top';
    link.innerHTML = NH.icon('i-book') + '<span>' + NH.esc(T('查看文档')) + '</span>';
    const close = head.querySelector('[data-close]');
    if (close) head.insertBefore(link, close);
    else head.appendChild(link);
  };

  const mountAll = () => { mountLang(); mountDocLink(); mountBrand(); };
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', mountAll);
  } else {
    mountAll();
  }

  /* ---------------- 内嵌时的「查看文档」 ---------------- */
  // 插件的文档链接指向主控的 #/platforms/<name>。在 iframe 里直接跳会整页换掉，
  // 抽屉里没提交的表单全丢；改为请主控开浮层。独立打开时保留链接原行为（target="_top"）。
  if (window.self !== window.top) {
    document.addEventListener('click', (e) => {
      const a = e.target && e.target.closest && e.target.closest('a[href^="/#/platforms"]');
      if (!a) return;
      const m = (a.getAttribute('href') || '').match(/^\/#\/platforms\/([a-z0-9_-]+)$/i);
      if (!m) return;
      try {
        window.parent.postMessage({ type: 'nh:open-doc', name: m[1] }, location.origin);
        e.preventDefault(); // 只有宿主收到了才拦默认跳转
      } catch (_) { /* 退化成 _top 整页跳转 */ }
    }, true);
  }

  window.NH = NH;
})();
