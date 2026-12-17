package serverchan

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/store"
)

const apiTimeout = 15 * time.Second

// sendTestReq 用当前表单里的配置直接投递一条，不落库。
type sendTestReq struct {
	SendKey string `json:"send_key"`
	Short   string `json:"short"`
	Tags    string `json:"tags"`
	Channel string `json:"channel"`
	OpenID  string `json:"openid"`
	NoIP    string `json:"noip"`
	// ChannelID 仅在编辑态 send_key 留空时传入，后端从已保存通道取回密钥。
	ChannelID string `json:"channel_id"`
	Text      string `json:"text"`
}

// POST /send-test → 用当前表单配置直接发一条 Server酱通知。
func (p *Plugin) handleSendTest(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b sendTestReq
	if !kit.DecodeJSON(w, r, &b) {
		kit.Fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	channelID := strings.TrimSpace(b.ChannelID)
	key := strings.TrimSpace(b.SendKey)
	if key == "" && channelID != "" {
		saved, err := p.channelConfig(r.Context(), channelID)
		if err != nil {
			kit.Fail(w, http.StatusBadRequest, "读取已保存通道失败，请重新填写 send_key")
			return
		}
		key = strings.TrimSpace(saved["send_key"])
	}
	if key == "" {
		kit.Fail(w, http.StatusBadRequest, "请先填写 send_key")
		return
	}

	cfg := map[string]string{
		"send_key": key,
		"short":    strings.TrimSpace(b.Short),
		"tags":     strings.TrimSpace(b.Tags),
		"channel":  strings.TrimSpace(b.Channel),
		"openid":   strings.TrimSpace(b.OpenID),
		"noip":     strings.TrimSpace(b.NoIP),
	}
	if err := Validate(ParseConfig(cfg)); err != nil {
		kit.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	text := strings.TrimSpace(b.Text)
	if text == "" {
		text = "notify-hub 测试消息 · Server酱"
	}
	objID := channelID
	if objID == "" {
		objID = "form"
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	res, err := p.sender.Send(ctx, cfg, adapter.Message{Content: text})
	if err != nil {
		kit.Audit(r.Context(), "webui", "serverchan.send.test", p.meta.ChannelType, objID, "", err.Error(), r)
		kit.OK(w, map[string]any{
			"ok": false, "error": err.Error(), "error_code": adapter.ErrorCode(err),
		})
		return
	}
	kit.Audit(r.Context(), "webui", "serverchan.send.test", p.meta.ChannelType, objID, "", "ok", r)
	kit.OK(w, map[string]any{
		"ok": true, "message_id": res.PlatformMsgID, "truncated": res.Truncated,
	})
}

// channelConfig 解密并返回指定通道已保存的配置（编辑态密钥留空时用）。
func (p *Plugin) channelConfig(ctx context.Context, channelID string) (map[string]string, error) {
	cfg := map[string]string{}
	if channelID == "" {
		return cfg, store.ErrNotFound
	}
	c, err := p.env.Store.GetChannel(ctx, channelID)
	if err != nil {
		return cfg, err
	}
	if len(c.ConfigEnc) == 0 {
		return cfg, nil
	}
	plain, err := p.env.Keyring.Decrypt(c.ConfigEnc)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}
