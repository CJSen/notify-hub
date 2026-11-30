/* Telegram 插件页英文词条
 *
 * 中文原文即 key，插值用 {name}，缺英文回退中文。
 * 被多个插件页共用的词条在 /assets/i18n.provider.js，这里只放本插件独有的。
 * 加载顺序见 index.html：本文件在 plugin.js 之后、app.js 之前。
 */
(function () {
  'use strict';

  window.NH_I18N_ADD({
    '私聊 · user id': 'DM · user id',
    '群组': 'Group',
    '超级群': 'Supergroup',
    '还没有 Telegram 通道': 'No Telegram channels yet',
    '一个通道 = 一个机器人 + 一个会话': 'One channel = one bot + one chat',
    '话题': 'Topic',
    'Telegram 机器人（Bot API）通道。Bot Token 用 AES-256-GCM 加密存储，保存后不可回读；发送前可用页面里的「检测」与「试发」直接验证。': 'Telegram bot (Bot API) channels. The token is stored with AES-256-GCM and cannot be read back; use "Check" and "Send a test" to validate it before going live.',
    '取 chat_id 最快的办法：在 Telegram 里给机器人发一句话（群/频道则把机器人拉进去发一条），回到这里点「获取 chat_id」，列表里选中即可。机器人设置过 webhook 时 Telegram 不允许拉取更新，手动填 chat_id 也可以。': '<b>The fastest way to get a chat_id:</b> message the bot in Telegram (for groups/channels, add the bot and post once), then click "Fetch" here and pick from the list. If the bot has a webhook set, Telegram refuses getUpdates — typing the chat_id manually works too.',
    '新增 Telegram 通道': 'New Telegram channel',
    '在 Telegram 搜索 @BotFather 创建机器人后获取；加密存储，保存后不可回读。': 'Create a bot via <span class="mono" style="font-size:10.5px">@BotFather</span> in Telegram to get the token. Stored encrypted; it cannot be read back after saving.',
    '从最近的会话里选择': 'Pick from recent chats',
    '私聊填对方 user id（纯数字、正数，如 777888）；群/频道填负数；公开频道可用 @username。对方必须先给机器人发过消息。': 'For DMs use the user id (positive integer, e.g. 777888); groups/channels use a negative id; public channels accept @username. The other side must have messaged the bot first.',
    '话题 ID（可选）': 'Topic ID (optional)',
    '群组开启了「话题」时填 message_thread_id，留空表示发到主话题。': 'For a group with Topics enabled, set message_thread_id; empty posts to the main topic.',
    '平台约 {n} 条/分/会话，只能调低。': 'The platform allows about {n} msg/min/chat; you can only lower it.',
    '关闭链接预览': 'Disable link previews',
    '开启后消息里的链接不会展开成大卡片。': 'When on, links in the message do not expand into a large card.',
    '选择会话': 'Choose a chat',
    '列出机器人最近收到的消息所在的会话。私聊的 id 是对方的 user id（纯数字、正数）；群/频道是负数。没有想要的？先在 Telegram 里给机器人发一句话再点刷新。': 'Chats the bot recently received messages in. <b>DMs</b> use the peer user id (positive integer); <b>groups/channels</b> are negative. Nothing useful? Message the bot in Telegram, then reload.',
    '请填写 chat_id': 'Enter chat_id',
    '请先填写 chat_id': 'Fill in chat_id first',
    '已连接 @{name}': 'Connected as @{name}',
    '已填入 chat_id，记得保存通道': 'chat_id filled in — remember to save the channel',
    '还没有收到过消息。请先在 Telegram 里给机器人发一句话（群/频道则把机器人拉进去发一条），再点「刷新列表」。': 'No messages received yet. Message the bot in Telegram first (or post once in the group/channel it was added to), then click "Reload".'
  });
})();
