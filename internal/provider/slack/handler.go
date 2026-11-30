package slack

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/store"
)

// 平台专属管理接口：检测 Token、列出频道、未保存前试发。
// Bot Token 只用于本次调用，绝不写日志、绝不回显。

type credReq struct {
	BotToken  string `json:"bot_token"`
	ChannelID string `json:"channel_id"` // 编辑态：token 留空时按通道 ID 取回已保存的凭据
	// WithMembers 只有用户主动点「找人」时才置 true。
	// 默认不查成员：多一次 users.list 调用、多一个 users:read 依赖，还占地方。
	WithMembers bool `json:"with_members"`
}

// POST /bot/check → 调 auth.test，确认 token 有效并回显工作区 / 机器人身份。
func (p *Plugin) handleBotCheck(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b credReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	token, ok := p.resolveToken(r.Context(), b.BotToken, strings.TrimSpace(b.ChannelID))
	if !ok {
		kit.Fail(w, http.StatusBadRequest, "请先填写 Bot Token")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()

	info, err := newAPI(p.env, token).authTest(ctx)
	if err != nil {
		kit.Fail(w, statusOf(err), "Bot Token 校验失败："+err.Error())
		return
	}
	kit.Audit(r.Context(), "webui", "slack.bot.check", p.meta.ChannelType, info.TeamID, "", "ok", r)
	kit.OK(w, map[string]any{
		"team":    info.Team,
		"team_id": info.TeamID,
		"user":    info.User,
		"user_id": info.UserID,
		"bot_id":  info.BotID,
		"url":     info.URL,
	})
}

// POST /channels → 列出机器人可见的频道与私聊。
func (p *Plugin) handleChannels(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b credReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	token, ok := p.resolveToken(r.Context(), b.BotToken, strings.TrimSpace(b.ChannelID))
	if !ok {
		kit.Fail(w, http.StatusBadRequest, "请先填写 Bot Token")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	api := newAPI(p.env, token)
	convs, truncated, notes, err := api.conversations(ctx)
	if err != nil {
		kit.Fail(w, statusOf(err), "读取频道列表失败："+err.Error())
		return
	}
	convs = dedupeConversations(convs)
	// 成员列表按需拉取：只有前端点了「找人」才查，缺 users:read 只给提示不报错。
	var members []member
	memberNote := ""
	if b.WithMembers {
		members, memberNote = api.users(ctx)
	}
	// 机器人已在的频道排前面：绝大多数人要从这里挑，省得在一屏私聊里翻。
	sort.SliceStable(convs, func(i, j int) bool {
		if convs[i].IsMember != convs[j].IsMember {
			return convs[i].IsMember
		}
		return strings.ToLower(convs[i].Name) < strings.ToLower(convs[j].Name)
	})

	list := make([]map[string]any, 0, len(convs))
	joined := 0
	for _, c := range convs {
		if c.IsArchived {
			continue
		}
		if c.IsMember {
			joined++
		}
		name := strings.TrimSpace(c.Name)
		if name == "" {
			// 私聊在 Slack 里没有名字，用对方用户 ID 代替，比重复展示 D 频道 ID 有用。
			if c.User != "" {
				name = c.User
			} else {
				name = c.ID
			}
		}
		list = append(list, map[string]any{
			"id":          c.ID,
			"name":        name,
			"kind":        convKind(c),
			"is_member":   c.IsMember,
			"num_members": c.NumMembers,
			"user":        c.User,
		})
	}

	ml := make([]map[string]any, 0, len(members))
	for _, m := range members {
		ml = append(ml, map[string]any{"id": m.ID, "name": m.displayName()})
	}

	kit.Audit(r.Context(), "webui", "slack.channels.fetch", p.meta.ChannelType, "", "", "ok", r)
	kit.OK(w, map[string]any{
		"channels":    list,
		"joined":      joined,
		"truncated":   truncated,
		"notes":       notes,
		"members":     ml,
		"member_note": memberNote,
	})
}

type sendTestReq struct {
	SendMode   string `json:"send_mode"`
	BotToken   string `json:"bot_token"`
	Channel    string `json:"channel"`
	WebhookURL string `json:"webhook_url"`
	// ConfigChannelID 是编辑态已保存通道的 ID：token 留空时据此取回凭据。
	ConfigChannelID string `json:"config_channel_id"`
	Text            string `json:"text"`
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
	cfg := map[string]string{
		"send_mode":   strings.TrimSpace(b.SendMode),
		"channel":     strings.TrimSpace(b.Channel),
		"webhook_url": strings.TrimSpace(b.WebhookURL),
	}
	if ParseConfig(cfg).Mode == ModeBot {
		token, ok := p.resolveToken(r.Context(), b.BotToken, strings.TrimSpace(b.ConfigChannelID))
		if !ok {
			kit.Fail(w, http.StatusBadRequest, "请先填写 Bot Token")
			return
		}
		cfg["bot_token"] = token
	}
	if err := Validate(ParseConfig(cfg)); err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "notify-hub 测试消息 · Slack"
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := p.sender.Send(ctx, cfg, adapter.Message{Content: text})
	target := ParseConfig(cfg).Channel
	if target == "" {
		target = "webhook"
	}
	if err != nil {
		kit.Audit(r.Context(), "webui", "slack.send.test", p.meta.ChannelType, target, "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": err.Error(), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "slack.send.test", p.meta.ChannelType, target, "", "ok", r)
	kit.OK(w, map[string]any{
		"ok": true, "message_id": res.PlatformMsgID, "truncated": res.Truncated,
	})
}

// statusOf 把归一化错误映射成 HTTP 状态，便于前端区分「配置错」与「平台暂时不可用」。
func statusOf(err error) int {
	var ae *adapter.Error
	if errors.As(err, &ae) {
		switch {
		case errors.Is(ae.Kind, adapter.ErrConfig),
			errors.Is(ae.Kind, adapter.ErrInvalid),
			errors.Is(ae.Kind, adapter.ErrContent):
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
