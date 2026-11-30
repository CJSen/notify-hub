/* 钉钉 插件页英文词条
 *
 * 中文原文即 key，插值用 {name}，缺英文回退中文。
 * 被多个插件页共用的词条在 /assets/i18n.provider.js，这里只放本插件独有的。
 * 加载顺序见 index.html：本文件在 plugin.js 之后、app.js 之前。
 */
(function () {
  'use strict';

  window.NH_I18N_ADD({
    '纯文本': 'Plain text',
    '一个通道 = 一个群或一个成员': 'One channel = one group or one member',
    '还没有钉钉通道': 'No DingTalk channels yet',
    '走钉钉「企业内部应用机器人」：用 AppKey / AppSecret 换 accessToken，再按 openConversationId 发群、按 userId 发单聊。扫一次码就能把应用建好并拿到 Client ID / Secret——比起在开发者后台逐项复制，省掉「建应用 → 开机器人能力 → 发布」这一串。': 'Uses DingTalk "enterprise internal app bots": exchange AppKey / AppSecret for an accessToken, then post to groups by openConversationId or to individuals by userId. One QR scan creates the app and hands back Client ID / Secret, skipping the whole "create app → enable bot → publish" chain in the developer console.',
    '投递记录、失败原因与重试都在控制台的「投递日志」里查看。invalid.openConversationId 表示群 id 不对，staffId.notExisted 表示 userId 不在应用可见范围内。': 'Delivery records, failures and retries live in the console delivery log. invalid.openConversationId means a wrong group id; staffId.notExisted means the userId is outside the app\'s visible scope.',
    '扫一次码就能把应用建好并拿到凭证；也可以手填。凭证只用来换 token，不会随消息发出。': 'One QR scan creates the app and returns the credentials; typing them works too. Credentials are only used to fetch a token and never travel with messages.',
    '自动发现': 'Auto-detect',
    '应用机器人默认与 AppKey 相同；在应用后台「消息推送」另建的机器人才需要单独填。': 'The app bot defaults to the AppKey; only bots created separately under "Message push" need their own value.',
    '消息格式': 'Message format',
    '钉钉机器人侧约 20 条/分，只能调低。': 'DingTalk bot rate is about 20 msg/min; you can only lower it.',
    '自动发现群会话 ID': 'Auto-detect group conversation ID',
    '不用复制粘贴：在群里 @ 机器人一句，这里会把群 ID 和群名捡回来。': 'No copy-paste needed: @mention the bot in the group and the group ID and name come back here.',
    '把机器人加进目标群：群设置 → 智能群助手 → 添加机器人': 'Add the bot to the target group: group settings → smart group assistant → add bot',
    '在群里 @机器人 随便发一句话': '@mention the bot in the group with any message',
    '识别到群后自动填进表单，点「保存通道」即可': 'Once detected it fills the form — just click "Save channel"',
    '重新监听': 'Listen again',
    '群聊：消息发到指定群，需要机器人已装进该群。': 'Group: message goes to a specific group; the bot must be installed there.',
    '单聊：消息发到某个成员的机器人会话，需要应用对该成员可见。': 'Direct: message goes to a member\'s bot chat; the app must be visible to that member.',
    'Markdown 会保留标题与格式；裸链接会被识别成可点链接。': 'Markdown keeps headings and formatting; bare links become clickable.',
    '纯文本原样发送，不会解释任何 Markdown 语法。': 'Plain text is sent as-is; Markdown syntax is not interpreted.',
    '成员 userId：钉钉管理后台「通讯录 → 成员详情」可查看；若扫码创建时钉钉回传了扫码人身份，这里会自动填好。': 'Member userId: visible in the DingTalk admin console under "Contacts → member details". If DingTalk returned the scanner identity when creating the app, it is filled in automatically.',
    '群会话 ID：点右侧「自动发现」，在群里 @ 机器人一句就能捡回来；也可用建群接口的返回值。机器人需已装进该群。': 'Group conversation ID: click "Auto-detect" on the right and @mention the bot in the group; the create-group API response works too. The bot must already be in that group.',
    '也可以扫码自动创建：手机钉钉扫一下并确认，Client ID / Secret 会一起填好。检测只验证凭证能否换到 accessToken。': 'You can also scan to create it: confirm in mobile DingTalk and Client ID / Secret are filled in. "Check" only verifies that the credentials can fetch an accessToken.',
    '请填写 openConversationId（创建企业内部群接口的返回值）': 'Enter openConversationId (returned by the create-group API)',
    '请填写 userId（通讯录 → 成员详情可查看）': 'Enter the userId (contacts → member details)',
    '请填写 AppKey（Client ID）': 'Enter AppKey (Client ID)',
    '请填写 AppSecret（Client Secret）': 'Enter AppSecret (Client Secret)',
    '请先填写 AppKey': 'Fill in AppKey first',
    'notify-hub 测试消息 · 钉钉机器人 · {time}': 'notify-hub test message · DingTalk bot · {time}',
    '已送达，请到钉钉确认': 'Delivered — check DingTalk',
    '已扫码，请在手机上确认创建': 'Scanned — confirm the creation on your phone',
    '正在创建应用…': 'Creating the app…',
    '用手机钉钉扫码并在手机上确认：钉钉会以你的身份把应用建好，Client ID / Secret 自动填回表单。': 'Scan with mobile DingTalk and confirm: the app is created under your identity and Client ID / Secret are filled into the form.',
    '二维码 15 分钟内有效；扫完请在手机上点「确认创建」。': 'The QR code is valid for 15 minutes; tap "Confirm creation" on your phone after scanning.',
    '正在向钉钉申请二维码…': 'Requesting a QR code from DingTalk…',
    '请用手机钉钉扫码并在手机上确认': 'Scan with mobile DingTalk and confirm',
    '二维码 {n} 分钟内有效；扫完请在手机上确认创建。': 'The QR code is valid for {n} minutes; confirm the creation on your phone after scanning.',
    '单聊目标已填好，保存即可发': 'the direct target is filled in — save and send',
    '补上接收目标就能发': 'add a target and it can send',
    '已为「{name}」创建应用，{tail}': 'Created the app for "{name}" — {tail}',
    '应用已就绪，{tail}': 'App ready — {tail}',
    '正在连接钉钉…': 'Connecting to DingTalk…',
    '正在监听群消息': 'Listening for group messages',
    '最多等 {n} 秒；先在群里 @ 机器人一句。': 'Waiting up to {n}s; @mention the bot in the group first.',
    '没有拿到群会话 ID': 'No group conversation ID received',
    '已识别群「{name}」，保存后消息就发到这里。': 'Group "{name}" detected — messages go here after saving.',
    '已识别群「{name}」': 'Detected group "{name}"',
    '已填入群会话 ID': 'Group conversation ID filled in',
    '二维码 15 分钟内有效。': 'The QR code is valid for 15 minutes.',
    '最多等 150 秒。': 'Waiting up to 150s.',
    '用手机钉钉扫码并在手机上确认，凭证会自动填好。': 'Scan with mobile DingTalk and confirm on the phone; credentials are filled in automatically.'
  });
})();
