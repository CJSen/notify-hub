// 扫码创建 / 绑定机器人：复刻 q.qq.com 的绑定流程。
// 本地生成 bind_key，服务端只在内存里保存 task_id → bind_key，用于解密返回的 AppSecret。
// 上游 /lite/* 与 connect.html 都不是本产品契约（PRD BR-27-18），变更时只改本文件。

package qq

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	defaultHost     = "q.qq.com"
	defaultInterval = 2
	taskTTL         = 10 * time.Minute
	maxRespBody     = 16 << 10
	qrSize          = 320
)

// 绑定任务状态（对前端暴露的取值）。
const (
	StatusPending   = "pending"
	StatusCompleted = "completed"
	StatusExpired   = "expired"
)

var (
	// ErrTaskNotFound 本地没有这个 task（未创建、已回收或跨进程重启）。
	ErrTaskNotFound = errors.New("bind_task_not_found")
	// ErrBadCredential 绑定服务返回错误或结果不可用。
	ErrBadCredential = errors.New("bind_failed")
)

// Binder 维护扫码绑定任务。
type Binder struct {
	host string
	hc   *http.Client

	mu    sync.Mutex
	tasks map[string]*task
	now   func() time.Time
}

type task struct {
	key       []byte // 32 字节 AES-256 密钥，绝不下发前端
	createdAt time.Time
}

// NewBinder 创建 Binder；host 可用 NH_QQ_BIND_HOST 覆盖（默认 q.qq.com，可带 scheme 便于联调）。
func NewBinder(hc *http.Client) *Binder {
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	host := strings.TrimSpace(os.Getenv("NH_QQ_BIND_HOST"))
	if host == "" {
		host = defaultHost
	}
	return &Binder{host: host, hc: hc, tasks: map[string]*task{}, now: time.Now}
}

func (m *Binder) baseURL() string {
	h := strings.TrimRight(m.host, "/")
	if strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "https://") {
		return h
	}
	return "https://" + h
}

// Start 创建一个绑定任务，返回 task_id、二维码跳转链接、二维码 PNG 的 data URL 与建议轮询间隔（秒）。
func (m *Binder) Start(ctx context.Context) (taskID, qrURL, qrPNGDataURL string, interval int, err error) {
	m.prune()

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", "", "", 0, err
	}

	var data createData
	retcode, msg, err := m.call(ctx, "/lite/create_bind_task", map[string]any{
		"key": base64.StdEncoding.EncodeToString(key),
	}, &data)
	if err != nil {
		return "", "", "", 0, err
	}
	if retcode != 0 {
		return "", "", "", 0, wrapRetcode("创建绑定任务失败", retcode, msg)
	}
	if strings.TrimSpace(data.TaskID) == "" {
		return "", "", "", 0, wrapRetcode("创建绑定任务失败", retcode, "返回缺少 task_id")
	}

	qrURL = m.baseURL() + "/qqbot/openclaw/connect.html?task_id=" +
		url.QueryEscape(data.TaskID) + "&_wv=2"

	png, err := qrcode.Encode(qrURL, qrcode.Medium, qrSize)
	if err != nil {
		return "", "", "", 0, err
	}

	m.mu.Lock()
	m.tasks[data.TaskID] = &task{key: key, createdAt: m.now()}
	m.mu.Unlock()

	return data.TaskID, qrURL, "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), defaultInterval, nil
}

