// [INPUT]: 依赖标准库 net、net/http、net/url、strings 与同包 writeJSON
// [OUTPUT]: 提供 loopback Host/Origin 校验、CSRF 令牌校验与 JSON Content-Type 中间件
// [POS]: internal/web 的本地写请求安全边界，包裹全部 /api 写路由以阻挡跨站与 DNS 重绑定请求
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package web

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackOrigin(origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return isLoopbackHost(u.Host)
}

func hasCSRFToken(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("X-Ensemble-CSRF")) == "1" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Requested-With")), "XMLHttpRequest")
}

func isAllowedWriteContentType(r *http.Request) bool {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if r.URL.Path == "/api/attachments" && strings.HasPrefix(ct, "multipart/form-data") {
		return true
	}
	if strings.HasPrefix(ct, "application/json") {
		return true
	}
	return r.ContentLength == 0 && ct == ""
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: loopback host required"})
			return
		}
		if !isWriteMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !isLoopbackOrigin(origin) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: loopback origin required"})
			return
		}
		if !hasCSRFToken(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: missing X-Ensemble-CSRF or X-Requested-With header"})
			return
		}
		if !isAllowedWriteContentType(r) {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "unsupported media type: application/json required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
