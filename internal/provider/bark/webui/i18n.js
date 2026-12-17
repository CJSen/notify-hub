/* Bark 插件页英文词条
 *
 * 中文原文即 key，插值用 {name}，缺英文回退中文。
 * 被多个插件页共用的词条在 /assets/i18n.provider.js，这里只放本插件独有的。
 * 加载顺序见 index.html：本文件在 plugin.js 之后、app.js 之前。
 */
(function () {
  'use strict';

  window.NH_I18N_ADD({
    'Bark 推送通道：一个通道 = 一个设备 Key（+ 可选分组、铃声与点击跳转）。device_key 加密存储，保存后不可回读，可用「试发一条」直接验证。': 'Bark push channels: one channel = one device key (plus optional group, sound and tap-through URL). The device_key is stored encrypted and never read back; use "Send a test" to verify it directly.',
    '一个通道 = 一个设备 Key': 'One channel = one device key',
    '设备分组': 'Device / group',
    '<b>device_key 从哪来：</b>在 iPhone 打开 Bark App，复制首页的推送地址（形如 https://api.day.app/你的Key/），最后一段就是 device_key。官方服务无需改地址；自建 bark-server 把服务根地址填到「服务器地址」。卸载重装 App 后 Key 会变化，需要重新复制。': '<b>Where to get device_key:</b> open the Bark app on your iPhone and copy the push URL from its home screen (shaped like https://api.day.app/yourKey/); the last segment is the device_key. Nothing to change for the official server; for a self-hosted bark-server put its root URL in "Server URL". Reinstalling the app changes the key, so copy it again.',
    '还没有 Bark 通道': 'No Bark channels yet',
    '新增 Bark 通道': 'New Bark channel',
    '保存前会自动校验必填参数；device_key 留空表示不修改。': 'Required fields are validated before saving; leave device_key empty to keep the stored one.',
    '从 Bark App 推送地址复制': 'Copy from the Bark app push URL',
    '服务器地址（可选）': 'Server URL (optional)',
    '官方服务保持默认 https://api.day.app；自建 bark-server 填根地址（也接受完整的 /push 地址）。': 'Keep the default https://api.day.app for the official service; for a self-hosted bark-server enter its root URL (a full /push URL also works).',
    '通知分组（可选）': 'Notification group (optional)',
    '如 ci、alerts': 'e.g. ci, alerts',
    '同组通知在通知中心折叠在一起；留空不分组。': 'Notifications in the same group stack together in Notification Center; leave empty for no group.',
    '铃声（可选）': 'Sound (optional)',
    '如 bell、minuet': 'e.g. bell, minuet',
    'Bark 内置铃声名或自定义铃声文件名；留空用默认铃声。': 'A built-in Bark sound name or custom sound filename; leave empty for the default sound.',
    '通知级别': 'Notification level',
    '默认': 'Default',
    '时效性': 'Time sensitive',
    '静默': 'Passive',
    '重要警告': 'Critical',
    '时效性与重要警告更容易突破专注模式；默认即可。': 'Time sensitive and critical break through Focus more easily; Default is fine for most cases.',
    '点击跳转 URL（可选）': 'Tap-through URL (optional)',
    '消息自带 link 时优先用消息里的链接。': 'When a message carries a link, that link takes precedence.',
    'Bark 官方无明确频控，本地默认 60 条/分，只能调低。': 'Bark publishes no hard rate limit; the local default is 60 msg/min and can only be lowered.',
    'Bark 官方无明确频控，本地默认 {n} 条/分，只能调低。': 'Bark publishes no hard rate limit; the local default is {n} msg/min and can only be lowered.',
    '显示 Device Key': 'Show Device Key',
    '隐藏 Device Key': 'Hide Device Key',
    '请填写 device_key': 'Enter device_key',
    '请先填写 device_key': 'Fill in device_key first',
    'notify-hub 测试消息 · Bark · {time}': 'notify-hub test message · Bark · {time}'
  });
})();
