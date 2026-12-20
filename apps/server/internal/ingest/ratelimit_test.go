package ingest

import (
	"testing"
	"time"
)

func TestRateLimiterPerKeyWindow(t *testing.T) {
	rl := NewRateLimiter(2)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	rl.SetClock(func() time.Time { return now })
	if ok, _ := rl.Allow("key-a"); !ok {
		t.Fatal("first request should pass")
	}
	if ok, _ := rl.Allow("key-a"); !ok {
		t.Fatal("second request should pass")
	}
	if ok, wait := rl.Allow("key-a"); ok || wait != 60 {
		t.Fatalf("third request should be limited, got ok=%v wait=%d", ok, wait)
	}
	// 其他 Key 独立预算
	if ok, _ := rl.Allow("key-b"); !ok {
		t.Fatal("other key should not be affected")
	}
	now = now.Add(time.Minute)
	if ok, _ := rl.Allow("key-a"); !ok {
		t.Fatal("next window should pass")
	}
}
