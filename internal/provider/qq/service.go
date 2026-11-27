package qq

import (
	"context"
	"encoding/json"

	"notifyhub/internal/store"
)

// service.go 承载 QQ 插件对公共基础设施的最小封装：
// 只读通道配置（编辑态回填敏感字段）与审计写入口，不复制公共业务逻辑。

// channelConfig 解密并返回指定通道已保存的配置。
// 编辑态前端不重填 AppSecret 时，用它从库里取回。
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
