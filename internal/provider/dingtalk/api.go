package dingtalk

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"notifyhub/internal/adapter"
)

// verifyReq 只填凭证即可校验：能换到 accessToken，说明 AppKey / AppSecret 正确。
//
// 钉钉没有「列出机器人所在群 / 可见成员」的开放接口（已实测 /v1.0/robot/groups
// 不存在），所以凭证校验到这一步为止；机器人是否在目标会话里，只能靠一次
// 真实投递来判定。
type verifyReq struct {
	AppKey    string `json:"app_key"`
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
	appKey, secret, err := p.resolveCredential(r.Context(), b.AppKey, b.AppSecret, b.ChannelID)
	if err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()

	if _, err := p.api.AccessToken(ctx, appKey, secret); err != nil {
		kit.Fail(w, http.StatusBadRequest, verifyMessage(err))
		return
	}
	kit.OK(w, map[string]any{
		"ok":      true,
		"message": "凭证有效，已取得 accessToken；能否发到目标会话请用「试发一条」验证",
	})
}

// verifyMessage 把上游错误翻成管理员能直接照做的文案。
func verifyMessage(err error) string {
	if ae := asAPIError(err); ae != nil {
		code := strings.ToLower(ae.Code)
		switch {
		case containsAny(code, []string{"invalidclientidorsecret", "missingappkey", "missingappsecret"}),
			isTokenInvalid(err):
			return "AppKey 或 AppSecret 不正确（开发者后台「凭证与基础信息」可查看 Client ID / Client Secret）"
		case strings.Contains(code, "ip.not.match"):
			return "该应用配置了 IP 白名单，请在开发者后台把本机出口 IP 加入白名单"
		}
		return ae.Error()
	}
	return "无法连接钉钉开放平台：" + err.Error()
}

// sendTestReq 用当前表单里的配置直接投递一条。
// 编辑态 AppSecret 留空时从已保存通道取回，避免把密钥回显到前端。
type sendTestReq struct {
	AppKey     string `json:"app_key"`
	AppSecret  string `json:"app_secret"`
	RobotCode  string `json:"robot_code"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	MsgType    string `json:"msg_type"`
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
	appKey, secret, err := p.resolveCredential(r.Context(), b.AppKey, b.AppSecret, b.ChannelID)
	if err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := map[string]string{
		"app_key": appKey, "app_secret": secret,
		"robot_code":  strings.TrimSpace(b.RobotCode),
		"target_type": b.TargetType, "target_id": strings.TrimSpace(b.TargetID),
		"msg_type": b.MsgType,
	}
	if err := Validate(ParseConfig(cfg)); err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "notify-hub 测试消息 · 钉钉机器人"
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := p.sender.Send(ctx, cfg, adapter.Message{Content: text})
	target := ParseConfig(cfg).TargetID
	if err != nil {
		kit.Audit(r.Context(), "webui", "dingtalk.send.test", p.meta.ChannelType, target, "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": err.Error(), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "dingtalk.send.test", p.meta.ChannelType, target, "", "ok", r)
	kit.OK(w, map[string]any{
		"ok": true, "message_id": res.PlatformMsgID, "truncated": res.Truncated,
	})
}

// ---- 扫码创建应用 ----
//
// 一次扫码同时完成「登录钉钉 + 建应用」，回来的是 Client ID / Client Secret，
// 正好就是 app_key / app_secret。前端拿到后直接回填表单，保存即可试发。

func (p *Plugin) handleRegisterStart(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()

	st, err := p.reg.Start(ctx)
	if err != nil {
		kit.Fail(w, http.StatusBadGateway, err.Error())
		return
	}
	kit.Audit(r.Context(), "webui", "dingtalk.register.start", p.meta.ChannelType, "", "", "ok", r)
	kit.OK(w, map[string]any{
		"id":         st.ID,
		"qr_url":     st.QRURL,
		"qr_png":     st.QRPNG,
		"user_code":  st.UserCode,
		"interval":   st.Interval,
		"expires_in": st.Expires,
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
	// 这里不额外落库、不打日志（审计记的是 app_key，不含密钥）。
	kit.OK(w, map[string]any{
		"status":     res.Status,
		"progress":   res.Progress,
		"app_key":    res.AppKey,
		"app_secret": res.AppSecret,
		"user_id":    res.UserID,
		"union_id":   res.UnionID,
		"nick":       res.Nick,
		"robot_code": res.RobotCode,
		"message":    res.Message,
	})
}

func (p *Plugin) handleRegisterCancel(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	_ = p.reg.Cancel(r.PathValue("id"))
	kit.OK(w, map[string]any{"ok": true})
}

// resolveCredential 取 AppKey / Secret：入参优先，缺 Secret 时从已保存通道解密取回。
func (p *Plugin) resolveCredential(ctx context.Context, appKey, secret, channelID string) (string, string, error) {
	appKey = strings.TrimSpace(appKey)
	secret = strings.TrimSpace(secret)
	if secret == "" && strings.TrimSpace(channelID) != "" {
		saved, err := p.channelConfig(ctx, strings.TrimSpace(channelID))
		if err != nil {
			return "", "", errors.New("读取已保存通道失败，请重新填写 AppSecret")
		}
		if appKey == "" {
			appKey = strings.TrimSpace(saved["app_key"])
		}
		secret = strings.TrimSpace(saved["app_secret"])
	}
	if appKey == "" || secret == "" {
		return "", "", errors.New("请先填写 AppKey 与 AppSecret")
	}
	return appKey, secret, nil
}

// ---- 群 ID 自动发现 ----
//
// 群聊通道要的是 openConversationId，而它只从消息/建群/chatId 转换三个地方来。
// 这里走最省事的那个：临时连一条 Stream，等用户在群里 @ 机器人一句，
// 把消息里的 conversationId 填回表单。

type discoverStartReq struct {
	AppKey    string `json:"app_key"`
	AppSecret string `json:"app_secret"`
	ChannelID string `json:"channel_id"`
}

func (p *Plugin) handleDiscoverStart(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b discoverStartReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	appKey, secret, err := p.resolveCredential(r.Context(), b.AppKey, b.AppSecret, b.ChannelID)
	if err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}

	st, err := p.find.Start(appKey, secret)
	if err != nil {
		kit.Fail(w, http.StatusBadGateway, "无法连接钉钉消息通道："+err.Error())
		return
	}
	kit.Audit(r.Context(), "webui", "dingtalk.discover.start", p.meta.ChannelType, "", "", "ok", r)
	kit.OK(w, map[string]any{"id": st.ID, "expires_in": st.Expires})
}

func (p *Plugin) handleDiscoverGet(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	res, err := p.find.Get(r.PathValue("id"))
	if err != nil {
		kit.Fail(w, http.StatusNotFound, "监听任务不存在或已结束")
		return
	}
	kit.OK(w, map[string]any{
		"status":          res.Status,
		"conversation_id": res.ConversationID,
		"title":           res.Title,
		"sender_nick":     res.SenderNick,
		"sender_id":       res.SenderID,
		"hint":            res.Hint,
		"message":         res.Message,
	})
}

func (p *Plugin) handleDiscoverCancel(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	_ = p.find.Cancel(r.PathValue("id"))
	kit.OK(w, map[string]any{"ok": true})
}
