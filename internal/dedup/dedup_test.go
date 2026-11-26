package dedup

import (
	"testing"
	"time"
)

func TestAllowSlidingWindow(t *testing.T) {
	c := New()
	now := time.Now()
	for i := 1; i <= 3; i++ {
		ok, _, count := c.Allow("k", now, time.Minute, 3)
		if !ok || count != i-1 {
			t.Fatalf("第 %d 次应放行 (count=%d)", i, count)
		}
	}
	ok, retry, count := c.Allow("k", now, time.Minute, 3)
	if ok {
		t.Fatal("第 4 次应被抑制")
	}
	if count != 3 || retry < time.Second || retry > time.Minute {
		t.Fatalf("count=%d retry=%v", count, retry)
	}
	// 窗口滑过后重新放行
	if ok, _, _ := c.Allow("k", now.Add(61*time.Second), time.Minute, 3); !ok {
		t.Fatal("窗口过后应放行")
	}
	// 不同 key 互不影响
	if ok, _, _ := c.Allow("k2", now, time.Minute, 3); !ok {
		t.Fatal("不同 key 应独立计数")
	}
}

func TestDisabled(t *testing.T) {
	c := New()
	for i := 0; i < 10; i++ {
		if ok, _, _ := c.Allow("k", time.Now(), 0, 0); !ok {
			t.Fatal("窗口/上限为 0 时应全部放行")
		}
	}
}
