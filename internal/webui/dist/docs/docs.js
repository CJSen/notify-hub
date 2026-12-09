/* 内嵌文档侧栏 + 语言同步 + 平台清单。
 * 语言偏好与控制台共用 localStorage.nh_lang：首页切 EN，打开文档即英文；
 * 文档页切语言后返回首页也保持同一选择。正文按 [data-doc-lang] 整块切换。
 *
 * 平台清单不在页面里写死：文档随插件走（<插件>/webui/docs.html），
 * 侧栏与首页卡片一律按 /admin/api/providers 的 admin_ui + docs 生成。
 * 插件目录放一份 docs.html 就自动出现在这里，主仓库不用再维护清单。
 */
(function () {
  'use strict';
  function t(key) { return typeof window.$t === 'function' ? window.$t(key) : key; }
  var isEn = typeof window.NH_LANG === 'function' && window.NH_LANG() === 'en';
  var lang = isEn ? 'en' : 'zh';
  var originalTitle = document.title; // i18n.js 的 DOMContentLoaded 会把标题改成控制台标题，这里恢复
  var here = location.pathname;

  document.documentElement.setAttribute('lang', isEn ? 'en' : 'zh-CN');
  function applyTitle() {
    document.title = (isEn && document.body.dataset.titleEn) ? document.body.dataset.titleEn : originalTitle;
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', applyTitle);
  else applyTitle();

  var switcher = document.getElementById('doc-lang');
  if (switcher) {
    switcher.innerHTML = '<div class="lang" role="group" aria-label="' + t('语言') + '">' +
      '<button type="button" data-lang="zh" class="' + (isEn ? '' : 'on') + '" aria-pressed="' + (!isEn) + '">中文</button>' +
      '<button type="button" data-lang="en" class="' + (isEn ? 'on' : '') + '" aria-pressed="' + isEn + '">EN</button></div>';
    switcher.addEventListener('click', function (e) {
      var btn = e.target.closest('[data-lang]');
      if (btn && typeof window.NH_SET_LANG === 'function') window.NH_SET_LANG(btn.dataset.lang);
    });
  }

  document.querySelectorAll('[data-i18n]').forEach(function (el) { el.textContent = t(el.dataset.i18n); });

  document.querySelectorAll('[data-doc-lang]').forEach(function (el) {
    el.hidden = el.dataset.docLang !== lang;
  });

  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function docHref(name) { return '/docs/platforms/' + encodeURIComponent(name) + '.html'; }

  // 只列「有管理页且带文档」的插件：缺 docs.html 的插件点进去只有 404。
  function loadPlatforms() {
    var url = '/admin/api/providers' + (isEn ? '?lang=en' : '');
    return fetch(url, { credentials: 'same-origin' })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (d) {
        var list = (d && d.data && d.data.providers) || [];
        return list.filter(function (p) { return p.admin_ui && p.docs; })
          .map(function (p) {
            return { href: docHref(p.name), name: p.display_name || p.name, desc: p.description || '' };
          });
      });
  }

  function renderNav(list) {
    var box = document.getElementById('doc-nav');
    if (!box) return;
    // 平台名来自 /admin/api/providers，后端已按 lang 本地化，不能再过 t()。
    var secs = [
      { g: '开始', items: [['/docs/index.html', '文档首页']] },
      { g: '渠道平台', raw: true, items: list.map(function (p) { return [p.href, p.name]; }) },
    ];
    box.innerHTML = secs.map(function (sec) {
      if (!sec.items.length) return ''; // 平台清单还在路上时不留一个空组标题
      return '<div class="gt">' + esc(t(sec.g)) + '</div>' + sec.items.map(function (it) {
        return '<a href="' + esc(it[0]) + '"' + (it[0] === here ? ' class="on"' : '') + '>' +
          esc(sec.raw ? it[1] : t(it[1])) + '</a>';
      }).join('');
    }).join('');
  }

  function renderCards(list) {
    document.querySelectorAll('[data-doc-platforms]').forEach(function (grid) {
      var sec = grid.closest('[data-doc-lang]');
      if (sec && sec.hidden) return; // 只填当前语言那一份，切语言整页重载
      if (!list.length) {
        grid.innerHTML = '<p class="doc-note">' + esc(t('没有找到可用的平台文档。')) + '</p>';
        return;
      }
      grid.innerHTML = list.map(function (p) {
        return '<a class="doc-card" href="' + esc(p.href) + '"><b>' + esc(p.name) + '</b>' +
          '<span>' + esc(p.desc) + '</span></a>';
      }).join('');
    });
  }

  if (document.getElementById('doc-nav') || document.querySelector('[data-doc-platforms]')) {
    renderNav([]);
    loadPlatforms().then(function (list) {
      renderNav(list);
      renderCards(list);
    }).catch(function () {
      renderNav([]);
      renderCards([]);
    });
  }
})();
