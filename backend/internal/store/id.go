package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// newID 生成带前缀的随机标识。
func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 随机源不可用时退回时间戳，保证不返回空 ID
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// NewID 供其他包生成实体标识。
func NewID(prefix string) string { return newID(prefix) }

func marshalJSON(v any) ([]byte, error) { return json.Marshal(v) }

// ParseTime 解析 RFC 3339 时间戳为 UTC。
func ParseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// FormatTime 输出 RFC 3339 UTC 时间戳。
func FormatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ParseDate 解析 YYYY-MM-DD 本地日期。
func ParseDate(s string) (time.Time, error) {
	return time.Parse("2006-01-02", s)
}

// FormatDate 输出 YYYY-MM-DD。
func FormatDate(t time.Time) string { return t.Format("2006-01-02") }

// ParseMonth 解析 YYYY-MM。
func ParseMonth(s string) (int, time.Month, error) {
	t, err := time.Parse("2006-01", s)
	if err != nil {
		return 0, 0, err
	}
	return t.Year(), t.Month(), nil
}

// FormatMonth 输出 YYYY-MM。
func FormatMonth(t time.Time) string { return t.Format("2006-01") }
