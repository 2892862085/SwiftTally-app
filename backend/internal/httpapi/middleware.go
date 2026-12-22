package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
)

// 上下文读写辅助。

func withParams(ctx context.Context, params map[string]string) context.Context {
	return context.WithValue(ctx, ctxParams, params)
}

type paramsKey struct{}

var ctxParams paramsKey

// PathParam 读取路径参数，如 book_id、entry_id。
func PathParam(r *http.Request, name string) string {
	m, _ := r.Context().Value(ctxParams).(map[string]string)
	return m[name]
}

func requestIDFrom(ctx context.Context) string {
	v, _ := ctx.Value(ctxRequestID).(string)
	return v
}

// RequestID 返回当前请求的跟踪编号。
func RequestID(r *http.Request) string { return requestIDFrom(r.Context()) }

// newRequestID 生成跟踪编号。
func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req_" + time.Now().UTC().Format("20060102150405")
	}
	return "req_" + hex.EncodeToString(b[:])
}

// requestIDMiddleware 为每个请求生成 X-Request-ID，并与错误体 request_id 对应。
func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" {
			id = newRequestID()
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxRequestID, id)))
	})
}

// 幂等键。

// idempotencyKeyPattern 允许 8–96 位英文字母、数字、下划线或短横线。
const idempotencyKeyMinLen = 8
const idempotencyKeyMaxLen = 96

// validateIdempotencyKey 校验 Idempotency-Key 请求头。
func validateIdempotencyKey(r *http.Request) *domain.AppError {
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return domain.NewError(domain.CodeMalformed, "缺少 Idempotency-Key 请求头").
			WithField("Idempotency-Key", "REQUIRED", "所有非 GET 操作必须携带幂等键")
	}
	if len(key) < idempotencyKeyMinLen || len(key) > idempotencyKeyMaxLen {
		return domain.NewError(domain.CodeMalformed, "Idempotency-Key 长度须为 8–96 位").
			WithField("Idempotency-Key", "LENGTH", "长度超出范围")
	}
	for _, c := range key {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '-') {
			return domain.NewError(domain.CodeMalformed, "Idempotency-Key 只能含字母、数字、下划线或短横线").
				WithField("Idempotency-Key", "CHARSET", "含非法字符")
		}
	}
	return nil
}

// parseIfMatch 解析 If-Match 版本头。
// 契约：更新带 If-Match: "3"；可覆盖配置第一次写入使用 "0"。
func parseIfMatch(r *http.Request) (int64, bool, *domain.AppError) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" {
		return 0, false, nil
	}
	raw = strings.Trim(raw, `"`)
	if raw == "*" {
		return 0, false, domain.NewError(domain.CodeMalformed, "If-Match 不接受 *").
			WithField("If-Match", "WILDCARD", "须给出明确版本号")
	}
	var v int64
	neg := false
	if strings.HasPrefix(raw, "-") {
		neg, raw = true, raw[1:]
	}
	if raw == "" || len(raw) > 18 {
		return 0, false, domain.NewError(domain.CodeMalformed, "If-Match 版本号格式错误").
			WithField("If-Match", "FORMAT", "须为整数字符串")
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false, domain.NewError(domain.CodeMalformed, "If-Match 版本号格式错误").
				WithField("If-Match", "FORMAT", "须为整数字符串")
		}
		v = v*10 + int64(c-'0')
	}
	if neg {
		v = -v
	}
	return v, true, nil
}

// requireIfMatch 强制要求版本头的操作使用。
func requireIfMatch(r *http.Request) (int64, *domain.AppError) {
	v, ok, err := parseIfMatch(r)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, domain.NewError(domain.CodeMalformed, "缺少 If-Match 版本头").
			WithField("If-Match", "REQUIRED", "该操作必须携带被改对象的版本")
	}
	return v, nil
}

// payloadDigest 计算规范化正文的摘要，用于幂等键内容比对。
func payloadDigest(method, path, query string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(method))
	h.Write([]byte{0})
	h.Write([]byte(path))
	h.Write([]byte{0})
	h.Write([]byte(query))
	h.Write([]byte{0})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// queryString 返回不含前导问号的查询串，按键排序以保证稳定。
func queryString(r *http.Request) string {
	q := r.URL.Query()
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	// 排序保证同一查询的摘要稳定
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j-1], keys[j] = keys[j], keys[j-1]
		}
	}
	var sb strings.Builder
	for _, k := range keys {
		for _, v := range q[k] {
			if sb.Len() > 0 {
				sb.WriteByte('&')
			}
			sb.WriteString(k)
			sb.WriteByte('=')
			sb.WriteString(v)
		}
	}
	return sb.String()
}

// 游标。

// encodeCursor 把排序键编码为不透明游标。
// 游标绑定当前筛选、身份与账本，因此把 book_id 与筛选摘要一起编入。
func encodeCursor(bookID, filterDigest, lastKey string) string {
	return bookID + "|" + filterDigest + "|" + lastKey
}

// decodeCursor 解析游标并校验其绑定范围。
func decodeCursor(cursor, bookID, filterDigest string) (string, *domain.AppError) {
	parts := strings.SplitN(cursor, "|", 3)
	if len(parts) != 3 {
		return "", domain.NewError(domain.CodeMalformed, "游标格式错误").
			WithField("cursor", "FORMAT", "游标不可解析")
	}
	if parts[0] != bookID || parts[1] != filterDigest {
		// 游标绑定账本与筛选，跨范围使用必须拒绝
		return "", domain.NewError(domain.CodeCursorExpired, "游标不属于当前筛选范围，请重新查询").
			WithField("cursor", "SCOPE_MISMATCH", "游标与当前账本或筛选不一致")
	}
	return parts[2], nil
}

// 分页参数。

const (
	defaultLimit = 30
	maxLimit     = 100
)

// parseLimit 解析 limit 查询参数：默认 30，最大 100。
func parseLimit(r *http.Request) (int, *domain.AppError) {
	return parsePageLimit(r, maxLimit)
}

func parsePageLimit(r *http.Request, maximum int) (int, *domain.AppError) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return defaultLimit, nil
	}
	v := 0
	if len(raw) > 4 {
		return 0, domain.NewError(domain.CodeValidationFailed, "limit 超出范围").
			WithField("limit", "RANGE", "limit 须在 1–"+itoa64(int64(maximum))+" 之间")
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, domain.NewError(domain.CodeValidationFailed, "limit 不是整数").
				WithField("limit", "FORMAT", "limit 须为整数")
		}
		v = v*10 + int(c-'0')
	}
	if v < 1 || v > maximum {
		return 0, domain.NewError(domain.CodeValidationFailed, "limit 超出范围").
			WithField("limit", "RANGE", "limit 须在 1–"+itoa64(int64(maximum))+" 之间")
	}
	return v, nil
}
