package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"sync"
	"time"
)

// authGuard 承担 Bearer 校验与失败限速（BR-02-03/05）。
type authGuard struct {
	mu sync.Mutex
	m  map[string]*failEntry
}

type failEntry struct {
	count        int
	windowStart  time.Time
	blockedUntil time.Time
}

func newAuthGuard() *authGuard { return &authGuard{m: map[string]*failEntry{}} }

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// verify 常量时间比较 sha256(token) 与库中摘要。
func verifyToken(token, storedHash string) bool {
	if storedHash == "" {
		return false
	}
	want, err := hex.DecodeString(storedHash)
	if err != nil || len(want) == 0 {
		return false
	}
	got, err := hex.DecodeString(hashToken(token))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

const (
	failWindow  = time.Minute
	failLimit   = 20
	blockPeriod = 5 * time.Minute
)

func (g *authGuard) blocked(ip string, now time.Time) (bool, time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.m[ip]
	if !ok {
		return false, 0
	}
	if now.Before(e.blockedUntil) {
		return true, e.blockedUntil.Sub(now)
	}
	if now.Sub(e.windowStart) > failWindow {
		delete(g.m, ip)
	}
	return false, 0
}

func (g *authGuard) fail(ip string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.m[ip]
	if !ok || now.Sub(e.windowStart) > failWindow {
		e = &failEntry{windowStart: now}
		g.m[ip] = e
	}
	e.count++
	if e.count >= failLimit {
		e.blockedUntil = now.Add(blockPeriod)
	}
	if len(g.m) > 5000 {
		for k, v := range g.m {
			if now.Sub(v.windowStart) > blockPeriod && now.After(v.blockedUntil) {
				delete(g.m, k)
			}
		}
	}
}

func (g *authGuard) reset(ip string) {
	g.mu.Lock()
	delete(g.m, ip)
	g.mu.Unlock()
}
