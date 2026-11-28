package feishu_bot

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"notifyhub/internal/adapter"
)

// verifyReq 只填凭证即可校验：能换到 tenant_access_token 且能列出会话，
// 说明 App ID / Secret 正确、机器人能力已开、im:chat:readonly 已授予。
type verifyReq struct {
	AppID     string `json:"app_id"`
	AppSecret string `json:"app_secret"`
	ChannelID string `json:"channel_id"`
}

func (p *Plugin) handleVerify(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b verifyReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	appID, secret, err := p.resolveCredential(r.Context(), b.AppID, b.AppSecret, b.ChannelID)
	if err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()

	token, err := p.api.TenantToken(ctx, appID, secret)
	if err != nil {
		kit.Fail(w, http.StatusBadRequest, verifyMessage(err))
		return
	}
	chats, err := p.api.ListChats(ctx, token)
	if err != nil {
		kit.Fail(w, http.StatusForbidden, verifyMessage(err))
		return
	}
	// 机器人档案只是让管理员确认「填的是哪个应用」，取不到不影响凭证本身有效
	// （未开通机器人能力时这个接口会失败，而列表接口仍可用）。
	bot, botErr := p.api.BotInfo(ctx, token)

	msg := "凭证有效，机器人当前在 " + strconv.Itoa(len(chats)) + " 个群中"
	if name := strings.TrimSpace(bot.AppName); name != "" {
		msg = "凭证有效 · 机器人「" + name + "」当前在 " + strconv.Itoa(len(chats)) + " 个群中"
	}
	out := map[string]any{
		"ok":          true,
		"chat_count":  len(chats),
		"message":     msg,
		"bot_name":    bot.AppName,
		"bot_open_id": bot.OpenID,
	}
	if botErr != nil {
		out["bot_hint"] = "未能获取机器人信息：" + verifyMessage(botErr)
	}
	kit.OK(w, out)
}

// verifyMessage 把上游错误翻成管理员能直接照做的文案。
func verifyMessage(err error) string {
	if ae := asAPIError(err); ae != nil {
		switch ae.Code {
		case codeNoPermission:
			return "缺少权限：" + scopeHint(ae.Msg)
		case codeBotDisabled:
			return "应用未开启机器人能力：请在「添加应用能力」中开通「机器人」，并重新发布版本"
		case codeTokenInvalid:
			return "App ID 或 App Secret 不正确（开发者后台「凭证与基础信息」可查看）"
		}
		return ae.Error()
	}
	return "无法连接飞书开放平台：" + err.Error()
}

// scopeHint 从飞书的报错原文里抠出缺的权限名。
//
// 上游原文形如：
//
//	Access denied. One of the following scopes is required: [im:chat:readonly]
//
// 不同接口缺的是不同权限——列群要 im:chat:readonly，列人（contact/v3/scopes）
// 要 contact:scope:readonly——所以文案不能在这里写死一个。
func scopeHint(msg string) string {
	if l := strings.Index(msg, "["); l >= 0 {
		if r := strings.Index(msg[l:], "]"); r > 1 {
			if names := strings.TrimSpace(msg[l+1 : l+r]); names != "" {
				return "请在开发者后台「权限管理」开通 " + names + "，并重新发布版本"
			}
		}
	}
	return "请在开发者后台「权限管理」开通所需权限后重新发布版本"
}

// sendTestReq 用当前表单里的配置直接投递一条。
// 编辑态 AppSecret 留空时从已保存通道取回，避免把密钥回显到前端。
type sendTestReq struct {
	AppID      string `json:"app_id"`
	AppSecret  string `json:"app_secret"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	ChannelID  string `json:"channel_id"`
	Text       string `json:"text"`
}

func (p *Plugin) handleSendTest(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b sendTestReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	appID, secret, err := p.resolveCredential(r.Context(), b.AppID, b.AppSecret, b.ChannelID)
	if err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := map[string]string{
		"app_id": appID, "app_secret": secret,
		"target_type": b.TargetType, "target_id": b.TargetID,
	}
	if err := Validate(ParseConfig(cfg)); err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "notify-hub 测试消息 · 飞书 Bot"
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := p.sender.Send(ctx, cfg, adapter.Message{Content: text})
	target, _ := Receiver(ParseConfig(cfg))
	if err != nil {
		kit.Audit(r.Context(), "webui", "feishu_bot.send.test", p.meta.ChannelType, target, "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": err.Error(), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "feishu_bot.send.test", p.meta.ChannelType, target, "", "ok", r)
	kit.OK(w, map[string]any{
		"ok": true, "message_id": res.PlatformMsgID, "truncated": res.Truncated,
	})
}

// ---- 扫码创建应用 ----
//
// 一次扫码同时带回 app_id / app_secret / open_id。前端拿到后直接回填表单：
// 单聊场景到此为止（保存即可发），群聊场景再接着调 /chats 选群。

func (p *Plugin) handleRegisterStart(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()

	id, qrURL, qrPNG, interval, err := p.reg.Start(ctx)
	if err != nil {
		kit.Fail(w, http.StatusBadGateway, "无法发起扫码创建："+err.Error())
		return
	}
	kit.Audit(r.Context(), "webui", "feishu_bot.register.start", p.meta.ChannelType, "", "", "ok", r)
	kit.OK(w, map[string]any{
		"id": id, "qr_url": qrURL, "qr_png": qrPNG, "interval": interval,
	})
}

func (p *Plugin) handleRegisterGet(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	res, err := p.reg.Get(r.PathValue("id"))
	if err != nil {
		kit.Fail(w, http.StatusNotFound, "扫码任务不存在或已过期")
		return
	}
	// app_secret 一次性回给前端用于填表；它本来就要随保存请求提交，
	// 这里不额外落库、不打日志（审计记的是 app_id，不含密钥）。
	kit.OK(w, map[string]any{
		"status":     res.Status,
		"app_id":     res.AppID,
		"app_secret": res.AppSecret,
		"open_id":    res.OpenID,
		"message":    res.Message,
	})
}

func (p *Plugin) handleRegisterCancel(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	_ = p.reg.Cancel(r.PathValue("id"))
	kit.OK(w, map[string]any{"ok": true})
}

// resolveCredential 取 AppID / Secret：入参优先，缺 Secret 时从已保存通道解密取回。
func (p *Plugin) resolveCredential(ctx context.Context, appID, secret, channelID string) (string, string, error) {
	appID = strings.TrimSpace(appID)
	secret = strings.TrimSpace(secret)
	if secret == "" && strings.TrimSpace(channelID) != "" {
		saved, err := p.channelConfig(ctx, strings.TrimSpace(channelID))
		if err != nil {
			return "", "", errors.New("读取已保存通道失败，请重新填写 App Secret")
		}
		if appID == "" {
			appID = strings.TrimSpace(saved["app_id"])
		}
		secret = strings.TrimSpace(saved["app_secret"])
	}
	if appID == "" || secret == "" {
		return "", "", errors.New("请先填写 App ID 与 App Secret")
	}
	if !strings.HasPrefix(appID, "cli_") {
		return "", "", errors.New("app_id 应以 cli_ 开头（在开发者后台「凭证与基础信息」获取）")
	}
	return appID, secret, nil
}
