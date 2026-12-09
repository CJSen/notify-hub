/* 内嵌文档侧栏 + 语言同步。
 * 语言偏好与控制台共用 localStorage.nh_lang：首页切 EN，打开文档即英文；
 * 文档页切语言后返回首页也保持同一选择。正文按 [data-doc-lang] 整块切换。
 */
(function () {
  'use strict';
  var NAV = [
    { g: '开始', items: [['/docs/index.html', '文档首页']] },
    {
      g: '渠道平台', items: [
        ['/docs/platforms/qq.html', 'QQ 机器人'],
        ['/docs/platforms/telegram.html', 'Telegram'],
        ['/docs/platforms/dingtalk.html', '钉钉'],
        ['/docs/platforms/feishu_bot.html', '飞书 Bot'],
        ['/docs/platforms/discord.html', 'Discord'],
        ['/docs/platforms/slack.html', 'Slack'],
        ['/docs/platforms/email_smtp.html', '邮箱 SMTP'],
        ['/docs/platforms/provider_demo.html', '示例渠道'],
      ],
    },
  ];

  function t(key) { return typeof window.$t === 'function' ? window.$t(key) : key; }
  var isEn = typeof window.NH_LANG === 'function' && window.NH_LANG() === 'en';
  var lang = isEn ? 'en' : 'zh';
  var originalTitle = document.title; // i18n.js 的 DOMContentLoaded 会把标题改成控制台标题，这里恢复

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

  var here = location.pathname;
  var box = document.getElementById('doc-nav');
  if (!box) return;
  box.innerHTML = NAV.map(function (sec) {
    return '<div class="gt">' + t(sec.g) + '</div>' + sec.items.map(function (it) {
      return '<a href="' + it[0] + '"' + (it[0] === here ? ' class="on"' : '') + '>' + t(it[1]) + '</a>';
    }).join('');
  }).join('');
})();
