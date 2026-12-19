package cache

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestRedisRoundTrip 在配置了 ST_REDIS_ADDR 时对真实 Redis 验证三个原子操作。
// 未配置时跳过，保证 go test ./... 在无 Redis 环境仍可通过。
func TestRedisRoundTrip(t *testing.T) {
	if os.Getenv("ST_REDIS_ADDR") == "" {
		t.Skip("未设置 ST_REDIS_ADDR，跳过 Redis 集成测试")
	}
	s := New()
	defer s.Close()
	ctx := context.Background()

	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping 失败：%v", err)
	}

	// Set + Take：一次性消费语义
	key := "st:test:puzzle:" + time.Now().Format("150405.000000")
	if err := s.Set(ctx, key, "digest-value", time.Minute); err != nil {
		t.Fatalf("Set 失败：%v", err)
	}
	v, err := s.Take(ctx, key)
	if err != nil || v != "digest-value" {
		t.Fatalf("Take 得到 %q, %v；期望 digest-value, nil", v, err)
	}
	// 第二次必须取不到，验证原子删除
	if _, err := s.Take(ctx, key); err != ErrMiss {
		t.Fatalf("重复 Take 应返回 ErrMiss，实际 %v", err)
	}

	// Incr：窗口内自增，且不重置过期时间
	limitKey := "st:test:limit:" + time.Now().Format("150405.000000")
	for i := int64(1); i <= 3; i++ {
		n, err := s.Incr(ctx, limitKey, time.Minute)
		if err != nil {
			t.Fatalf("Incr 失败：%v", err)
		}
		if n != i {
			t.Fatalf("第 %d 次 Incr 得到 %d，期望 %d", i, n, i)
		}
	}
	ttl, err := s.client.TTL(ctx, limitKey).Result()
	if err != nil {
		t.Fatalf("TTL 失败：%v", err)
	}
	if ttl <= 0 || ttl > time.Minute {
		t.Fatalf("TTL 异常：%v", ttl)
	}
}

// TestDisabledStore 验证未配置 Redis 时所有方法返回 ErrMiss，调用方据此回退主库。
func TestDisabledStore(t *testing.T) {
	s := &Store{}
	ctx := context.Background()
	if s.Enabled() {
		t.Fatal("未配置时应为禁用")
	}
	if err := s.Set(ctx, "k", "v", time.Minute); err != ErrMiss {
		t.Fatalf("Set 应返回 ErrMiss，实际 %v", err)
	}
	if _, err := s.Take(ctx, "k"); err != ErrMiss {
		t.Fatalf("Take 应返回 ErrMiss，实际 %v", err)
	}
	if _, err := s.Incr(ctx, "k", time.Minute); err != ErrMiss {
		t.Fatalf("Incr 应返回 ErrMiss，实际 %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close 应无错，实际 %v", err)
	}
}
