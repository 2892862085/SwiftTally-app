// Package cache 提供可选的 Redis 加速层。
//
// 设计约束（与 09 号架构文档一致）：Redis 只承载可重建的短命数据，
// 任何操作失败都必须回退主库，绝不能让缓存故障阻断账务写入或注册流程。
// 余额、授权、还款等关键判定永远不读缓存。
package cache

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrMiss 表示键不存在或已过期。
var ErrMiss = errors.New("cache: miss")

// Store 是 Redis 的薄封装，未配置或连接失败时所有方法返回 ErrMiss，
// 调用方据此回退主库。
type Store struct {
	client *redis.Client
	// enabled 为 false 时所有方法直接返回 ErrMiss，不产生网络开销。
	enabled bool
	once    sync.Once
}

// New 从环境变量创建缓存。
//
// ST_REDIS_ADDR 为空时返回禁用实例，调用方无需区分。
func New() *Store {
	addr := strings.TrimSpace(os.Getenv("ST_REDIS_ADDR"))
	if addr == "" {
		return &Store{}
	}
	password := os.Getenv("ST_REDIS_PASSWORD")
	db := 0
	if v := strings.TrimSpace(os.Getenv("ST_REDIS_DB")); v != "" {
		// 解析失败保持默认库 0
		for _, c := range v {
			if c < '0' || c > '9' {
				db = 0
				break
			}
			db = db*10 + int(c-'0')
		}
	}
	return &Store{
		client: redis.NewClient(&redis.Options{
			Addr:         addr,
			Password:     password,
			DB:           db,
			DialTimeout:  2 * time.Second,
			ReadTimeout:  1 * time.Second,
			WriteTimeout: 1 * time.Second,
			PoolSize:     10,
		}),
		enabled: true,
	}
}

// Enabled 报告是否配置了 Redis。
func (s *Store) Enabled() bool { return s != nil && s.enabled }

// Ping 探测连通性，仅用于启动日志与健康检查。
func (s *Store) Ping(ctx context.Context) error {
	if !s.Enabled() {
		return errors.New("cache: 未配置 ST_REDIS_ADDR")
	}
	return s.client.Ping(ctx).Err()
}

// Set 写入带过期时间的值。失败返回错误，调用方应回退主库。
func (s *Store) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if !s.Enabled() {
		return ErrMiss
	}
	return s.client.Set(ctx, key, value, ttl).Err()
}

// Take 原子读取并删除，用于一次性验证码。
//
// 对应主库的 DELETE ... RETURNING 语义，保证同一个验证码不会被并发消费两次。
func (s *Store) Take(ctx context.Context, key string) (string, error) {
	if !s.Enabled() {
		return "", ErrMiss
	}
	v, err := s.client.GetDel(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrMiss
	}
	if err != nil {
		return "", err
	}
	return v, nil
}

// Incr 原子自增并在首次写入时设置过期时间，用于限流窗口。
//
// 返回自增后的值。键已存在时不重置过期时间，保证窗口固定。
func (s *Store) Incr(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	if !s.Enabled() {
		return 0, ErrMiss
	}
	pipe := s.client.TxPipeline()
	incr := pipe.Incr(ctx, key)
	// NX 保证只在窗口起点设置过期时间
	pipe.ExpireNX(ctx, key, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incr.Val(), nil
}

// Close 释放连接。
func (s *Store) Close() error {
	if !s.Enabled() {
		return nil
	}
	return s.client.Close()
}
