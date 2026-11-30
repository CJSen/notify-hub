/* QQ 机器人 插件页英文词条
 *
 * 中文原文即 key，插值用 {name}，缺英文回退中文。
 * 被多个插件页共用的词条在 /assets/i18n.provider.js，这里只放本插件独有的。
 * 加载顺序见 index.html：本文件在 plugin.js 之后、app.js 之前。
 */
(function () {
  'use strict';

  window.NH_I18N_ADD({
    '一个通道 = 某个群里的一个机器人': 'One channel = one bot in one group',
    'QQ 官方机器人的群聊 / 单聊通道。凭证用 AES-256-GCM 加密存储，保存后不可回读；扫码创建机器人会自动回填 AppID 与 AppSecret。': 'Group and direct channels for the official QQ bot. Credentials are stored with AES-256-GCM and cannot be read back; scanning the QR code creates a bot and fills in AppID / AppSecret.',
    '绑定步骤：① 扫码创建机器人（或手填 AppID / AppSecret）；② 选择群聊或单聊；③ 点「获取 openid」，按提示在手机 QQ 里 @机器人 或私聊发一句话；④ 保存通道并测试。': '<b>Setup:</b> ① create a bot by scanning the QR code (or type AppID / AppSecret); ② pick group or direct; ③ click "Fetch openid" and follow the prompt to @mention the bot or DM it in mobile QQ; ④ save the channel and test.',
    '点右侧「获取 openid」，在手机 QQ 里私聊机器人发一句话即可自动填入。': 'Click "Fetch openid" on the right, then DM the bot in mobile QQ — the id fills in automatically.',
    '点右侧「获取 openid」，在群里 @机器人 发一句话即可自动填入。': 'Click "Fetch openid" on the right, then @mention the bot in the group — the id fills in automatically.',
    '还没有 QQ 通道': 'No QQ channels yet',
    '新增 QQ 通道': 'New QQ channel',
    '保存前会自动校验必填参数；AppSecret 留空表示不修改。': 'Required fields are validated before saving; leave AppSecret empty to keep it.',
    '机器人已创建，AppID / AppSecret 已回填。请先选择单聊或群聊，再点「获取 openid」，按弹窗提示发一句话即可完成绑定。': '<b>Bot created — AppID / AppSecret filled in.</b> Pick <b>Direct</b> or <b>Group</b>, then click "Fetch openid" and follow the dialog to finish binding.',
    '扫码创建机器人': 'Create bot by QR code',
    '手机 QQ 扫码可自动创建机器人，并回填 AppID / AppSecret。': 'Scan with mobile QQ to create a bot and fill in AppID / AppSecret automatically.',
    '显示 AppSecret': 'Show AppSecret',
    '隐藏 AppSecret': 'Hide AppSecret',
    'AES-256-GCM 加密存储，保存后不可回读。': 'Stored with AES-256-GCM; it cannot be read back after saving.',
    '用户 openid': 'User openid',
    '群 openid': 'Group openid',
    '获取 openid': 'Fetch openid',
    '机器人需已被拉入群 / 已加好友；也可直接从 QQ 侧复制粘贴。': 'The bot must be in the group or added as a friend; you can also copy it from QQ directly.',
    '平台上限 {n} 条/分，只能调低。': 'The platform caps at {n} msg/min; you can only lower it.',
    '请填写 AppID': 'Enter AppID',
    '请填写 AppSecret': 'Enter AppSecret',
    '请填写 openid': 'Enter the openid',
    '请先填写 AppID': 'Fill in AppID first',
    '机器人已创建，AppID / AppSecret 已回填。': 'Bot created — AppID / AppSecret filled in. ',
    '下一步：在群里 @机器人 发一句话': 'Next: @mention the bot in the group',
    '下一步：私聊机器人发一句话': 'Next: send the bot a direct message',
    '请先把机器人拉进群，然后在群里 @机器人 发一句话。': 'Add the bot to the group first, then @mention it there.',
    '请在手机 QQ 里打开与机器人的对话，随便发一句话。': 'Open the chat with the bot in mobile QQ and send any message.',
    '正在让机器人上线…': 'Bringing the bot online…',
    '聊天机器人需要有一条网关连接才算「在线」，手机端从「连接中」变成「已连接服务」后会自动跳到对话。': 'A chat bot only counts as online while it holds a gateway connection; once the mobile app switches from "connecting" to "service connected" it jumps to the chat.',
    '拿到 openid 后会自动填入表单，临时连接随即关闭；120 秒内没有消息会自动结束。': 'The openid is filled into the form as soon as it arrives and the temporary connection closes; with no message within 120s it ends by itself.',
    '正在连接 QQ 网关…': 'Connecting to the QQ gateway…',
    '连接已就绪，等待群消息…（需要 @机器人，普通聊天不会上报）': 'Connection ready, waiting for a group message… (@mention required; ordinary chat is not reported)',
    '连接已就绪，等待私聊消息…': 'Connection ready, waiting for a direct message…',
    '已连接，等待群消息…（需要 @机器人，普通聊天不会上报）': 'Connected, waiting for a group message… (@mention required; ordinary chat is not reported)',
    '已连接，等待私聊消息…': 'Connected, waiting for a direct message…',
    '已连接，等待消息…': 'Connected, waiting for a message…',
    '获取失败': 'Failed',
    '等待超时': 'Timed out',
    '120 秒内没有收到消息，临时连接已关闭。': 'No message within 120s; the temporary connection was closed.',
    '若刚完成扫码，AppID / AppSecret 已回填，可以先保存通道，之后再点「获取 openid」补 openid。': 'If you just scanned the QR code, AppID / AppSecret are already filled in — save the channel now and click "Fetch openid" later to fill the openid.',
    '已取消': 'Canceled',
    '临时连接已关闭。': 'The temporary connection was closed.',
    '请检查 AppID / AppSecret 与事件订阅权限': 'Check AppID / AppSecret and the event subscription permissions',
    '若提示无法访问网关，通常是服务器出网或 QQ 开放平台 IP 白名单的问题；凭据本身已回填，不影响保存通道。': 'If the gateway is unreachable, it is usually outbound networking or the QQ open platform IP allowlist. The credentials are already filled in, so saving still works.',
    '已获取 openid，记得保存通道': 'openid fetched — remember to save the channel',
    '未拿到 openid，请重新获取': 'No openid received — please retry',
    '请用手机 QQ 扫码并确认授权': 'Scan with mobile QQ and approve the authorization',
    '已回填，可留空表示不修改': 'Filled in — leave empty to keep',
    '机器人已创建，AppID / AppSecret 已回填。请选择群聊或单聊，再点「获取 openid」': 'Bot created — AppID / AppSecret filled in. Choose group or direct, then click "Fetch openid"',
    '二维码已过期': 'QR code expired',
    '等待手机端确认…': 'Waiting for confirmation on your phone…',
    '重新获取': 'Retry',
    '正在等待消息…': 'Waiting for a message…',
    '请私聊机器人发一句话；或在群里 @机器人 发一句话。': 'Send the bot a direct message, or @mention it in the group.',
    '用手机 QQ 扫码并按提示完成创建与授权，成功后自动回填 AppID 与 AppSecret。': 'Scan with mobile QQ and follow the prompts to create and authorize; AppID and AppSecret are filled in automatically.',
    '二维码 10 分钟内有效，过期后可点「重新获取」。': 'The QR code is valid for 10 minutes; click "Retry" after it expires.'
  });
})();
