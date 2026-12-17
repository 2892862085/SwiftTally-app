package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// hashFilter 计算筛选条件的稳定摘要，用于游标绑定。
func hashFilter(s string) string {
	h := sha256.Sum256([]byte("swifttally-filter:" + s))
	return hex.EncodeToString(h[:])[:16]
}

// joinFilter 把筛选片段拼成稳定字符串。
func joinFilter(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	// 排序保证同一筛选组合的摘要稳定
	sorted := make([]string, len(parts))
	copy(sorted, parts)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
			sorted[j-1], sorted[j] = sorted[j], sorted[j-1]
		}
	}
	return strings.Join(sorted, "&")
}

// splitN 按分隔符切分为最多 n 段。
func splitN(s, sep string, n int) []string {
	return strings.SplitN(s, sep, n)
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }
