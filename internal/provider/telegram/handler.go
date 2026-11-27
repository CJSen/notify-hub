package telegram

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"notifyhub/internal/adapter"
	"notifyhub/internal/store"
)

// 平台专属管理接口：检测 Bot、拉取 chat_id、未保存前试发。
// Bot Token 只用于本次调用，绝不写日志、绝不回显。

type tokenReq struct {
	BotToken  string `json:"bot_token"`
	ChannelID string `json:"channel_id"`
}

// POST /bot/check → 调 getMe，确认 token 有效并回显机器人身份。
func (p *Plugin) handleBotCheck(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b tokenReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	token, ok := p.resolveToken(r.Context(), b.BotToken, strings.TrimSpace(b.ChannelID))
	if !ok {
		kit.Fail(w, http.StatusBadRequest, "请先填写 Bot Token")
		return
	}
	info, err := newClient(p.env, token).getMe(r.Context())
	if err != nil {
		kit.Fail(w, statusOf(err), "Bot Token 校验失败："+err.Error())
		return
	}
	kit.Audit(r.Context(), "webui", "telegram.bot.check", "telegram_bot", "", "", "", r)
	kit.OK(w, map[string]any{
		"id": info.ID, "username": info.Username, "name": info.FirstName, "is_bot": info.IsBot,
	})
}

// POST /chats → 读取最近的 update，列出可与机器人对话的会话（用户先发一句话）。
func (p *Plugin) handleChats(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b tokenReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	token, ok := p.resolveToken(r.Context(), b.BotToken, strings.TrimSpace(b.ChannelID))
	if !ok {
		kit.Fail(w, http.StatusBadRequest, "请先填写 Bot Token")
		return
	}
	chats, err := newClient(p.env, token).getUpdates(r.Context())
	if err != nil {
		msg := err.Error()
		if strings.Contains(strings.ToLower(msg), "webhook") {
			msg += "（机器人已设置 webhook，Telegram 不允许 getUpdates；请先删除 webhook 或手动填写 chat_id）"
		}
		kit.Fail(w, statusOf(err), "获取会话失败："+msg)
		return
	}
	out := make([]map[string]any, 0, len(chats))
	for _, c := range chats {
		out = append(out, map[string]any{
			"id": c.ID, "type": c.Type, "title": c.display(), "username": c.Username,
		})
	}
	kit.Audit(r.Context(), "webui", "telegram.chats.fetch", "telegram_chat", "", "", "", r)
	kit.OK(w, map[string]any{"chats": out})
}

type sendTestReq struct {
	BotToken       string `json:"bot_token"`
	ChannelID      string `json:"channel_id"`
	ChatID         string `json:"chat_id"`
	ThreadID       int    `json:"thread_id"`
	DisablePreview *bool  `json:"disable_preview"`
	Text           string `json:"text"`
}

// POST /send-test → 用当前表单里的配置直接发一条，用于保存前验证。
// 走与正式投递完全相同的 Sender，因此错误分类与线上一致。
func (p *Plugin) handleSendTest(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b sendTestReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	cfg := map[string]string{"chat_id": strings.TrimSpace(b.ChatID)}
	if b.ThreadID > 0 {
		cfg["thread_id"] = strconv.Itoa(b.ThreadID)
	}
	if b.DisablePreview != nil {
		cfg["disable_preview"] = strconv.FormatBool(*b.DisablePreview)
	}
	token, ok := p.resolveToken(r.Context(), b.BotToken, strings.TrimSpace(b.ChannelID))
	if !ok {
		kit.Fail(w, http.StatusBadRequest, "请先填写 Bot Token")
		return
	}
	cfg["bot_token"] = token

	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "notify-hub 测试消息 · Telegram"
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := p.sender.Send(ctx, cfg, adapter.Message{Content: text})
	if err != nil {
		kit.Audit(r.Context(), "webui", "telegram.send.test", "telegram_bot", cfg["chat_id"], "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": err.Error(), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "telegram.send.test", "telegram_bot", cfg["chat_id"], "", "ok", r)
	kit.OK(w, map[string]any{
		"ok": true, "message_id": res.PlatformMsgID, "truncated": res.Truncated,
	})
}

// statusOf 把归一化错误映射成 HTTP 状态，便于前端区分「配置错」与「平台暂时不可用」。
func statusOf(err error) int {
	var ae *adapter.Error
	if errors.As(err, &ae) {
		switch {
		case errors.Is(ae.Kind, adapter.ErrConfig):
			return http.StatusBadRequest
		case errors.Is(ae.Kind, adapter.ErrInvalid), errors.Is(ae.Kind, adapter.ErrContent):
			return http.StatusBadRequest
		case ae.HTTPStatus == http.StatusTooManyRequests:
			return http.StatusTooManyRequests
		default:
			return http.StatusBadGateway
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusBadGateway
}
