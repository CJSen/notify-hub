package model

import (
	"strconv"
	"strings"
	"time"
)

// ParseSettings 把 settings 键值对解析为类型化结构，缺失项回落到默认值。
func ParseSettings(raw map[string]string) Settings {
	get := func(k string) string {
		if v, ok := raw[k]; ok {
			return v
		}
		return Defaults()[k]
	}
	atoi := func(k string) int { n, _ := strconv.Atoi(strings.TrimSpace(get(k))); return n }
	atob := func(k string) bool { b, _ := strconv.ParseBool(strings.TrimSpace(get(k))); return b }

	s := Settings{
		CallTokenHash:     raw["call_token_hash"],
		FallbackChannelID: strings.TrimSpace(get("fallback_channel_id")),
		RetryMax:          atoi("retry_max"),
		RetryBackoff:      parseBackoff(get("retry_backoff")),
		ChannelTimeout:    time.Duration(atoi("channel_timeout_ms")) * time.Millisecond,
		ChannelBudget:     time.Duration(atoi("channel_budget_ms")) * time.Millisecond,
		WaitLow:           time.Duration(atoi("wait_low_ms")) * time.Millisecond,
		WaitNormal:        time.Duration(atoi("wait_normal_ms")) * time.Millisecond,
		WaitHigh:          time.Duration(atoi("wait_high_ms")) * time.Millisecond,
		WaitDefaultLevel:  strings.TrimSpace(get("wait_default_level")),
		GlobalQPS:         atoi("global_qps"),
		LogLevel:          strings.TrimSpace(get("log_level")),
		RetentionDays:     atoi("retention_days"),
		TrustProxy:        atob("trust_proxy"),
		LogContent:        atob("log_content"),
		DedupEnabled:      atob("dedup_enabled"),
		DedupWindow:       time.Duration(atoi("dedup_window_s")) * time.Second,
		DedupMax:          atoi("dedup_max"),
		ConfigVersion:     int64(atoi("config_version")),
		SetupDone:         atob("setup_done"),
		ProbeEnabled:      atob("probe_enabled"),
		ProbePeriod:       strings.TrimSpace(get("probe_period")),
		ProbeTime:         strings.TrimSpace(get("probe_time")),
		ProbeWeekday:      atoi("probe_weekday"),
		ProbeMonthday:     atoi("probe_monthday"),
		ProbeContent:      get("probe_content"),
		ProbeLastAt:       int64(atoi("probe_last_at")),
		ProbeLastStatus:   strings.TrimSpace(get("probe_last_status")),
	}
	if s.ChannelTimeout <= 0 {
		s.ChannelTimeout = 5 * time.Second
	}
	if s.ChannelBudget <= 0 {
		s.ChannelBudget = 15 * time.Second
	}
	if s.GlobalQPS <= 0 {
		s.GlobalQPS = 10
	}
	if s.RetryMax < 0 {
		s.RetryMax = 0
	}
	if s.DedupWindow <= 0 {
		s.DedupWindow = 60 * time.Second
	}
	if s.DedupMax <= 0 {
		s.DedupMax = 3
	}
	if len(s.RetryBackoff) == 0 {
		s.RetryBackoff = []time.Duration{time.Second, 3 * time.Second}
	}
	return s
}

func parseBackoff(v string) []time.Duration {
	var out []time.Duration
	for _, p := range strings.Split(v, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		d, err := time.ParseDuration(p)
		if err != nil || d < 0 {
			continue
		}
		out = append(out, d)
	}
	return out
}
