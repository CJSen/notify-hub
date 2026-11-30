package contract

import (
	"strings"
	"testing"
)

func TestParseMeta(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantErr     bool
		wantName    string
		wantDisplay string
		wantShort   string
		wantGen     bool
	}{
		{
			name:        "完整字段",
			raw:         `{"name":"qq","display_name":"QQ 机器人","short_name":"QQ","generate":true}`,
			wantName:    "qq",
			wantDisplay: "QQ 机器人",
			wantShort:   "QQ",
			wantGen:     true,
		},
		{
			name:        "generate 缺省视为启用",
			raw:         `{"name":"telegram"}`,
			wantName:    "telegram",
			wantDisplay: "telegram",
			wantShort:   "telegram",
			wantGen:     true,
		},
		{
			name:        "generate false 表示停用",
			raw:         `{"name":"provider_demo","display_name":"示例","generate":false}`,
			wantName:    "provider_demo",
			wantDisplay: "示例",
			wantShort:   "示例",
			wantGen:     false,
		},
		{
			name:        "display 为空回落 name、short 回落 display",
			raw:         `{"name":"adapter_x"}`,
			wantName:    "adapter_x",
			wantDisplay: "adapter_x",
			wantShort:   "adapter_x",
			wantGen:     true,
		},
		{name: "缺少 name", raw: `{"display_name":"x"}`, wantErr: true},
		{name: "name 大写", raw: `{"name":"QQ"}`, wantErr: true},
		{name: "name 含斜杠", raw: `{"name":"a/b"}`, wantErr: true},
		{name: "name 以数字开头", raw: `{"name":"1abc"}`, wantErr: true},
		{name: "非法 JSON", raw: `{`, wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := ParseMeta([]byte(c.raw))
			if c.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际得到 %+v", m)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if m.Name != c.wantName {
				t.Errorf("Name = %q，期望 %q", m.Name, c.wantName)
			}
			if m.DisplayName != c.wantDisplay {
				t.Errorf("DisplayName = %q，期望 %q", m.DisplayName, c.wantDisplay)
			}
			if m.ShortName != c.wantShort {
				t.Errorf("ShortName = %q，期望 %q", m.ShortName, c.wantShort)
			}
			if got := m.GenerateEnabled(); got != c.wantGen {
				t.Errorf("GenerateEnabled() = %v，期望 %v", got, c.wantGen)
			}
			if md := m.ToMetadata(); md.Name != m.Name || md.DisplayName != m.DisplayName {
				t.Errorf("ToMetadata 映射不一致: %+v", md)
			}
		})
	}
}

func TestMustParseMetaPanicsOnInvalid(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("meta.json 非法时应 panic")
		} else if !strings.Contains(strings.ToLower(toString(r)), "meta") {
			t.Errorf("panic 信息应包含来源文件名，实际: %v", r)
		}
	}()
	MustParseMeta([]byte(`{`), "demo/meta.json")
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// channel_type 缺省复用 name 是「复制模板改名不改常量」的关键：
// 只要没显式声明，类型就跟着插件标识走。
func TestParseMetaChannelType(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "缺省等于 name", raw: `{"name":"demo_x"}`, want: "demo_x"},
		{name: "显式覆盖", raw: `{"name":"telegram","channel_type":"telegram_bot"}`, want: "telegram_bot"},
		{name: "非法字符", raw: `{"name":"a","channel_type":"A B"}`, wantErr: true},
		{name: "大写", raw: `{"name":"a","channel_type":"Demo"}`, wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := ParseMeta([]byte(c.raw))
			if c.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际 channel_type = %q", m.ChannelType)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if m.ChannelType != c.want {
				t.Errorf("ChannelType = %q，期望 %q", m.ChannelType, c.want)
			}
		})
	}
}

