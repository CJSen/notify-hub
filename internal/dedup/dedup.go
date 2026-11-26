package dedup

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sync"
	"time"
)

// Counter 进程内滑动窗口重复内容抑制（FR-19 / BR-19-07，不落库、重启清零）。
type Counter struct {
	mu sync.Mutex
	m  map[string]*window
}

type window struct {
	times []time.Time
}

func New() *Counter { return &Counter{m: map[string]*window{}} }

// Key 抑制键 = sha256(target|title|content|link)（BR-19-02）。
func Key(target, title, content, link string) string {
	sum := sha256.Sum256([]byte(target + "|" + title + "|" + content + "|" + link))
	return hex.EncodeToString(sum[:])
}

// Allow 返回是否放行。第 n+1 次请求 count 为已发生次数，attempt 为本次序号。
func (c *Counter) Allow(key string, now time.Time, win time.Duration, max int) (allowed bool, retryAfter time.Duration, count int) {
	if win <= 0 || max <= 0 {
		return true, 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	w, ok := c.m[key]
	if !ok {
		if len(c.m) > 20000 {
			c.pruneLocked(now, win)
		}
		w = &window{}
		c.m[key] = w
	}
	cut := now.Add(-win)
	i := 0
	for i < len(w.times) && !w.times[i].After(cut) {
		i++
	}
	if i > 0 {
		w.times = append(w.times[:0], w.times[i:]...)
	}
	count = len(w.times)
	if count >= max {
		oldest := w.times[0]
		remain := win - now.Sub(oldest)
		if remain < time.Second {
			remain = time.Second
		}
		return false, time.Duration(math.Ceil(remain.Seconds())) * time.Second, count
	}
	w.times = append(w.times, now)
	return true, 0, count
}

func (c *Counter) pruneLocked(now time.Time, win time.Duration) {
	for k, w := range c.m {
		if len(w.times) == 0 || now.Sub(w.times[len(w.times)-1]) > win {
			delete(c.m, k)
		}
	}
}

// Reset 清空（测试与关闭抑制时使用）。
func (c *Counter) Reset() {
	c.mu.Lock()
	c.m = map[string]*window{}
	c.mu.Unlock()
}
