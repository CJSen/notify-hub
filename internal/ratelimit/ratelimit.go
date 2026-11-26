package ratelimit

import (
	"context"
	"sync"
	"time"
)

// Bucket 是经典令牌桶：容量 = 每分钟速率（最多攒 1 分钟的量），按时间线性补充。
type Bucket struct {
	mu        sync.Mutex
	perSecond float64
	capacity  float64
	tokens    float64
	last      time.Time
}

func New(perMinute float64) *Bucket {
	return NewWithBurst(perMinute, perMinute)
}

// NewWithBurst 用于全局 QPS：速率与突发容量分离（默认桶容量 = 1 秒的量）。
func NewWithBurst(perMinute, burst float64) *Bucket {
	if perMinute <= 0 {
		perMinute = 1
	}
	if burst <= 0 {
		burst = 1
	}
	return &Bucket{
		perSecond: perMinute / 60.0,
		capacity:  burst,
		tokens:    burst,
		last:      time.Now(),
	}
}

// Take 尝试取一个令牌，最多等待 maxWait（BR-07-08）。
// 返回实际等待时长；ok=false 表示等待上限内拿不到。
func (b *Bucket) Take(ctx context.Context, maxWait time.Duration) (time.Duration, bool) {
	deadline := time.Now().Add(maxWait)
	var waited time.Duration
	for {
		b.mu.Lock()
		now := time.Now()
		b.tokens += now.Sub(b.last).Seconds() * b.perSecond
		if b.tokens > b.capacity {
			b.tokens = b.capacity
		}
		b.last = now
		if b.tokens >= 1 {
			b.tokens--
			b.mu.Unlock()
			return waited, true
		}
		need := time.Duration((1 - b.tokens) / b.perSecond * float64(time.Second))
		b.mu.Unlock()

		if need <= 0 {
			need = time.Millisecond
		}
		if now.Add(need).After(deadline) {
			return waited, false
		}
		timer := time.NewTimer(need)
		select {
		case <-ctx.Done():
			timer.Stop()
			return waited, false
		case <-timer.C:
			waited += need
		}
	}
}

// Reset 供管理员调低速率后立即生效。
func (b *Bucket) Reset(perMinute float64) {
	if perMinute <= 0 {
		return
	}
	b.mu.Lock()
	b.perSecond = perMinute / 60.0
	b.capacity = perMinute
	if b.tokens > b.capacity {
		b.tokens = b.capacity
	}
	b.mu.Unlock()
}

// Registry 按 key 缓存桶（QQ 用 target_id 作 key，TG 用 chat_id）。
type Registry struct {
	mu      sync.Mutex
	buckets map[string]*Bucket
}

func NewRegistry() *Registry { return &Registry{buckets: map[string]*Bucket{}} }

func (r *Registry) Get(key string, perMinute float64) *Bucket {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.buckets[key]
	if !ok {
		b = New(perMinute)
		r.buckets[key] = b
	}
	return b
}

func (r *Registry) Reset(key string, perMinute float64) {
	r.mu.Lock()
	b, ok := r.buckets[key]
	r.mu.Unlock()
	if ok {
		b.Reset(perMinute)
	}
}

func (r *Registry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.buckets)
}