// Localized 的核心语义：只覆盖写了的字段，其余回退默认值。
// 这条语义是「插件只写差异、不重复一遍中文」的前提。
func TestMetadataLocalized(t *testing.T) {
	md := Metadata{
		DisplayName: "钉钉机器人",
		ShortName:   "钉钉",
		Description: "钉钉企业内部应用机器人",
		I18n: map[string]LocalizedLabel{
			"en": {DisplayName: "DingTalk bot", ShortName: "DT"}, // 故意不译 description
		},
	}

	t.Run("命中语言只覆盖已写字段", func(t *testing.T) {
		got := md.Localized("en")
		if got.DisplayName != "DingTalk bot" || got.ShortName != "DT" {
			t.Errorf("应覆盖 display/short，实际 %+v", got)
		}
		if got.Description != "钉钉企业内部应用机器人" {
			t.Errorf("未覆盖的 description 应回退默认值，实际 %q", got.Description)
		}
	})

	t.Run("未命中语言整体回退", func(t *testing.T) {
		if got := md.Localized("ja"); got.DisplayName != md.DisplayName || got.Description != md.Description {
			t.Errorf("未命中语言应原样返回，实际 %+v", got)
		}
	})

	t.Run("空 lang 走默认", func(t *testing.T) {
		if got := md.Localized(""); got.DisplayName != md.DisplayName {
			t.Errorf("空语言应返回默认值，实际 %+v", got)
		}
	})

	t.Run("大小写不敏感", func(t *testing.T) {
		withRegion := md
		withRegion.I18n = map[string]LocalizedLabel{"en-us": {DisplayName: "DingTalk bot"}}
		if got := withRegion.Localized("EN-US"); got.DisplayName != "DingTalk bot" {
			t.Errorf("语言标签应大小写不敏感，实际 %q", got.DisplayName)
		}
	})

	t.Run("不修改原值", func(t *testing.T) {
		_ = md.Localized("en")
		if md.DisplayName != "钉钉机器人" {
			t.Errorf("Localized 不应修改接收者，实际 %q", md.DisplayName)
		}
	})
}

// i18n 块拼错必须报错而不是静默忽略——否则英文界面会直接露中文，
// 且没有任何信号。
func TestParseMetaI18n(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{
			name: "合法覆盖块",
			raw:  `{"name":"a","i18n":{"en":{"display_name":"Alpha"}}}`,
		},
		{
			name: "只写一个字段也算合法",
			raw:  `{"name":"a","i18n":{"en":{"description":"desc"}}}`,
		},
		{
			name:    "字段名写成驼峰",
			raw:     `{"name":"a","i18n":{"en":{"displayName":"Alpha"}}}`,
			wantErr: true,
		},
		{
			name:    "字段名拼错",
			raw:     `{"name":"a","i18n":{"en":{"descriptionn":"desc"}}}`,
			wantErr: true,
		},
		{
			name:    "语言键写成全称",
			raw:     `{"name":"a","i18n":{"english":{"display_name":"Alpha"}}}`,
			wantErr: true,
		},
		{
			name:    "语言键用下划线",
			raw:     `{"name":"a","i18n":{"en_US":{"display_name":"Alpha"}}}`,
			wantErr: true,
		},
		{
			name:    "空覆盖块",
			raw:     `{"name":"a","i18n":{"en":{}}}`,
			wantErr: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := ParseMeta([]byte(c.raw))
			if c.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际解析成功: %+v", m.I18n)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
		})
	}
}

// ToMetadata 必须把 i18n 透传下去，否则 Localized 在 admin 侧拿不到覆盖表。
func TestToMetadataCarriesI18n(t *testing.T) {
	m := Meta{
		Name: "a", DisplayName: "甲",
		I18n: map[string]LocalizedLabel{"en": {DisplayName: "A"}},
	}
	md := m.ToMetadata()
	if got := md.Localized("en").DisplayName; got != "A" {
		t.Errorf("ToMetadata 未透传 I18n，Localized(en) = %q", got)
	}
}
