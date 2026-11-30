/* 示例渠道 插件页英文词条
 *
 * 中文原文即 key，插值用 {name}，缺英文回退中文。
 * 被多个插件页共用的词条在 /assets/i18n.provider.js，这里只放本插件独有的。
 * 加载顺序见 index.html：本文件在 plugin.js 之后、app.js 之前。
 */
(function () {
  'use strict';

  window.NH_I18N_ADD({
    '请填写 webhook_url': 'Enter webhook_url',
    '请先填写 webhook_url': 'Fill in webhook_url first',
    '最小通道模板：把消息以 JSON POST 到任意 HTTP 端点。这个页面同时是「插件自带 WebUI」的最小样例。': 'The smallest channel template: POST the message as JSON to any HTTP endpoint. This page is also the minimal sample of a plugin-owned WebUI.',
    '一个通道 = 一个 webhook 地址': 'One channel = one webhook URL',
    '保存前会做一次参数校验，点「检测」可先确认地址可达。': 'Parameters are validated before saving; click "Check" to confirm the URL is reachable first.',
    '模板默认 20 条/分，只能调低。': 'The template defaults to 20 req/min; you can only lower it.',
    '接收方需接受 POST application/json。': 'The receiver must accept POST application/json.',
    'notify-hub 测试消息 · 示例渠道 · {time}': 'notify-hub test message · demo channel · {time}',
    '测试': 'Test',
    '还没有通道，点右上角「新增通道」': 'No channels yet — click "New channel" at the top right',
    '投递记录、失败原因与重试都在控制台的「投递日志」里查看。': 'Delivery records, failures and retries live in the console delivery log.',
    '{n} 个通道': '{n} channels',
    '探测中…': 'Probing…',
    '可连接 · HTTP {status} · {ms}ms': 'Reachable · HTTP {status} · {ms}ms',
    '可选，Bearer <token>': 'optional, Bearer <token>'
  });
})();
