/* Slack 插件页英文词条
 *
 * 中文原文即 key，插值用 {name}，缺英文回退中文。
 * 被多个插件页共用的词条在 /assets/i18n.provider.js，这里只放本插件独有的。
 * 加载顺序见 index.html：本文件在 plugin.js 之后、app.js 之前。
 */
(function () {
  'use strict';

  window.NH_I18N_ADD({
    '方式': 'Mode',
    '目标': 'Target',
    '一个通道 = 一个凭据 + 一个频道': 'One channel = one credential + one channel',
    'Slack 通知通道，支持两种投递方式：机器人 Token（chat.postMessage，可发到任意已邀请的频道）与 Incoming Webhook（地址即凭据，零配置最省事）。Token 与 Webhook 地址都用 AES-256-GCM 加密存储，保存后不可回读。': 'Slack channels with two delivery modes: <b>Bot Token</b> (chat.postMessage, works with any channel the bot joined) and <b>Incoming Webhook</b> (the URL is the credential, zero setup). Both are stored with AES-256-GCM and cannot be read back.',
    '两种方式的区别：机器人 Token 需要在 Slack 应用里加 chat:write 权限并安装到工作区，且要先把机器人邀请进目标频道（/invite @机器人）；Incoming Webhook 在「Incoming Webhooks」页开启后直接绑定一个频道，只能发到那个频道，但不需要邀请。': '<b>How they differ:</b> the bot token needs the <span class="mono" style="font-size:11px">chat:write</span> scope, an install into the workspace, and the bot invited to the target channel (<span class="mono" style="font-size:11px">/invite @bot</span>). An Incoming Webhook binds to one channel when created and <b>can only post there</b>, but needs no invite.',
    '保存前会自动校验必填参数；密钥留空表示不修改。': 'Required fields are validated before saving; leave the secret empty to keep it.',
    '投递方式': 'Delivery mode',
    '机器人 Token（chat.postMessage）': 'Bot Token (chat.postMessage)',
    'Incoming Webhook（地址即凭据）': 'Incoming Webhook (URL is the credential)',
    '切换后会显示对应的凭据字段；两种方式的密钥独立保存。': 'Switching shows the matching credential fields; the two modes keep separate secrets.',
    '在 Slack 应用「OAuth & Permissions」→ Bot Token Scopes 里至少勾 chat:write（发消息）；点「获取」读频道列表还需 channels:read + groups:read，列私聊再加 im:read / mpim:read。改完 scope 必须点「Reinstall to Workspace」，Token 才会带上新权限。': 'In the Slack app under "OAuth & Permissions" → Bot Token Scopes, tick at least <span class="mono" style="font-size:10.5px">chat:write</span> to post. Listing channels via "Fetch" also needs <span class="mono" style="font-size:10.5px">channels:read</span> + <span class="mono" style="font-size:10.5px">groups:read</span>; DMs add <span class="mono" style="font-size:10.5px">im:read</span> / <span class="mono" style="font-size:10.5px">mpim:read</span>. <b>After changing scopes you must click "Reinstall to Workspace" for the token to carry them.</b>',
    '频道 / 用户 ID': 'Channel / user ID',
    '频道：右键频道 →「复制链接」，/archives/C0123ABCD 末段即 ID；也可填 #general。私聊：填对方的用户 ID（U…，点用户头像 →「复制成员 ID」），机器人会先建私聊再发，对方没跟机器人说过话也能收到；需 im:write 权限，并到 Slack 应用 App Home → Show Tabs 打开 Messages Tab。': 'Channel: right-click → "Copy link"; the last segment of <span class="mono" style="font-size:10.5px">/archives/C0123ABCD</span> is the ID. <span class="mono" style="font-size:10.5px">#general</span> also works. <b>DM</b>: use the peer\'s <b>user ID</b> (<span class="mono" style="font-size:10.5px">U…</span>, from the profile → "Copy member ID"); the bot opens the DM first, so it reaches people who never messaged it. Requires <span class="mono" style="font-size:10.5px">im:write</span> and the Messages Tab enabled under <b>App Home → Show Tabs</b>.',
    'Slack 应用 →「Incoming Webhooks」→ Add New Webhook to Workspace，选好频道后复制地址。地址即凭据，拿到就能往该频道发消息，请勿外泄。': 'In the Slack app → "Incoming Webhooks" → Add New Webhook to Workspace, pick a channel and copy the URL. The URL is the credential — anyone holding it can post to that channel, so keep it private.',
    '单条上限 3900 字符，超出自动截断并在投递日志里标记「已截断」。': 'One message is capped at 3900 characters; longer text is truncated and marked as such in the delivery log.',
    '列表里是机器人可见的频道与私聊，已加入的排前面。想给自己或同事发私聊，点列表底部的 找人——选中后填的是对方的用户 ID（需要 users:read，不加也能直接手填）。机器人不在目标频道时发送会报 not_in_channel——先在频道里 /invite @机器人，或改用 Incoming Webhook。': 'Visible channels and DMs are listed, <b>joined ones first</b>. To DM yourself or a colleague, click <b>Find people</b> at the bottom — it fills in their user ID (needs <span class="mono" style="font-size:11px">users:read</span>; typing the ID works without it). If the bot is not in the channel, sending fails with <span class="mono" style="font-size:11px">not_in_channel</span> — <span class="mono" style="font-size:11px">/invite @bot</span> in that channel, or switch to an Incoming Webhook.',
    '已配置': 'Configured',
    '还没有 Slack 通道': 'No Slack channels yet',
    '新增 Slack 通道': 'New Slack channel',
    'Slack 约 {n} 条/分/频道，只能调低。': 'Slack allows about {n} msg/min/channel; you can only lower it.',
    '请填写频道': 'Enter the channel',
    '请先填写频道': 'Fill in the channel first',
    '请填写 Incoming Webhook URL': 'Enter the Incoming Webhook URL',
    '请先填写 Webhook URL': 'Fill in the Webhook URL first',
    '已送达（ts={id}）': 'Delivered (ts={id})',
    '频道数量较多，只列出了前面的部分；其余请手填频道 ID。': 'Many channels — only the first ones are listed; type the remaining channel IDs manually.',
    '没有可列出的频道（可能缺 channels:read）。可以点下面「找人」选自己或同事，也可以直接手填 ID。': 'No channels to list (missing <span class="mono">channels:read</span>?). Click "Find people" below to pick yourself or a colleague, or type the ID directly.',
    '已加入': 'Joined',
    '未加入': 'Not joined',
    '成员 · 点一下填入用户 ID（含你自己）': 'Members · click to fill in the user ID (yourself included)',
    '搜索名字或用户 ID…': 'Search name or user ID…',
    '找人（可直接选自己）': 'Find people (yourself included)',
    '没读到频道或成员：请确认应用已添加 channels:read / users:read 并重新安装，或直接在输入框手填 ID。': 'No channels or members returned: make sure the app has <span class="mono">channels:read</span> / <span class="mono">users:read</span> and was reinstalled, or type the ID directly.',
    '已填入 {name}，记得保存通道': '{name} filled in — remember to save the channel'
  });
})();
