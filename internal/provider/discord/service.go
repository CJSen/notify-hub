package discord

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
	if t := normalizeToken(token); t != "" {
		return t, true
	}
	cfg, err := p.channelConfig(ctx, channelID)
	if err != nil {
		return "", false
	}
	t := normalizeToken(cfg["bot_token"])
	return t, t != ""
}

// guildName 只用于列表里做分组标题，取不到就回落 ID。
func guildName(g guild) string {
	if n := strings.TrimSpace(g.Name); n != "" {
		return n
	}
	return g.ID
}
