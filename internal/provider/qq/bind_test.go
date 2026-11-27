package qq

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// encryptSecret 复刻服务端加密：nonce(12) || ciphertext || tag(16)，整体 base64。
func encryptSecret(t *testing.T, key []byte, plain string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	sealed := gcm.Seal(nil, nonce, []byte(plain), nil) // ciphertext || tag
	return base64.StdEncoding.EncodeToString(append(nonce, sealed...))
}

func TestStartAndPollCompleted(t *testing.T) {
	var key []byte
	var pollCount int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/lite/create_bind_task":
			if r.Method != http.MethodPost || !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
				t.Errorf("create 请求异常: %s %s", r.Method, r.Header.Get("Content-Type"))
			}
			var b struct {
				Key string `json:"key"`
			}
			if err := json.Unmarshal(raw, &b); err != nil {
				t.Errorf("create body = %s", raw)
			}
			k, err := base64.StdEncoding.DecodeString(b.Key)
			if err != nil || len(k) != 32 {
				t.Errorf("bind_key 非法: %q %v", b.Key, err)
			}
			key = k
			json.NewEncoder(w).Encode(map[string]any{
				"retcode": 0, "msg": "", "data": map[string]any{"task_id": "T1"},
			})
		case "/lite/poll_bind_result":
			var b struct {
				TaskID string `json:"task_id"`
			}
			json.Unmarshal(raw, &b)
			if b.TaskID != "T1" {
				t.Errorf("task_id = %q", b.TaskID)
			}
			if atomic.AddInt32(&pollCount, 1) == 1 {
				json.NewEncoder(w).Encode(map[string]any{
					"retcode": 0, "data": map[string]any{"status": 1},
				})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"retcode": 0, "data": map[string]any{
					"status":             2,
					"bot_appid":          "1020001",
					"bot_encrypt_secret": encryptSecret(t, key, "s3cret-value"),
				},
			})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	t.Setenv("NH_QQ_BIND_HOST", srv.URL)

	m := NewBinder(srv.Client())
	ctx := context.Background()
	taskID, qrURL, png, interval, err := m.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if taskID != "T1" {
		t.Fatalf("task_id = %q", taskID)
	}
	if !strings.Contains(qrURL, "/qqbot/openclaw/connect.html?task_id=T1&_wv=2") {
		t.Fatalf("qr url = %q", qrURL)
	}
	if !strings.HasPrefix(png, "data:image/png;base64,") || len(png) < 200 {
		t.Fatalf("qr png 前缀异常，长度 %d", len(png))
	}
	if interval != 2 {
		t.Fatalf("interval = %d", interval)
	}

	status, appID, secret, _, err := m.Poll(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if status != StatusPending || appID != "" || secret != "" {
		t.Fatalf("首次轮询 status=%q appid=%q secret=%q", status, appID, secret)
	}

	status, appID, secret, _, err = m.Poll(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if status != StatusCompleted || appID != "1020001" || secret != "s3cret-value" {
		t.Fatalf("status=%q appid=%q secret=%q", status, appID, secret)
	}

	// 完成后任务被回收，密钥不能再取一次
	if _, _, _, _, err := m.Poll(ctx, taskID); err == nil {
		t.Fatal("完成后应回收任务")
	}
}

func TestPollExpired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lite/create_bind_task" {
			json.NewEncoder(w).Encode(map[string]any{"retcode": 0, "data": map[string]any{"task_id": "T2"}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"retcode": 0, "data": map[string]any{"status": 3}})
	}))
	defer srv.Close()
	t.Setenv("NH_QQ_BIND_HOST", srv.URL)

	m := NewBinder(srv.Client())
	ctx := context.Background()
	taskID, _, _, _, err := m.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	status, appID, secret, msg, err := m.Poll(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if status != StatusExpired || appID != "" || secret != "" || msg == "" {
		t.Fatalf("status=%q appid=%q secret=%q msg=%q", status, appID, secret, msg)
	}
	if _, _, _, _, err := m.Poll(ctx, taskID); err == nil {
		t.Fatal("过期后应回收任务")
	}
}

func TestPollLocalTTL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"retcode": 0, "data": map[string]any{"task_id": "T3"}})
	}))
	defer srv.Close()
	t.Setenv("NH_QQ_BIND_HOST", srv.URL)

	m := NewBinder(srv.Client())
	ctx := context.Background()
	taskID, _, _, _, err := m.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 本地超时（10 分钟）后不再请求远端
	m.now = func() time.Time { return time.Now().Add(taskTTL + time.Minute) }
	status, _, _, _, err := m.Poll(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if status != StatusExpired {
		t.Fatalf("status = %q", status)
	}
}

func TestRetcodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"retcode": 10007, "msg": "key invalid"})
	}))
	defer srv.Close()
	t.Setenv("NH_QQ_BIND_HOST", srv.URL)

	m := NewBinder(srv.Client())
	if _, _, _, _, err := m.Start(context.Background()); err == nil {
		t.Fatal("retcode != 0 应报错")
	} else if !strings.Contains(err.Error(), "10007") || !strings.Contains(err.Error(), "key invalid") {
		t.Fatalf("错误信息 = %v", err)
	}
}

func TestSecretNeverInErrors(t *testing.T) {
	// 服务端返回损坏的密文：错误信息不能包含密文或密钥
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lite/create_bind_task" {
			json.NewEncoder(w).Encode(map[string]any{"retcode": 0, "data": map[string]any{"task_id": "T4"}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"retcode": 0, "data": map[string]any{
			"status": 2, "bot_appid": "1", "bot_encrypt_secret": "QUJD",
		}})
	}))
	defer srv.Close()
	t.Setenv("NH_QQ_BIND_HOST", srv.URL)

	m := NewBinder(srv.Client())
	ctx := context.Background()
	taskID, _, _, _, err := m.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _, secret, _, err := m.Poll(ctx, taskID)
	if err == nil {
		t.Fatal("密文不合法应报错")
	}
	if secret != "" || strings.Contains(err.Error(), "QUJD") {
		t.Fatalf("错误信息泄露了密钥材料: %v", err)
	}
}

func TestDecryptSecretRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	enc := encryptSecret(t, key, "app-secret")
	got, err := decryptSecret(key, enc)
	if err != nil {
		t.Fatal(err)
	}
	if got != "app-secret" {
		t.Fatalf("got %q", got)
	}
	if _, err := decryptSecret(key, "QUJD"); err == nil {
		t.Fatal("过短的密文应报错")
	}
	if _, err := decryptSecret(key, "!!not-base64!!"); err == nil {
		t.Fatal("非法 base64 应报错")
	}
}

func TestCancelAndUnknownTask(t *testing.T) {
	t.Setenv("NH_QQ_BIND_HOST", "q.qq.com")
	m := NewBinder(nil)
	if _, _, _, _, err := m.Poll(context.Background(), "nope"); err == nil {
		t.Fatal("未知 task 应报错")
	}
	if err := m.Cancel("nope"); err != nil {
		t.Fatal(err)
	}
	if got := m.baseURL(); got != "https://q.qq.com" {
		t.Fatalf("baseURL = %q", got)
	}
}
