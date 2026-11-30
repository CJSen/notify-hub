package slack

import (
	"context"
	"encoding/json"
	"strings"

	"notifyhub/internal/store"
)

// channelConfig 解密并返回指定通道已保存的配置。
// 编辑态前端不重填 Bot Token 时，用它从库里取回。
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

// resolveToken 优先用前端传来的 token；为空时退回通道已保存的配置（编辑态）。
func (p *Plugin) resolveToken(ctx context.Context, token, channelID string) (string, bool) {
	if t := strings.TrimSpace(token); t != "" {
		return t, true
	}
	cfg, err := p.channelConfig(ctx, channelID)
	if err != nil {
		return "", false
	}
	t := strings.TrimSpace(cfg["bot_token"])
	return t, t != ""
}

// convKind 把 Slack 会话类型翻成前端可以直接展示的标签。
func convKind(c conversation) string {
	switch {
	case c.IsIM || c.IsMpim:
		return "私聊"
	case c.IsPrivate:
		return "私密频道"
	default:
		return "频道"
	}
}

// dedupeConversations 按 ID 去重。
//
// Slack 的 conversations.list 在分页、共享频道（Slack Connect）等场景下会把同一个
// 会话返回多次；不去重的话选择器里就会出现两行一模一样的频道。
// 冲突时保留「机器人已加入」的那条——那才是能直接发的。
func dedupeConversations(in []conversation) []conversation {
	idx := make(map[string]int, len(in))
	out := make([]conversation, 0, len(in))
	for _, c := range in {
		if i, ok := idx[c.ID]; ok {
			if c.IsMember && !out[i].IsMember {
				out[i] = c
			}
			continue
		}
		idx[c.ID] = len(out)
		out = append(out, c)
	}
	return out
}
