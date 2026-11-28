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
