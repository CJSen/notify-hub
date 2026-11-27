package admin

import (
	"errors"
	"net/http"
	"strings"

	"notifyhub/internal/qqbind"
	"notifyhub/internal/qqdisc"
	"notifyhub/internal/store"
)

// QQ 辅助能力：临时 WS 取 openid、扫码创建机器人。
// 审计只记动作与对象（channel/task id），绝不写 openid / AppSecret。

type qqDiscoverStartReq struct {
	AppID      string `json:"app_id"`
	AppSecret  string `json:"app_secret"`
	TargetType string `json:"target_type"`
	ChannelID  string `json:"channel_id"`
}

func (s *Server) handleQQDiscoverStart(w http.ResponseWriter, r *http.Request, _ store.Session) {
	var b qqDiscoverStartReq
	if !decodeJSON(w, r, &b) {
		s.fail(w, 400, "请求体不是合法 JSON")
		return
	}
	ctx := r.Context()
	appID := strings.TrimSpace(b.AppID)
	secret := b.AppSecret
	channelID := strings.TrimSpace(b.ChannelID)

	// 编辑态可以不重填 AppSecret：从该通道已保存的加密配置里取。
	if secret == "" && channelID != "" {
		c, err := s.st.GetChannel(ctx, channelID)
		if err != nil {
			s.fail(w, 404, "通道不存在")
			return
		}
		cfg, err := s.decryptConfig(c)
		if err != nil {
			s.fail(w, 500, "读取通道配置失败")
			return
		}
		if appID == "" {
			appID = strings.TrimSpace(cfg["app_id"])
		}
		secret = strings.TrimSpace(cfg["app_secret"])
	}
	if appID == "" || strings.TrimSpace(secret) == "" {
		s.fail(w, 400, "请先填写 AppID 与 AppSecret")
		return
	}

	targetType := strings.TrimSpace(b.TargetType)
	if targetType == "" {
		targetType = "group"
	}

	id, err := s.disc.Start(ctx, appID, secret, targetType, channelID)
	if err != nil {
		switch {
		case errors.Is(err, qqdisc.ErrBusy):
			s.fail(w, 409, "该 AppID 已有进行中的获取任务（discover_busy），请稍候或先取消")
		case errors.Is(err, qqdisc.ErrInvalid):
			s.fail(w, 400, "AppID / AppSecret / 目标类型不完整")
		default:
			s.log.Warn("启动 openid 获取任务失败", "err", err)
			s.fail(w, 502, "启动获取任务失败，请稍后重试")
		}
		return
	}
	s.audit(ctx, "webui", "qq.discover.start", "qq_discover", id, "", "", r)
	s.ok(w, map[string]any{"id": id, "status": qqdisc.StatusRunning, "target_type": targetType})
}

func (s *Server) handleQQDiscoverGet(w http.ResponseWriter, r *http.Request, _ store.Session) {
	status, openid, targetType, err := s.disc.Get(r.PathValue("id"))
	if errors.Is(err, qqdisc.ErrNotFound) {
		s.fail(w, 404, "获取任务不存在或已结束，请重新发起")
		return
	}
	if status == qqdisc.StatusError {
		msg := "获取 openid 失败"
		if err != nil {
			msg = err.Error()
		}
		s.ok(w, map[string]any{"status": status, "message": msg})
		return
	}
	s.ok(w, map[string]any{"status": status, "openid": openid, "target_type": targetType})
}

func (s *Server) handleQQDiscoverCancel(w http.ResponseWriter, r *http.Request, _ store.Session) {
	id := r.PathValue("id")
	if err := s.disc.Cancel(id); err != nil {
		if errors.Is(err, qqdisc.ErrNotFound) {
			s.fail(w, 404, "获取任务不存在或已结束")
			return
		}
		s.fail(w, 500, "取消失败")
		return
	}
	s.audit(r.Context(), "webui", "qq.discover.cancel", "qq_discover", id, "", "", r)
	s.ok(w, map[string]any{"canceled": true})
}

func (s *Server) handleQQQRStart(w http.ResponseWriter, r *http.Request, _ store.Session) {
	taskID, qrURL, qrPNG, interval, err := s.bind.Start(r.Context())
	if err != nil {
		s.log.Warn("创建扫码绑定任务失败", "err", err)
		s.fail(w, 502, err.Error())
		return
	}
	s.audit(r.Context(), "webui", "qq.qr.start", "qq_bind", taskID, "", "", r)
	s.ok(w, map[string]any{
		"task_id": taskID, "qr_url": qrURL, "qr_png": qrPNG, "interval": interval,
	})
}

func (s *Server) handleQQQRPoll(w http.ResponseWriter, r *http.Request, _ store.Session) {
	taskID := strings.TrimSpace(r.URL.Query().Get("task_id"))
	status, appID, secret, msg, err := s.bind.Poll(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, qqbind.ErrTaskNotFound) {
			s.fail(w, 404, "绑定任务不存在或已过期，请重新获取二维码")
			return
		}
		s.log.Warn("查询扫码绑定结果失败", "err", err)
		s.fail(w, 502, err.Error())
		return
	}

	// 扫码成功后必须让机器人"上线"：手机端 connect.html 在轮询机器人的 online_state，
	// 只有一条完成 Identify 的网关连接才会把它置为在线，否则一直停在"连接中"。
	// 这里顺手用同一条连接继续等 openid（前端拿到 discover_id 后直接轮询即可）。
	discoverID := ""
	if status == qqbind.StatusCompleted {
		s.audit(r.Context(), "webui", "qq.qr.completed", "qq_bind", taskID, "", "", r)
		targetType := strings.TrimSpace(r.URL.Query().Get("target_type"))
		if targetType == "" {
			targetType = "group"
		}
		if id, derr := s.disc.Start(r.Context(), appID, secret, targetType, ""); derr == nil {
			discoverID = id
		} else if !errors.Is(derr, qqdisc.ErrBusy) {
			// 连不上不影响凭据回填：用户仍可手动填 target_id。ErrBusy 说明已有连接在跑，
			// 机器人本身已经在线，不需要额外处理。
			s.log.Warn("扫码完成后建立临时连接失败", "err", derr)
		}
	}

	s.ok(w, map[string]any{
		"status": status, "app_id": appID, "app_secret": secret, "message": msg,
		"discover_id": discoverID,
	})
}

func (s *Server) handleQQQRCancel(w http.ResponseWriter, r *http.Request, _ store.Session) {
	var b struct {
		TaskID string `json:"task_id"`
	}
	_ = decodeJSON(w, r, &b)
	taskID := strings.TrimSpace(b.TaskID)
	_ = s.bind.Cancel(taskID)
	s.audit(r.Context(), "webui", "qq.qr.cancel", "qq_bind", taskID, "", "", r)
	s.ok(w, map[string]any{"canceled": true})
}
