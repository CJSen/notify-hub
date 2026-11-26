package ratelimit

import (
	"context"
	"testing"
	"time"
)

func TestBucketBurstThenWait(t *testing.T) {
	b := New(60) // 60/分 = 1/秒，容量 60
	for i := 0; i < 60; i++ {
		if _, ok := b.Take(context.Background(), 0); !ok {
			t.Fatalf("第 %d 个令牌应立即可用", i+1)
		}
	}
	// 桶空，wait=0 立刻失败
	if _, ok := b.Take(context.Background(), 0); ok {
		t.Fatal("桶空且不等待时应失败")
	}
	// 等 1.2s 应能拿到 1 个
	start := time.Now()
	if _, ok := b.Take(context.Background(), 1500*time.Millisecond); !ok {
		t.Fatal("等待后应拿到令牌")
	}
	if d := time.Since(start); d < 500*time.Millisecond {
		t.Fatalf("等待时间异常: %v", d)
	}
}

func TestBucketRespectsContext(t *testing.T) {
	b := New(6) // 10s 补 1 个
	for i := 0; i < 6; i++ {
		b.Take(context.Background(), 0)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, ok := b.Take(ctx, 10*time.Second); ok {
		t.Fatal("ctx 超时应返回失败")
	}
	if time.Since(start) > time.Second {
		t.Fatal("未及时响应 ctx 取消")
	}
}

func TestRegistryKeyed(t *testing.T) {
	r := NewRegistry()
	a := r.Get("g1", 60)
	b := r.Get("g2", 60)
	if a == b {
		t.Fatal("不同 key 应使用不同桶")
	}
	if r.Get("g1", 60) != a {
		t.Fatal("同 key 应复用桶")
	}
}
