package mask

import "testing"

func TestSecret(t *testing.T) {
	secret := []string{
		"app_secret", "secret", "token", "bot_token", "password",
		"api_key", "client_secret", "app_key",
		"auth_token", "signing_key", "hook_secret", "smtp_password", "x_apikey",
	}
	for _, k := range secret {
		if !Secret(k) {
			t.Errorf("Secret(%q) = false，期望 true", k)
		}
	}
	plain := []string{"webhook_url", "chat_id", "target_id", "thread_id", "disable_preview", "", "keyword"}
	for _, k := range plain {
		if Secret(k) {
			t.Errorf("Secret(%q) = true，期望 false", k)
		}
	}
}

func TestCapability(t *testing.T) {
	for _, k := range []string{"webhook_url", "callback_url", "dingtalk_webhook"} {
		if !Capability(k) {
			t.Errorf("Capability(%q) = false，期望 true", k)
		}
	}
	if Capability("chat_id") {
		t.Error("chat_id 不应被视为凭证地址")
	}
}

func TestRedactWith(t *testing.T) {
	cfg := map[string]string{
		"webhook_url": "https://example.com/hook",
		"auth_token":  "t-123",
		"custom":      "c-1",
		"target_id":   "42",
	}
	got := RedactWith(cfg, []string{"custom"})
	want := map[string]string{
		"webhook_url": "***",
		"auth_token":  "***",
		"custom":      "***",
		"target_id":   "42",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q，期望 %q", k, got[k], v)
		}
	}
	// 空值保持空，避免把「未配置」显示成「已配置」。
	if v := Redact(map[string]string{"token": ""})["token"]; v != "" {
		t.Errorf("空密钥应保持空，实际 %q", v)
	}
	// 不得修改入参。
	if cfg["auth_token"] != "t-123" {
		t.Error("Redact 不应修改入参")
	}
}
