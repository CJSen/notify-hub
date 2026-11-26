package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"notifyhub/internal/adapter"
	"notifyhub/internal/dedup"
	"notifyhub/internal/logx"
	"notifyhub/internal/model"
	"notifyhub/internal/ratelimit"
	"notifyhub/internal/secret"
	"notifyhub/internal/store"
)

// Snapshot 是配置的内存快照，整体原子替换（BR-16-04）。
type Snapshot struct {
	Channels map[string]*model.Channel  // by id
	Groups   map[string]*model.Group    // by id
	Members  map[string][]string        // group id → channel ids
	Targets  map[string]model.TargetRef // lower(name) → ref
	Settings model.Settings
	LoadedAt time.Time
}

func (s *Snapshot) ChannelByName(name string) *model.Channel {
	for _, c := range s.Channels {
		if strings.EqualFold(c.Name, name) {
			return c
		}
	}
	return nil
}

type Engine struct {
	st   *store.Store
	kr   *secret.Keyring
	log  *slog.Logger
	reg  *adapter.Registry
	http *http.Client
	snap atomic.Pointer[Snapshot]

	global  atomic.Pointer[ratelimit.Bucket]
	buckets *ratelimit.Registry
	dedup   *dedup.Counter

	qpsMu  sync.Mutex
	qpsWin map[int64]int

	reloadMu sync.Mutex
}

func New(st *store.Store, kr *secret.Keyring, log *slog.Logger, reg *adapter.Registry, hc *http.Client) (*Engine, error) {
	e := &Engine{
		st:      st,
		kr:      kr,
		log:     log,
		reg:     reg,
		http:    hc,
		buckets: ratelimit.NewRegistry(),
		dedup:   dedup.New(),
		qpsWin:  map[int64]int{},
	}
	if err := e.Reload(context.Background()); err != nil {
		return nil, err
	}
	return e, nil
}

func (e *Engine) Snapshot() *Snapshot         { return e.snap.Load() }
func (e *Engine) Registry() *adapter.Registry { return e.reg }
func (e *Engine) Dedup() *dedup.Counter       { return e.dedup }

// AllowGlobal 全局 QPS 限流（BR-01-xx / FR-15 BR-15-05）：不等待，超限即 429。
func (e *Engine) AllowGlobal(ctx context.Context) bool {
	_, ok := e.globalBucket().Take(ctx, 0)
	if ok {
		e.noteQPS()
	}
	return ok
}

func (e *Engine) noteQPS() {
	sec := time.Now().Unix()
	e.qpsMu.Lock()
	e.qpsWin[sec]++
	// 只保留最近 60 秒
	for k := range e.qpsWin {
		if sec-k > 60 {
			delete(e.qpsWin, k)
		}
	}
	e.qpsMu.Unlock()
}

// RecentQPS 返回最近 60 秒的平均 QPS，用于概览页展示。
func (e *Engine) RecentQPS() float64 {
	sec := time.Now().Unix()
	e.qpsMu.Lock()
	defer e.qpsMu.Unlock()
	total := 0
	for k, v := range e.qpsWin {
		if sec-k <= 60 {
			total += v
		}
	}
	return float64(total) / 60
}

func (e *Engine) globalBucket() *ratelimit.Bucket {
	b := e.global.Load()
	if b == nil {
		b = ratelimit.New(10)
		e.global.Store(b)
	}
	return b
}

