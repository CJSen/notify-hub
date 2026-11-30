package discord

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/store"
)

// 平台专属管理接口：检测 Bot、列出可投递目标、未保存前试发。
// Bot Token 只用于本次调用，绝不写日志、绝不回显。

// maxGuildsForList 限制一次列举服务器数量：每加一个服务器多一次请求，
// 超过这个量级说明不是通知场景，让用户直接手填频道 ID 更实际。
const maxGuildsForList = 50

type credReq struct {
	BotToken  string `json:"bot_token"`
	ChannelID string `json:"channel_id"` // 编辑态：token 留空时按通道 ID 取回已保存的凭据
}

// POST /bot/check → 调 /users/@me，确认 token 有效并回显机器人身份。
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

	api := newAPI(p.env, token)
	me, err := api.me(ctx)
	if err != nil {
		kit.Fail(w, statusOf(err), "Bot Token 校验失败："+err.Error())
		return
	}
	// 服务器数量只是让管理员确认「装到了哪个机器人」，取不到不影响凭据有效。
	guilds, gErr := api.guilds(ctx)
	out := map[string]any{
		"id":          me.ID,
		"username":    me.Username,
		"name":        me.GlobalName,
		"is_bot":      me.Bot,
		"guild_count": len(guilds),
	}
	if gErr != nil {
		out["guild_hint"] = "未能读取服务器列表：" + gErr.Error()
	}
	kit.Audit(r.Context(), "webui", "discord.bot.check", p.meta.ChannelType, me.ID, "", "ok", r)
	kit.OK(w, out)
}

// POST /channels → 列出机器人可投递的目标：各服务器的文字频道 + 已建立的私聊。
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

	guilds, err := api.guilds(ctx)
	if err != nil {
		kit.Fail(w, statusOf(err), "读取服务器列表失败："+err.Error())
		return
	}
	truncated := false
	if len(guilds) > maxGuildsForList {
		guilds = guilds[:maxGuildsForList]
		truncated = true
	}

	list := make([]map[string]any, 0, 32)
	warnings := make([]string, 0, 2)
	dmCount := 0
	for _, g := range guilds {
		chans, err := api.guildChannels(ctx, g.ID)
		if err != nil {
			// 单个服务器读不到（缺「管理频道」权限）不该让整页失败，
			// 记一条提示，其余服务器照常列出。
			warnings = append(warnings, "服务器「"+guildName(g)+"」读取失败："+err.Error())
			continue
		}
		name := guildName(g)
		for _, c := range chans {
			// 只有文字 / 公告频道能直接发消息；语音、分类、论坛（需先建帖）都跳过。
			if c.Type != typeGuildText && c.Type != typeGuildAnnouncement {
				continue
			}
			list = append(list, map[string]any{
				"id":    c.ID,
				"name":  "#" + c.Name,
				"guild": name,
				"kind":  "channel",
			})
		}
	}

	if dms, err := api.dmChannels(ctx); err == nil {
		for _, d := range dms {
			if d.Type != typeDM {
				continue
			}
			title := "私聊"
			if len(d.Recipients) > 0 {
				rc := d.Recipients[0]
				if n := strings.TrimSpace(rc.GlobalName); n != "" {
					title = n
				} else if n := strings.TrimSpace(rc.Username); n != "" {
					title = n
				}
			}
			list = append(list, map[string]any{
				"id":    d.ID,
				"name":  title,
				"guild": "私聊",
				"kind":  "dm",
			})
			dmCount++
		}
	} else {
		warnings = append(warnings, "私聊列表读取失败（通常是缺少权限或机器人还没被任何人私聊过）")
	}

	kit.Audit(r.Context(), "webui", "discord.channels.fetch", p.meta.ChannelType, "", "", "ok", r)
	kit.OK(w, map[string]any{
		"channels":    list,
		"guild_count": len(guilds),
		"dm_count":    dmCount,
		"truncated":   truncated,
		"warnings":    warnings,
	})
}

type sendTestReq struct {
	BotToken        string `json:"bot_token"`
	ChannelID       string `json:"channel_id"`        // 表单里的目标频道
	ConfigChannelID string `json:"config_channel_id"` // 编辑态：取回已保存 token 用
	DisableMentions *bool  `json:"disable_mentions"`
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
	token, ok := p.resolveToken(r.Context(), b.BotToken, strings.TrimSpace(b.ConfigChannelID))
	if !ok {
		kit.Fail(w, http.StatusBadRequest, "请先填写 Bot Token")
		return
	}
	cfg := map[string]string{
		"bot_token":  token,
		"channel_id": strings.TrimSpace(b.ChannelID),
	}
	if b.DisableMentions != nil {
		cfg["disable_mentions"] = strconv.FormatBool(*b.DisableMentions)
	}
	if err := Validate(ParseConfig(cfg)); err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "notify-hub 测试消息 · Discord"
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := p.sender.Send(ctx, cfg, adapter.Message{Content: text})
	if err != nil {
		kit.Audit(r.Context(), "webui", "discord.send.test", p.meta.ChannelType, cfg["channel_id"], "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": err.Error(), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "discord.send.test", p.meta.ChannelType, cfg["channel_id"], "", "ok", r)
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
