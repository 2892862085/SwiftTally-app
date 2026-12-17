package httpapi

import (
	"log"
	"net/http"
	"strings"
	"time"
)

// Handler 返回装配好中间件的处理器。
//
// 契约：每个请求生成 X-Request-ID 并与错误体 request_id 对应；
// 变更请求的来源由 checkCSRF 校验，这里只做通用的安全响应头。
func (s *Server) Handler(publicOnly bool) http.Handler {
	rt := NewRouter()
	s.Register(rt)
	var target *Router
	if publicOnly {
		// 公网监听器不暴露 x-internal 操作
		target = rt.PublicRoutes()
	} else {
		target = rt.InternalRoutes()
	}
	var h http.Handler = target
	h = requestIDMiddleware(h)
	h = securityHeaders(h)
	h = recoverMiddleware(h)
	return h
}

// securityHeaders 设置通用安全响应头。
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		// 接口一律不缓存
		if !strings.HasPrefix(r.URL.Path, "/storage/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// recoverMiddleware 兜住处理器 panic，避免泄露栈信息。
func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic %s %s: %v", r.Method, r.URL.Path, rec)
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{
					"code":       "TEMPORARY",
					"message":    "服务暂时不可用，请稍后重试",
					"request_id": RequestID(r),
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// StorageHandler 挂载私有对象存储的限时地址。
//
// 契约：客户端在有效期内 PUT 原始二进制到私有存储地址，Content-Type 与申请值一致。
func (s *Server) StorageHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Storage == nil {
			http.Error(w, "storage not configured", http.StatusServiceUnavailable)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/storage/")
		action := r.URL.Query().Get("action")
		switch r.Method {
		case http.MethodPut:
			if action != "put" {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if err := s.Storage.Verify(key, "put",
				r.URL.Query().Get("exp"), r.URL.Query().Get("sig")); err != nil {
				http.Error(w, "signature invalid or expired", http.StatusForbidden)
				return
			}
			if _, err := s.Storage.Put(key, http.MaxBytesReader(w, r.Body, maxAttachmentBytes)); err != nil {
				http.Error(w, "write failed", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			if action != "get" {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if err := s.Storage.Verify(key, "get",
				r.URL.Query().Get("exp"), r.URL.Query().Get("sig")); err != nil {
				http.Error(w, "signature invalid or expired", http.StatusForbidden)
				return
			}
			f, err := s.Storage.Open(key)
			if err != nil {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			defer f.Close()
			w.Header().Set("Cache-Control", "private, no-store, max-age=0")
			http.ServeContent(w, r, key, time.Now(), f)
		default:
			w.Header().Set("Allow", "GET, PUT")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
