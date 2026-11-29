package email_smtp

import (
	"context"
	"encoding/json"
	"errors"

	"notifyhub/internal/store"
)

// channelConfig 解密并返回指定通道已保存的配置。
// 编辑态前端不再重填密码时，用它从库里取回（主控按密钥规则不回填明文）。
func (p *Plugin) channelConfig(ctx context.Context, channelID string) (map[string]string, error) {
	cfg := map[string]string{}
	if channelID == "" {
		return cfg, store.ErrNotFound
	}
	// CLI 子命令与单测里 Env 可能是零值：明确报错，别在 nil 上 panic。
	if p.env == nil || p.env.Store == nil || p.env.Keyring == nil {
		return cfg, errors.New("插件未接入主程序存储，无法读取已保存配置")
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
