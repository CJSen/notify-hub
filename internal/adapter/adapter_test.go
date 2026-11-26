package adapter

import (
	"strings"
	"testing"
)

func TestBuildText(t *testing.T) {
	cases := []struct {
		in   Message
		want string
	}{
		{Message{Title: "t", Content: "c", Link: "https://a.b"}, "【t】\nc\n\nhttps://a.b"},
		{Message{Title: "t", Content: "c"}, "【t】\nc"},
		{Message{Content: "c", Link: "https://a.b"}, "c\n\nhttps://a.b"},
		{Message{Content: "c"}, "c"},
	}
	for _, c := range cases {
		if got := BuildText(c.in); got != c.want {
			t.Fatalf("BuildText(%+v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTruncateRuneBoundary(t *testing.T) {
	// 不截断
	if got, tr := Truncate("短内容", 100, false); tr || got != "短内容" {
		t.Fatalf("got %q tr=%v", got, tr)
	}
	// 截断：不得出现半个汉字
	got, tr := Truncate(strings.Repeat("汉", 50), 20, false)
	if !tr {
		t.Fatal("应标记截断")
	}
	if len([]rune(got)) > 20 {
		t.Fatalf("截断后 %d 字符超上限", len([]rune(got)))
	}
	if !strings.HasSuffix(got, "…（内容已截断）") {
		t.Fatalf("缺少提示: %q", got)
	}
	// 有 link 时用省略号
	got, _ = Truncate(strings.Repeat("a", 50), 20, true)
	if !strings.HasSuffix(got, "…") || strings.Contains(got, "内容已截断") {
		t.Fatalf("有链接时应仅用省略号: %q", got)
	}
	// emoji 不能被切半
	got, _ = Truncate(strings.Repeat("🎉", 30), 10, false)
	if len([]rune(got)) > 10 {
		t.Fatalf("emoji 截断异常: %q", got)
	}
}

func TestErrorCodeMapping(t *testing.T) {
	if c := ErrorCode(NewError(ErrConfig, 401, "", "x")); c != "config_error" {
		t.Fatalf("got %s", c)
	}
	if c := ErrorCode(NewError(ErrRetryable, 429, "", "x")); c != "rate_limited" {
		t.Fatalf("got %s", c)
	}
	if c := ErrorCode(NewError(ErrInvalid, 404, "", "x")); c != "invalid_target" {
		t.Fatalf("got %s", c)
	}
	if c := ErrorCode(NewError(ErrContent, 400, "", "x")); c != "content_rejected" {
		t.Fatalf("got %s", c)
	}
	if c := ErrorCode(errPlain); c != "internal" {
		t.Fatalf("got %s", c)
	}
}

var errPlain = errString("boom")

type errString string

func (e errString) Error() string { return string(e) }
