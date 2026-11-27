package qq

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"notifyhub/internal/adapter"
)

// QQ 平台专属管理接口：扫码创建机器人、临时 WS 取 openid。
// 审计只记动作与对象（channel / task id），绝不写 openid / AppSecret。
// 认证、CSRF、响应格式、审计实现全部来自 contract.AdminKit（主程序注入）。

type discoverStartReq struct {
	AppID      string `json:"app_id"`
	AppSecret  string `json:"app_secret"`
	TargetType string `json:"target_type"`
	ChannelID  string `json:"channel_id"`
}

type sendTestReq struct {
	AppID      string `json:"app_id"`
	AppSecret  string `json:"app_secret"`
	ChannelID  string `json:"channel_id"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	Text       string `json:"text"`
}

// POST /send-test → 用当前表单里的配置直接发一条，用于保存前验证。
// 走与正式投递完全相同的 Sender，因此错误分类与线上一致。
// 编辑态留空 AppSecret 时，从已保存通道取回，避免把密钥回显到前端。
func (p *Plugin) handleSendTest(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b sendTestReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	appID := strings.TrimSpace(b.AppID)
	secret := strings.TrimSpace(b.AppSecret)
	targetID := strings.TrimSpace(b.TargetID)
	if (appID == "" || secret == "") && strings.TrimSpace(b.ChannelID) != "" {
		saved, err := p.channelConfig(r.Context(), strings.TrimSpace(b.ChannelID))
		if err == nil {
			if appID == "" {
				appID = strings.TrimSpace(saved["app_id"])
			}
			if secret == "" {
				secret = strings.TrimSpace(saved["app_secret"])
			}
		}
	}
	if appID == "" || secret == "" || targetID == "" {
		kit.Fail(w, http.StatusBadRequest, "请先填写 AppID、AppSecret 和 openid")
		return
	}
	cfg := map[string]string{
		"app_id":      appID,
		"app_secret":  secret,
		"target_type": TargetTypeOrDefault(b.TargetType),
		"target_id":   targetID,
	}
	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "notify-hub 测试消息 · QQ 机器人"
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := p.sender.Send(ctx, cfg, adapter.Message{Content: text})
	if err != nil {
		kit.Audit(r.Context(), "webui", "qq.send.test", ChannelType, targetID, "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": err.Error(), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "qq.send.test", ChannelType, targetID, "", "ok", r)
	kit.OK(w, map[string]any{
		"ok": true, "message_id": res.PlatformMsgID, "truncated": res.Truncated,
	})
}

func (p *Plugin) handleDiscoverStart(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b discoverStartReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	ctx := r.Context()
	appID := strings.TrimSpace(b.AppID)
	secret := strings.TrimSpace(b.AppSecret)
	channelID := strings.TrimSpace(b.ChannelID)

	// 编辑态可以不重填 AppSecret：从该通道已保存的加密配置里取。
	if secret == "" && channelID != "" {
		cfg, err := p.channelConfig(ctx, channelID)
		if err != nil {
			kit.Fail(w, http.StatusNotFound, "通道不存在")
			return
		}
		if appID == "" {
			appID = strings.TrimSpace(cfg["app_id"])
		}
		secret = strings.TrimSpace(cfg["app_secret"])
	}
	if appID == "" || secret == "" {
		kit.Fail(w, http.StatusBadRequest, "请先填写 AppID 与 AppSecret")
		return
	}

	targetType := TargetTypeOrDefault(b.TargetType)
	id, err := p.disc.Start(ctx, appID, secret, targetType, channelID)
	if err != nil {
		switch {
		case errors.Is(err, ErrBusy):
			kit.Fail(w, http.StatusConflict, "该 AppID 已有进行中的获取任务（discover_busy），请稍候或先取消")
		case errors.Is(err, ErrInvalid):
			kit.Fail(w, http.StatusBadRequest, "AppID / AppSecret / 目标类型不完整")
		default:
			p.env.Log.Warn("启动 openid 获取任务失败", "err", err)
			kit.Fail(w, http.StatusBadGateway, "启动获取任务失败，请稍后重试")
		}
		return
	}
	kit.Audit(ctx, "webui", "qq.discover.start", "qq_discover", id, "", "", r)
	kit.OK(w, map[string]any{"id": id, "status": StatusRunning, "target_type": targetType})
}

func (p *Plugin) handleDiscoverGet(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	status, openid, targetType, err := p.disc.Get(r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		kit.Fail(w, http.StatusNotFound, "获取任务不存在或已结束，请重新发起")
		return
	}
	if status == StatusError {
		msg := "获取 openid 失败"
		if err != nil {
			msg = err.Error()
		}
		kit.OK(w, map[string]any{"status": status, "message": msg})
		return
	}
	kit.OK(w, map[string]any{"status": status, "openid": openid, "target_type": targetType})
}

func (p *Plugin) handleDiscoverCancel(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	id := r.PathValue("id")
	if err := p.disc.Cancel(id); err != nil {
		if errors.Is(err, ErrNotFound) {
			kit.Fail(w, http.StatusNotFound, "获取任务不存在或已结束")
			return
		}
		kit.Fail(w, http.StatusInternalServerError, "取消失败")
		return
	}
	kit.Audit(r.Context(), "webui", "qq.discover.cancel", "qq_discover", id, "", "", r)
	kit.OK(w, map[string]any{"canceled": true})
}

func (p *Plugin) handleQRStart(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	taskID, qrURL, qrPNG, interval, err := p.bind.Start(r.Context())
	if err != nil {
		p.env.Log.Warn("创建扫码绑定任务失败", "err", err)
		kit.Fail(w, http.StatusBadGateway, err.Error())
		return
	}
	kit.Audit(r.Context(), "webui", "qq.qr.start", "qq_bind", taskID, "", "", r)
	kit.OK(w, map[string]any{
		"task_id": taskID, "qr_url": qrURL, "qr_png": qrPNG, "interval": interval,
	})
}

func (p *Plugin) handleQRPoll(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	taskID := strings.TrimSpace(r.URL.Query().Get("task_id"))
	status, appID, secret, msg, err := p.bind.Poll(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, ErrTaskNotFound) {
			kit.Fail(w, http.StatusNotFound, "绑定任务不存在或已过期，请重新获取二维码")
			return
		}
		p.env.Log.Warn("查询扫码绑定结果失败", "err", err)
		kit.Fail(w, http.StatusBadGateway, err.Error())
		return
	}

	// 扫码成功后必须让机器人「上线」：手机端 connect.html 在轮询机器人的 online_state，
	// 只有一条完成 Identify 的网关连接才会把它置为在线，否则一直停在「连接中」。
	// 这里顺手用同一条连接继续等 openid（前端拿到 discover_id 后直接轮询即可）。
	discoverID := ""
	if status == StatusCompleted {
		kit.Audit(r.Context(), "webui", "qq.qr.completed", "qq_bind", taskID, "", "", r)
		targetType := TargetTypeOrDefault(r.URL.Query().Get("target_type"))
		if id, derr := p.disc.Start(r.Context(), appID, secret, targetType, ""); derr == nil {
			discoverID = id
		} else if !errors.Is(derr, ErrBusy) {
			// 连不上不影响凭据回填：用户仍可手动填 target_id。ErrBusy 说明已有连接在跑，
			// 机器人本身已经在线，不需要额外处理。
			p.env.Log.Warn("扫码完成后建立临时连接失败", "err", derr)
		}
	}

	kit.OK(w, map[string]any{
		"status": status, "app_id": appID, "app_secret": secret, "message": msg,
		"discover_id": discoverID,
	})
}

func (p *Plugin) handleQRCancel(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b struct {
		TaskID string `json:"task_id"`
	}
	_ = kit.DecodeJSON(w, r, &b)
	taskID := strings.TrimSpace(b.TaskID)
	_ = p.bind.Cancel(taskID)
	kit.Audit(r.Context(), "webui", "qq.qr.cancel", "qq_bind", taskID, "", "", r)
	kit.OK(w, map[string]any{"canceled": true})
}
