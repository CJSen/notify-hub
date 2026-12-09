/* 内嵌文档 UI 词条。中文原文即 key，复用控制台 i18n.js 的 $t 与语言偏好。
 *
 * 平台名不在这里：文档随插件走，侧栏与首页卡片取 /admin/api/providers 的
 * display_name / description（后端已按 ?lang= 本地化），手写词条只会漂移。
 */
(function () {
  'use strict';
  if (typeof window.NH_I18N_ADD !== 'function') return;
  window.NH_I18N_ADD({
    '返回控制台': 'Back to console',
    'notify-hub 文档': 'notify-hub Docs',
    '开始': 'Start here',
    '文档首页': 'Docs home',
    '渠道平台': 'Platforms',
    '渠道文档': 'Platform docs',
    '语言': 'Language',
    '没有找到可用的平台文档。': 'No platform docs available.',
  });
})();
