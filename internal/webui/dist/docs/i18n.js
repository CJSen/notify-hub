/* 内嵌文档 UI 词条。中文原文即 key，复用控制台 i18n.js 的 $t 与语言偏好。 */
(function () {
  'use strict';
  if (typeof window.NH_I18N_ADD !== 'function') return;
  window.NH_I18N_ADD({
    '返回控制台': 'Back to console',
    'notify-hub 文档': 'notify-hub Docs',
    '开始': 'Start here',
    '文档首页': 'Docs home',
    '渠道平台': 'Platforms',
    'QQ 机器人': 'QQ Bot',
    '钉钉': 'DingTalk',
    '飞书 Bot': 'Feishu Bot',
    '示例渠道': 'Example channel',
    '邮箱 SMTP': 'Email (SMTP)',
    '渠道文档': 'Platform docs',
    '语言': 'Language',
  });
})();
