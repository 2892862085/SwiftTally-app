// Package httpapi 提供 /api/v1、/internal/v1 与 /mcp 的 HTTP 接入层。
// 路由、错误结构、幂等键、版本校验与权限标记严格遵循 contracts/openapi.yaml。
package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
)

// requestIDKey 是请求上下文中的跟踪编号键。
type ctxKey string

const (
	ctxRequestID ctxKey = "request_id"
	ctxSession   ctxKey = "session"
	ctxPrincipal ctxKey = "principal"
)

// writeJSON 写出成功响应。成功响应直接返回指定对象，无额外 data 外层。
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if body == nil {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		log.Printf("writeJSON encode error: %v", err)
	}
}

// writeError 写出契约统一的 Error 结构，并附带 X-Request-ID。
func writeError(w http.ResponseWriter, r *http.Request, appErr *domain.AppError) {
	appErr.RequestID = requestIDFrom(r.Context())
	if appErr.RetryAfter > 0 {
		w.Header().Set("Retry-After", itoa(appErr.RetryAfter))
	}
	w.Header().Set("X-Request-ID", appErr.RequestID)
	writeJSON(w, appErr.HTTPStatus(), appErr)
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// decodeJSON 严格解码请求体：未声明字段拒绝（契约「输入」约定）。
func decodeJSON(r *http.Request, dst any) *domain.AppError {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return domain.NewError(domain.CodeMalformed, "请求体不是合法 JSON 或含未声明字段").
			WithField("", "DECODE_FAILED", err.Error())
	}
	return nil
}

// Router 是带路径参数的轻量路由器。
//
// 契约要求静态路径（如 /plans/automation、/plans/runs）优先于动态路径
// （/plans/{plan_id}），因此按注册顺序匹配且静态路径先注册。
type Router struct {
	routes []route
	// NotFound 处理未匹配路径。
	NotFound http.HandlerFunc
	// MethodNotAllowed 处理路径匹配但方法不匹配。
	MethodNotAllowed http.HandlerFunc
}

type route struct {
	method   string
	segments []string
	handler  http.HandlerFunc
	// internal 标记 x-internal: true 的操作，仅在内网监听器注册。
	internal bool
}

// NewRouter 创建路由器。
func NewRouter() *Router { return &Router{} }

// Handle 注册一条路由。pattern 中的 {name} 表示路径参数。
func (rt *Router) Handle(method, pattern string, h http.HandlerFunc) {
	rt.routes = append(rt.routes, route{
		method:   method,
		segments: splitPath(pattern),
		handler:  h,
	})
}

// HandleInternal 注册仅内网可用的内部操作。
func (rt *Router) HandleInternal(method, pattern string, h http.HandlerFunc) {
	rt.routes = append(rt.routes, route{
		method:   method,
		segments: splitPath(pattern),
		handler:  h,
		internal: true,
	})
}

// InternalRoutes 返回内部操作列表，用于内网监听器单独挂载。
func (rt *Router) InternalRoutes() *Router {
	sub := NewRouter()
	for _, r := range rt.routes {
		if r.internal {
			sub.routes = append(sub.routes, r)
		}
	}
	return sub
}

// PublicRoutes 返回排除内部操作的路由集合，用于公网监听器。
func (rt *Router) PublicRoutes() *Router {
	sub := NewRouter()
	for _, r := range rt.routes {
		if !r.internal {
			sub.routes = append(sub.routes, r)
		}
	}
	return sub
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// ServeHTTP 实现 http.Handler。
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segs := splitPath(r.URL.Path)
	pathMatched := false
	for _, rd := range rt.routes {
		params, ok := matchSegments(rd.segments, segs)
		if !ok {
			continue
		}
		pathMatched = true
		if rd.method != r.Method {
			continue
		}
		r = r.WithContext(withParams(r.Context(), params))
		rd.handler(w, r)
		return
	}
	if pathMatched && rt.MethodNotAllowed != nil {
		rt.MethodNotAllowed(w, r)
		return
	}
	if rt.NotFound != nil {
		rt.NotFound(w, r)
		return
	}
	http.NotFound(w, r)
}

func matchSegments(pattern, actual []string) (map[string]string, bool) {
	if len(pattern) != len(actual) {
		return nil, false
	}
	var params map[string]string
	for i, p := range pattern {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			name := p[1 : len(p)-1]
			if params == nil {
				params = map[string]string{}
			}
			params[name] = actual[i]
			continue
		}
		if p != actual[i] {
			return nil, false
		}
	}
	return params, true
}