// Reload 从 DB 重建快照；失败时保留旧快照（BR-16-07）。
func (e *Engine) Reload(ctx context.Context) error {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()

	raw, err := e.st.LoadSettingsRaw(ctx)
	if err != nil {
		return fmt.Errorf("读取 settings 失败: %w", err)
	}
	settings := model.ParseSettings(raw)

	chans, err := e.st.ListChannels(ctx)
	if err != nil {
		return fmt.Errorf("读取 channels 失败: %w", err)
	}
	snap := &Snapshot{
		Channels: make(map[string]*model.Channel, len(chans)),
		Groups:   map[string]*model.Group{},
		Members:  map[string][]string{},
		Targets:  map[string]model.TargetRef{},
		Settings: settings,
		LoadedAt: time.Now(),
	}
	for i := range chans {
		c := chans[i]
		c.Config = map[string]string{}
		if len(c.ConfigEnc) > 0 {
			plain, err := e.kr.Decrypt(c.ConfigEnc)
			if err != nil {
				return fmt.Errorf("通道 %s 配置解密失败: %w", c.Name, err)
			}
			if err := json.Unmarshal(plain, &c.Config); err != nil {
				return fmt.Errorf("通道 %s 配置 JSON 损坏: %w", c.Name, err)
			}
		}
		snap.Channels[c.ID] = &c
	}

	groups, err := e.st.ListGroups(ctx)
	if err != nil {
		return fmt.Errorf("读取 groups 失败: %w", err)
	}
	for i := range groups {
		g := groups[i]
		snap.Groups[g.ID] = &g
		snap.Members[g.ID] = g.MemberIDs
	}

	targets, err := e.st.TargetNames(ctx)
	if err != nil {
		return fmt.Errorf("读取 target_names 失败: %w", err)
	}
	// 以业务表为准做一次自检，孤儿行只告警不带入快照（10.1 维护规则）
	for lname, ref := range targets {
		switch ref.Kind {
		case "channel":
			if _, ok := snap.Channels[ref.RefID]; !ok {
				e.log.Warn("target_names 孤儿行（通道已不存在）", "name", lname, "ref_id", ref.RefID)
				continue
			}
		case "group":
			if _, ok := snap.Groups[ref.RefID]; !ok {
				e.log.Warn("target_names 孤儿行（分组已不存在）", "name", lname, "ref_id", ref.RefID)
				continue
			}
		}
		snap.Targets[lname] = ref
	}

	old := e.snap.Load()
	e.snap.Store(snap)

	// 全局 QPS 桶随配置重建
	if old == nil || old.Settings.GlobalQPS != settings.GlobalQPS {
		e.global.Store(ratelimit.NewWithBurst(float64(settings.GlobalQPS)*60, float64(settings.GlobalQPS)))
	}
	logx.SetLevel(settings.LogLevel)
	e.log.Info("配置快照已加载", "channels", len(snap.Channels), "groups", len(snap.Groups),
		"targets", len(snap.Targets), "config_version", settings.ConfigVersion)
	return nil
}

// StartReloadLoop 每 2s 检查 config_version（BR-16-03）。
func (e *Engine) StartReloadLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	t := time.NewTicker(interval)
	go func() {
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				cur := e.snap.Load()
				var v string
				if err := e.st.DB().QueryRowContext(ctx, `SELECT COALESCE(value,'0') FROM settings WHERE key='config_version'`).Scan(&v); err != nil {
					continue
				}
				if v != fmt.Sprint(cur.Settings.ConfigVersion) {
					if err := e.Reload(ctx); err != nil {
						e.log.Error("配置热加载失败，保留旧快照", "err", err)
					}
				}
			}
		}
	}()
}

// TargetViews 供 GET /api/v1/targets（FR-20），只暴露非敏感字段（BR-20-02）。
func (s *Snapshot) TargetViews() []map[string]any {
	out := make([]map[string]any, 0, len(s.Channels)+len(s.Groups))
	for _, c := range s.Channels {
		out = append(out, map[string]any{
			"name": c.Name, "kind": "channel", "type": c.Type,
			"enabled": c.Enabled, "status": c.Status,
		})
	}
	for _, g := range s.Groups {
		total, enabled := 0, 0
		for _, cid := range s.Members[g.ID] {
			total++
			if c, ok := s.Channels[cid]; ok && c.Enabled {
				enabled++
			}
		}
		out = append(out, map[string]any{
			"name": g.Name, "kind": "group", "total_channels": total, "enabled_channels": enabled,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := out[i]["name"].(string)
		b, _ := out[j]["name"].(string)
		return strings.ToLower(a) < strings.ToLower(b)
	})
	return out
}
