// 列出「这个应用能发给谁」，供管理员给单聊通道挑一个接收目标。
//
// 飞书没有「列出公司全部用户」的开放接口。三条候选路里只有一条在
// PersonalAgent 模板自带的权限下能用（均为实测结论）：
//
//	contact/v3/users/find_by_department  403 code=40004 no dept authority
//	contact/v3/users/batch_get_id        400 code=99991672 缺 contact:user.id:readonly
//	contact/v3/scopes                    ✅ code=0，直接可用
//
// scopes 的语义恰好对得上需求：它回答的不是「公司有哪些人」，而是
// 「这个应用被允许发给哪些人」。扫码建出来的 PersonalAgent 应用范围就是
// 创建者本人，所以列表里只有他自己；管理员在开发者后台把可用范围改成
// 「全员」后，这里会跟着变多，不需要改代码。
//
// 顺带一个限制：拿不到姓名（contact:user.base:readonly 未开通，users 接口
// 返回的 name 是 null），所以列表第二行只能显示 open_id。这已经够了——
// 单聊的目标值本来就是 open_id，人名的价值只是看着舒服。
package feishu_bot

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// userItem 是「可发给谁」的列表项。
type userItem struct {
	OpenID  string
	Name    string
	EnName  string
	IsAgent bool
}

// ListUsers 先取应用通讯录范围里的 open_id，再尽量补上姓名。
//
// 第二步是纯增强：缺 contact:user.base:readonly 时飞书会对 batch 接口
// 返回 code=0 但 name 为空（而不是报错），所以这里也不把它当失败处理。
func (c *apiClient) ListUsers(ctx context.Context, token string) ([]userItem, error) {
	ids, err := c.scopeUserIDs(ctx, token)
	if err != nil {
		return nil, err
	}
	out := make([]userItem, 0, len(ids))
	for _, id := range ids {
		out = append(out, userItem{OpenID: id})
	}
	if len(out) > 0 {
		_ = c.fillUserNames(ctx, token, out) // 失败就只显示 open_id，不影响选人
	}
	return out, nil
}

// scopeUserIDs 拉取应用通讯录权限范围内的用户 open_id。
// 与 ListChats 一致，最多翻 5 页，避免异常分页把请求拖住。
func (c *apiClient) scopeUserIDs(ctx context.Context, token string) ([]string, error) {
	const pageSize = 100
	var ids []string
	pageToken := ""
	for i := 0; i < 5; i++ {
		path := "/open-apis/contact/v3/scopes?user_id_type=open_id&page_size=" + strconv.Itoa(pageSize)
		if pageToken != "" {
			path += "&page_token=" + url.QueryEscape(pageToken)
		}
		var resp struct {
			Data struct {
				UserIDs   []string `json:"user_ids"`
				PageToken string   `json:"page_token"`
				HasMore   bool     `json:"has_more"`
			} `json:"data"`
		}
		if err := c.call(ctx, http.MethodGet, path, token, nil, &resp); err != nil {
			return nil, err
		}
		ids = append(ids, resp.Data.UserIDs...)
		if !resp.Data.HasMore || resp.Data.PageToken == "" {
			break
		}
		pageToken = resp.Data.PageToken
	}
	return ids, nil
}

// fillUserNames 用 batch 接口补姓名。一批最多 50 个，超出分次请求。
func (c *apiClient) fillUserNames(ctx context.Context, token string, users []userItem) error {
	const batchSize = 50
	for start := 0; start < len(users); start += batchSize {
		end := start + batchSize
		if end > len(users) {
			end = len(users)
		}
		chunk := users[start:end]

		var q strings.Builder
		q.WriteString("/open-apis/contact/v3/users/batch?user_id_type=open_id")
		for _, u := range chunk {
			q.WriteString("&user_ids=" + url.QueryEscape(u.OpenID))
		}
		var resp struct {
			Data struct {
				Items []struct {
					OpenID  string `json:"open_id"`
					Name    string `json:"name"`
					EnName  string `json:"en_name"`
					IsAgent bool   `json:"is_agent"`
				} `json:"items"`
			} `json:"data"`
		}
		if err := c.call(ctx, http.MethodGet, q.String(), token, nil, &resp); err != nil {
			return err
		}
		for _, it := range resp.Data.Items {
			for i := range chunk {
				if chunk[i].OpenID == it.OpenID {
					chunk[i].Name = it.Name
					chunk[i].EnName = it.EnName
					chunk[i].IsAgent = it.IsAgent
				}
			}
		}
	}
	return nil
}

// usersReq 只需要凭证；secret 留空时按 channel_id 取已保存的那份。
type usersReq struct {
	AppID     string `json:"app_id"`
	AppSecret string `json:"app_secret"`
	ChannelID string `json:"channel_id"`
}

func (p *Plugin) handleUsers(w http.ResponseWriter, r *http.Request) {
	kit := p.env.Admin
	var b usersReq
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
	users, err := p.api.ListUsers(ctx, token)
	if err != nil {
		// 读通讯录范围失败基本是缺 contact:scope:readonly，翻成人话。
		kit.Fail(w, http.StatusForbidden, verifyMessage(err))
		return
	}
	bot, _ := p.api.BotInfo(ctx, token)

	list := make([]map[string]any, 0, len(users))
	for _, u := range users {
		name := strings.TrimSpace(u.Name)
		if name == "" {
			name = strings.TrimSpace(u.EnName)
		}
		list = append(list, map[string]any{
			"open_id":  u.OpenID,
			"name":     name,
			"is_agent": u.IsAgent,
		})
	}
	kit.OK(w, map[string]any{
		"ok":         true,
		"users":      list,
		"user_count": len(list),
		"bot_name":   bot.AppName,
	})
}
