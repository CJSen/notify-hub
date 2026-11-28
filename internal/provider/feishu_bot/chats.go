// 列出机器人所在的群，供管理员直接挑一个作为接收目标。
//
// 早先这里走的是「差集发现」：记下点击时的群集合，之后轮询等新群出现。
// 那条路有个绕不过去的死结——机器人本来就在的群永远进不了差集，
// 用户给已有群配通知时会一直等到超时，还收到一条「请把机器人添加进群」
// 的误导提示（他明明已经加了）。改成全量列举后：
//
//   - 已在群里 → 直接可见可选，零等待；
//   - 一次拉进多个群 → 全部列出，用户自己指定，不再静默绑第一个；
//   - 一个群都没有 → 才退回扫码拉群，同时把 applink 二维码一并给前端。
//
// im/v1/chats 只列群、不含单聊（官方明确），单聊走 open_id，见 register.go。
package feishu_bot

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// chatQRSize 是拉群二维码边长（像素），与扫码创建应用保持一致。
const chatQRSize = 320

// chatsReq 只需要凭证；with_qr 为真时一并返回「打开机器人」的二维码。
//
// 前端只有在「一个群都没有」时才需要二维码，那时它会把屏留住轮询等待；
// 有群时传 false，省掉每次轮询里几 KB 的 base64。
type chatsReq struct {
	AppID     string `json:"app_id"`
	AppSecret string `json:"app_secret"`
	ChannelID string `json:"channel_id"`
	WithQR    bool   `json:"with_qr"`
}

func (p *Plugin) handleChats(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b chatsReq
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
		// 读群失败基本都是缺 im:chat:readonly，翻成人话给管理员。
		kit.Fail(w, http.StatusForbidden, verifyMessage(err))
		return
	}
	// 机器人名只是辅助信息，取不到不影响选群。
	bot, _ := p.api.BotInfo(ctx, token)

	list := make([]map[string]any, 0, len(chats))
	for _, c := range chats {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = "(未命名群)"
		}
		list = append(list, map[string]any{
			"chat_id":  c.ChatID,
			"name":     name,
			"external": c.External,
		})
	}

	out := map[string]any{
		"ok":         true,
		"chats":      list,
		"chat_count": len(list),
		"bot_name":   bot.AppName,
	}
	if b.WithQR {
		u := botApplink(p.api.base, appID)
		png, err := qrcode.Encode(u, qrcode.Medium, chatQRSize)
		if err == nil {
			out["qr_url"] = u
			out["qr_png"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		}
	}
	kit.OK(w, out)
}

// botApplink 生成「在手机飞书里打开该机器人」的链接。
// 国际版要用 larksuite 域名，否则手机端识别不了。
func botApplink(apiBase, appID string) string {
	host := "applink.feishu.cn"
	if strings.Contains(apiBase, "larksuite") {
		host = "applink.larksuite.com"
	}
	return "https://" + host + "/client/bot/open?appId=" + url.QueryEscape(appID)
}