// Poll 查询绑定结果：pending / completed（含 appID 与解密后的 secret）/ expired。
func (m *Binder) Poll(ctx context.Context, taskID string) (status, appID, secret, msg string, err error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "", "", "", "", ErrTaskNotFound
	}
	m.mu.Lock()
	t := m.tasks[taskID]
	now := m.now()
	m.mu.Unlock()
	if t == nil {
		return "", "", "", "", ErrTaskNotFound
	}
	if now.Sub(t.createdAt) > taskTTL {
		m.drop(taskID)
		return StatusExpired, "", "", "二维码已过期，请重新获取", nil
	}

	var data pollData
	retcode, rmsg, err := m.call(ctx, "/lite/poll_bind_result", map[string]any{"task_id": taskID}, &data)
	if err != nil {
		return "", "", "", "", err
	}
	if retcode != 0 {
		return "", "", "", "", wrapRetcode("查询绑定结果失败", retcode, rmsg)
	}

	switch data.Status {
	case 2:
		if strings.TrimSpace(data.BotAppID) == "" || strings.TrimSpace(data.BotEncryptSecret) == "" {
			return "", "", "", "", wrapRetcode("绑定结果不完整，请重新扫码", retcode, "")
		}
		plain, derr := decryptSecret(t.key, data.BotEncryptSecret)
		if derr != nil {
			return "", "", "", "", wrapRetcode("解密机器人密钥失败，请重新扫码", retcode, "")
		}
		m.drop(taskID)
		return StatusCompleted, strings.TrimSpace(data.BotAppID), plain, rmsg, nil
	case 3:
		m.drop(taskID)
		return StatusExpired, "", "", "二维码已过期，请重新获取", nil
	default: // 0 / 1 及其它未知值都当 pending
		return StatusPending, "", "", rmsg, nil
	}
}

// Cancel 丢弃本地任务（前端关闭弹层时调用）。
func (m *Binder) Cancel(taskID string) error {
	m.drop(strings.TrimSpace(taskID))
	return nil
}

func (m *Binder) drop(taskID string) {
	m.mu.Lock()
	delete(m.tasks, taskID)
	m.mu.Unlock()
}

// prune 清理过期任务，避免内存累积。
func (m *Binder) prune() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for id, t := range m.tasks {
		if now.Sub(t.createdAt) > taskTTL {
			delete(m.tasks, id)
		}
	}
}

type createData struct {
	TaskID string `json:"task_id"`
}

type pollData struct {
	Status           int    `json:"status"`
	BotAppID         string `json:"bot_appid"`
	BotEncryptSecret string `json:"bot_encrypt_secret"`
}

type envelope struct {
	Retcode int             `json:"retcode"`
	Msg     string          `json:"msg"`
	Data    json.RawMessage `json:"data"`
}

// call 发一次 POST；返回 retcode/msg，仅传输或解析失败才返回 error。
func (m *Binder) call(ctx context.Context, path string, body any, out any) (int, string, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL()+path, bytes.NewReader(buf))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := m.hc.Do(req)
	if err != nil {
		return 0, "", wrapRetcode("无法访问 QQ 绑定服务，请检查服务器网络与 IP 白名单", 0, err.Error())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))

	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		if resp.StatusCode/100 != 2 {
			return 0, "", wrapRetcode("绑定服务返回异常", resp.StatusCode, "")
		}
		return 0, "", wrapRetcode("绑定服务返回内容无法解析", resp.StatusCode, "")
	}
	if env.Retcode != 0 {
		return env.Retcode, env.Msg, nil
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return 0, "", wrapRetcode("绑定服务返回内容无法解析", resp.StatusCode, "")
		}
	}
	return 0, env.Msg, nil
}

// decryptSecret AES-256-GCM 解密：raw = nonce(12) || ciphertext || tag(16)。
func decryptSecret(key []byte, encrypted string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encrypted))
	if err != nil {
		return "", err
	}
	if len(raw) < 12+16+1 {
		return "", errors.New("ciphertext too short")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := raw[:12]
	sealed := make([]byte, 0, len(raw)-12)
	sealed = append(sealed, raw[12:]...)
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// wrapRetcode 生成不含任何密钥材料的错误。
func wrapRetcode(prefix string, code int, msg string) error {
	var b strings.Builder
	b.WriteString(prefix)
	if code != 0 {
		b.WriteString("（retcode=")
		b.WriteString(strconv.Itoa(code))
		b.WriteString("）")
	}
	if msg = strings.TrimSpace(msg); msg != "" {
		b.WriteString("：")
		b.WriteString(msg)
	}
	return &BindError{msg: b.String()}
}

// BindError 携带可直接展示给管理员的错误文案。
type BindError struct{ msg string }

func (e *BindError) Error() string { return e.msg }
func (e *BindError) Unwrap() error { return ErrBadCredential }
