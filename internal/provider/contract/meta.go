package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// pluginNamePattern 是插件标识的命名规则。registry 与本包共用同一份定义，
// 避免「生成器放行、注册中心拒绝」这类两处规则漂移。
var pluginNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidPluginName 报告 name 是否满足插件命名规则。
func ValidPluginName(name string) bool { return pluginNamePattern.MatchString(name) }

// Meta 对应插件目录下的 meta.json，是插件身份与展示信息的唯一来源：
// 生成器读它决定是否收录，插件在 New 时读它得到 Name / Metadata。
//
// 同一份文件被两处读取，所以两者不可能不一致——这是把元数据从 Go 代码里
// 抽出来的主要收益。
type Meta struct {
	// Name 是插件标识，必须与目录名、包名一致。
	Name string `json:"name"`
	// DisplayName 是界面展示名；省略时回落为 Name。
	DisplayName string `json:"display_name"`
	// ShortName 是徽标短名；省略时回落为 DisplayName。
	ShortName   string `json:"short_name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Category    string `json:"category"`
	// ChannelType 是 channels.type 的落库值，也是「按类型找发送器」的键
	// （adapter.Registry 以它为唯一索引）。省略时等于 Name——这是默认路径：
	// 复制模板改名后无需再手工同步任何常量，删掉「忘改一处就串号」的可能。
	// 只有类型需要与插件标识脱钩时才显式写（如 telegram → telegram_bot）。
	// 一旦存在存量通道数据，改动它等于让老数据失联。
	ChannelType string `json:"channel_type"`
	// Generate 控制是否被 gen-providers 收录进 register_gen.go。
	// 省略视为 true；显式 false 等于「编译期停用」：不注册、管理页不挂载、
	// 主控 UI 不出现，但代码与通道数据都保留，改回 true 重新生成即可恢复。
	Generate *bool `json:"generate,omitempty"`
	// I18n 是按语言的展示字段覆盖表，键为语言标签（en、zh-CN…）。
	//
	// 上面的 DisplayName / ShortName / Description 是默认值（通常中文），
	// 这里只写差异：某个字段没写就回退默认值。key 是**字段名**而不是译文，
	// 所以改动中文默认值不会让英文失配——这是相对「前端用中文原文当 key」
	// 的关键改进。
	//
	// 解析时会对每个语言块做严格校验：拼错字段名（如 "displayName"）
	// 会在启动时报错，而不是静默失效、英文界面露出中文。
	I18n map[string]LocalizedLabel `json:"i18n,omitempty"`
}

// LocalizedLabel 是 meta.json 中 i18n.<lang> 的覆盖块。
type LocalizedLabel struct {
	DisplayName string `json:"display_name,omitempty"`
	ShortName   string `json:"short_name,omitempty"`
	Description string `json:"description,omitempty"`
}

// langTag 是 i18n 键的格式约束。放宽到 BCP 47 的常见子集即可——
// 目的是拦住 "english"、"en_US" 这类拼错，而不是做完整校验。
var langTag = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// keys 返回覆盖块里非空的字段名，供校验与调试使用。
func (l LocalizedLabel) keys() []string {
	var out []string
	if l.DisplayName != "" {
		out = append(out, "display_name")
	}
	if l.ShortName != "" {
		out = append(out, "short_name")
	}
	if l.Description != "" {
		out = append(out, "description")
	}
	return out
}

// GenerateEnabled 报告插件是否应被收录；字段缺省时为 true。
func (m Meta) GenerateEnabled() bool { return m.Generate == nil || *m.Generate }

// ToMetadata 转成契约层展示结构。Name / DisplayName / ShortName 已由
// ParseMeta 补齐，这里直接映射。
func (m Meta) ToMetadata() Metadata {
	return Metadata{
		Name:        m.Name,
		DisplayName: m.DisplayName,
		ShortName:   m.ShortName,
		Description: m.Description,
		Version:     m.Version,
		Category:    m.Category,
		I18n:        m.I18n,
	}
}

// ParseMeta 解析 meta.json 并补齐可省略字段。
//
// 只做与「能否注册」相关的校验：name 必填且符合命名规则。
// 目录名一致性由生成器校验（它才知道目录名）。
func ParseMeta(raw []byte) (Meta, error) {
	var m Meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return Meta{}, fmt.Errorf("不是合法 JSON: %w", err)
	}
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return Meta{}, errors.New("缺少 name 字段")
	}
	if !ValidPluginName(m.Name) {
		return Meta{}, fmt.Errorf("name %q 不合法（需匹配 ^[a-z][a-z0-9_-]{0,31}$）", m.Name)
	}
	m.DisplayName = strings.TrimSpace(m.DisplayName)
	if m.DisplayName == "" {
		m.DisplayName = m.Name
	}
	m.ShortName = strings.TrimSpace(m.ShortName)
	if m.ShortName == "" {
		m.ShortName = m.DisplayName
	}
	// ChannelType 缺省复用 Name：绝大多数插件不需要写这个字段，
	// 复制改名时也不会遗漏。生成器另行校验跨插件唯一性。
	m.ChannelType = strings.TrimSpace(m.ChannelType)
	if m.ChannelType == "" {
		m.ChannelType = m.Name
	}
	if !ValidPluginName(m.ChannelType) {
		return Meta{}, fmt.Errorf("channel_type %q 不合法（需匹配 ^[a-z][a-z0-9_-]{0,31}$）", m.ChannelType)
	}
	if err := validateI18n(raw); err != nil {
		return Meta{}, err
	}
	return m, nil
}

// validateI18n 严格校验 i18n 块：语言标签格式、字段名拼写、块是否为空。
//
// 为什么要重新解一遍：json.Unmarshal 遇到未知字段是静默忽略的，
// 把 display_name 误写成 displayName 会「解析成功但翻译不生效」——
// 英文界面又露出中文，而且没有任何信号。这里用 DisallowUnknownFields
// 把它变成启动期报错（MustParseMeta 会 panic），问题在开发时就暴露。
func validateI18n(raw []byte) error {
	var probe struct {
		I18n map[string]json.RawMessage `json:"i18n"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return fmt.Errorf("i18n 块不是合法 JSON: %w", err)
	}
	for lang, blob := range probe.I18n {
		if !langTag.MatchString(lang) {
			return fmt.Errorf("i18n 键 %q 不是合法语言标签（应写成 en、zh-CN 这类形式）", lang)
		}
		dec := json.NewDecoder(bytes.NewReader(blob))
		dec.DisallowUnknownFields()
		var ov LocalizedLabel
		if err := dec.Decode(&ov); err != nil {
			return fmt.Errorf("i18n.%s 字段不合法（只支持 display_name / short_name / description）: %w", lang, err)
		}
		if len(ov.keys()) == 0 {
			return fmt.Errorf("i18n.%s 是空块（三个展示字段至少要覆盖一个，否则整块可删）", lang)
		}
	}
	return nil
}

// MustParseMeta 供插件在 New 中使用。
//
// meta.json 经 go:embed 编译进二进制，解析失败只可能是开发期改错文件；
// 此时 panic 比静默退化成空元数据更容易定位。
func MustParseMeta(raw []byte, source string) Meta {
	m, err := ParseMeta(raw)
	if err != nil {
		panic(fmt.Sprintf("解析 %s 失败: %v", source, err))
	}
	return m
}
