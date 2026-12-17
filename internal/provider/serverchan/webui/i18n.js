/* Server酱 插件页英文词条
 *
 * 中文原文即 key，插值用 {name}，缺英文回退中文。
 * 被多个插件页共用的词条在 /assets/i18n.provider.js，这里只放本插件独有的。
 * 加载顺序见 index.html：本文件在 plugin.js 之后、app.js 之前。
 */
(function () {
  'use strict';

  window.NH_I18N_ADD({
    'Server酱推送通道：一个通道 = 一个 SendKey（+ 可选摘要、标签与通道）。SendKey 加密存储，保存后不可回读，可用「试发一条」直接验证。': 'ServerChan push channels: one channel = one SendKey (plus optional short summary, tags and channel). The SendKey is stored encrypted and never read back; use "Send a test" to verify it directly.',
    '一个通道 = 一个 SendKey': 'One channel = one SendKey',
    '摘要 / 标签': 'Summary / tags',
    '<b>版本自动识别：</b>SendKey 以 sctp 开头是 Server酱³（sctp{uid}t…，推到 Server酱 App）；以 scx- 开头是 Server酱 Max（scx-{uid}-…，区分大小写）；以 SCT 开头是 Server酱 Turbo（推到微信等通道）。三种 Key 不通用，也无需手填接口地址。免费版每天 5 条、每分钟最多 50 条。': '<b>Version auto-detected:</b> a SendKey starting with sctp is ServerChan³ (sctp{uid}t…, pushes to the ServerChan app); one starting with scx- is ServerChan Max (scx-{uid}-…, case-sensitive); one starting with SCT is ServerChan Turbo (pushes to WeChat and other channels). The three key types are not interchangeable, and no endpoint needs to be filled in. The free tier allows 5 messages per day and at most 50 per minute.',
    '还没有 Server酱通道': 'No ServerChan channels yet',
    '新增 Server酱通道': 'New ServerChan channel',
    '保存前会自动校验必填参数；SendKey 留空表示不修改。': 'Required fields are validated before saving; leave SendKey empty to keep the stored one.',
    'Server酱³ 以 sctp 开头，Server酱 Max 以 scx- 开头（区分大小写），Turbo 以 SCT 开头，按前缀自动识别接口。密钥不回填明文：保存后再编辑时留空表示不修改。': 'ServerChan³ keys start with sctp, ServerChan Max keys with scx- (case-sensitive) and Turbo keys with SCT; the endpoint is picked from the prefix. Secrets are never echoed back: leave the field empty when editing to keep the current one.',
    '摘要（可选）': 'Summary (optional)',
    '显示在通知卡片里的简短摘要': 'Short summary shown on the notification card',
    '消息卡片摘要（short）；正文是较长的 Markdown 时尤其有用。': 'Card summary (short); especially useful when the body is a longer Markdown text.',
    '标签（可选）': 'Tags (optional)',
    '如 告警|日报': 'e.g. alerts|daily',
    '仅 Server酱³ 与 Server酱 Max 生效；多个标签用 | 分隔。': 'Only applies to ServerChan³ and ServerChan Max; separate multiple tags with |.',
    '抄送 openid（可选）': 'Carbon-copy openid (optional)',
    '多个用逗号或 | 分隔': 'Separate multiple values with commas or |',
    '仅 Server酱 Turbo 生效；抄送给指定 openid（仅企业微信应用消息与测试号通道），多个用逗号或 | 分隔。': 'Only applies to ServerChan Turbo; carbon-copy to the given openids (WeCom app messages and test-account channels only). Separate multiple values with commas or |.',
    '隐藏调用 IP': 'Hide caller IP',
    '仅 Turbo': 'Turbo only',
    '发送时隐藏调用 IP（noip=1）': 'Hide caller IP when sending (noip=1)',
    '仅 Server酱 Turbo 生效；开启后请求附带 noip=1。': 'Only applies to ServerChan Turbo; when enabled the request carries noip=1.',
    '消息通道（可选）': 'Message channel (optional)',
    '如 9': 'e.g. 9',
    '仅 Server酱 Turbo 生效；如测试号 / 企业微信通道编号，多个用 | 分隔，留空用默认通道。': 'Only applies to ServerChan Turbo; e.g. a test account / WeCom channel number. Separate multiple values with |; leave empty for the default channel.',
    '平台约 50 条/分，免费版每天 5 条；本地默认 20 条/分，只能调低。': 'The platform allows about 50 msg/min and the free tier 5 per day; the local default is 20 msg/min and can only be lowered.',
    '显示 SendKey': 'Show SendKey',
    '隐藏 SendKey': 'Hide SendKey',
    '请填写 SendKey': 'Enter SendKey',
    '请先填写 SendKey': 'Fill in SendKey first',
    'notify-hub 测试消息 · Server酱 · {time}': 'notify-hub test message · ServerChan · {time}'
  });
})();
