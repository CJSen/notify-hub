/* Discord 插件页英文词条
 *
 * 中文原文即 key，插值用 {name}，缺英文回退中文。
 * 被多个插件页共用的词条在 /assets/i18n.provider.js，这里只放本插件独有的。
 * 加载顺序见 index.html：本文件在 plugin.js 之后、app.js 之前。
 */
(function () {
  'use strict';

  window.NH_I18N_ADD({
    '还没有 Discord 通道': 'No Discord channels yet',
    '@提及': '@mentions',
    '静音': 'Muted',
    '保留': 'Kept',
    '新增 Discord 通道': 'New Discord channel',
    'Discord 约 {n} 条/分/频道，只能调低。': 'Discord allows about {n} msg/min/channel; you can only lower it.',
    '请填写 channel_id': 'Enter channel_id',
    '请先填写 channel_id': 'Fill in channel_id first',
    '已连接 {who} · 在 {n} 个服务器': 'Connected as {who} · in {n} servers',
    '机器人还没加入任何服务器，或还读不到频道。请先用 OAuth2 邀请链接把机器人拉进服务器，再点「刷新列表」；也可以手填 channel_id。': 'The bot has not joined any server yet, or no channel is visible. Invite it with the OAuth2 link, then click "Reload"; you can also type the channel_id manually.',
    '未分组': 'Ungrouped',
    '已填入 channel_id，记得保存通道': 'channel_id filled in — remember to save the channel',
    '保留 @提及': 'Keep @mentions',
    '关闭时正文里的 @everyone / @here 不会触发提醒（默认）。': 'When off, @everyone / @here in the body will not notify anyone (default).',
    '开发者后台 → 你的应用 → Bot → Reset Token；加密存储，保存后不可回读。': 'Developer portal → your app → Bot → Reset Token. Stored encrypted; it cannot be read back after saving.',
    'Discord 里右键频道 →「复制频道 ID」（需在 设置 → 高级 里开启开发者模式）；私聊填 DM 频道 ID。': 'Right-click a channel in Discord → "Copy Channel ID" (enable Developer Mode in Settings → Advanced). For DMs, use the DM channel ID.',
    'Discord 机器人（Bot Token）通道。Token 用 AES-256-GCM 加密存储，保存后不可回读；保存前可用「检测」验证凭据、用「获取」从机器人可见的频道里直接挑目标。': 'Discord bot (Bot Token) channels. The token is stored with AES-256-GCM and cannot be read back; use "Check" to validate it and "Fetch" to pick a target from channels the bot can see.',
    '准备步骤：在 Discord 开发者后台创建 Application → Bot → Reset Token 得到 Bot Token；在 OAuth2 → URL Generator 勾选 bot 与 Send Messages 权限，用生成的链接把机器人邀请进服务器。私聊需要对方先给机器人发过消息。': '<b>Setup:</b> create an Application in the Discord developer portal → Bot → Reset Token to get the Bot Token. In OAuth2 → URL Generator, tick <span class="mono" style="font-size:11px">bot</span> and <span class="mono" style="font-size:11px">Send Messages</span>, then invite the bot with the generated link. DMs require the other side to message the bot first.',
    '列出机器人所在服务器的文字频道与已建立的私聊。读不到某个服务器通常是机器人缺「管理频道 / 查看频道」权限，可先手填频道 ID。没有想要的？先在 Discord 里把机器人拉进服务器或给机器人发条私信，再点刷新。': 'Text channels of the servers the bot is in, plus existing DMs. <b>If a server is missing</b>, the bot usually lacks "Manage Channels / View Channels"; you can type the channel ID manually. Nothing useful? Invite the bot to a server or DM it first, then reload.',
    '一个通道 = 一个机器人 + 一个频道': 'One channel = one bot + one channel'
  });
})();
