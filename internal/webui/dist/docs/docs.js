/* 内嵌文档侧栏：一处维护目录，各平台页只写正文 */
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
  var box = document.getElementById('doc-nav');
  if (!box) return;
  var here = location.pathname;
  box.innerHTML = NAV.map(function (sec) {
    return '<div class="gt">' + sec.g + '</div>' + sec.items.map(function (it) {
      return '<a href="' + it[0] + '"' + (it[0] === here ? ' class="on"' : '') + '>' + it[1] + '</a>';
    }).join('');
  }).join('');
})();
