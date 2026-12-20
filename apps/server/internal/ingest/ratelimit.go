package ingest

import (
	"sync"
	"time"
)

type rateWindow struct {
	start time.Time
	count int
}

// RateLimiter 是按 Key/范围维度的简单固定窗口限流器。
// 单项目过载不会耗尽其他项目预算，因为桶按不可变 Key 范围隔离。
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	now     func() time.Time
	windows map[string]*rateWindow
}

func NewRateLimiter(limit int) *RateLimiter {
	return &RateLimiter{limit: limit, now: time.Now, windows: make(map[string]*rateWindow)}
}

// Allow 返回是否允许当前请求及需要等待的秒数（Retry-After）。
func (r *RateLimiter) Allow(key string) (bool, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	w, ok := r.windows[key]
	if !ok || now.Sub(w.start) >= time.Minute {
		r.windows[key] = &rateWindow{start: now, count: 1}
		return true, 0
	}
	if w.count >= r.limit {
		remaining := time.Minute - now.Sub(w.start)
		wait := int((remaining + time.Second - 1) / time.Second)
		if wait < 1 {
			wait = 1
		}
		return false, wait
	}
	w.count++
	return true, 0
}

// SetClock 仅供测试注入时钟。
func (r *RateLimiter) SetClock(fn func() time.Time) { r.now = fn }
