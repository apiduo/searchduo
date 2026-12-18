// Package gateway 暴露北向 HTTP 接口（与类型定义 api 包分离，避免循环依赖）。
//
//	GET  /                 —— 搜索主页（内嵌静态页）
//	POST /v1/tools/search  —— DeepSeek Search 兼容端点
//	GET  /health           —— 存活探针
package gateway

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"search-aggregator/internal/api"
	"search-aggregator/internal/core"
	"search-aggregator/internal/provider"
)

const maxBodyBytes = 1 << 20

//go:embed web/index.html
var homepageHTML []byte

type Handler struct {
	engine  *core.Engine
	authKey string
	budget  time.Duration // 单次检索总时间预算（M1）
	ready   bool
}

func NewHandler(engine *core.Engine, authKey string, budget time.Duration) *Handler {
	if budget <= 0 {
		budget = 10 * time.Second
	}
	return &Handler{engine: engine, authKey: authKey, budget: budget, ready: true}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(homepageHTML)
	case r.URL.Path == "/health" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	case r.URL.Path == "/v1/tools/search" && r.Method == http.MethodPost:
		h.search(w, r)
	default:
		writeError(w, http.StatusNotFound, "not found", "invalid_request_error", nil)
	}
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	// 鉴权：仅当配置了 auth_key 时启用（留空便于内网/本地裸调）。
	if h.authKey != "" {
		got := extractBearer(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare([]byte(got), []byte(h.authKey)) != 1 {
			writeError(w, http.StatusUnauthorized, "invalid api key", "authentication_error", nil)
			return
		}
	}

	// M7：读 maxBody+1 字节以区分正常读完与超限，超限返回 413。
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "cannot read body", "invalid_request_error", nil)
		return
	}
	if len(body) > maxBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large", "invalid_request_error", nil)
		return
	}
	var req api.SearchRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json", "invalid_request_error", nil)
		return
	}
	q := strings.TrimSpace(req.Query)
	if q == "" || len([]rune(q)) > api.MaxQueryRunes {
		writeError(w, http.StatusBadRequest, "query must be 1..10000 chars", "invalid_request_error", nil)
		return
	}
	req.Query = q

	// M1：请求级总预算，覆盖 fallback 多次切换与 all 的全部并发分支。
	ctx, cancel := context.WithTimeout(r.Context(), h.budget)
	defer cancel()

	results, used, err := h.engine.Search(ctx, &req)
	if err != nil {
		status, message, typ := mapError(err)
		writeError(w, status, message, typ, nil)
		return
	}
	if results == nil {
		results = []api.SearchResult{}
	}

	w.Header().Set("Content-Type", "application/json")
	if used != "" {
		w.Header().Set("X-Search-Providers", used)
	}
	_ = json.NewEncoder(w).Encode(api.SearchResponse{Results: results})
}

// mapError 把内部错误映射为脱敏的北向错误（H4）：
// 上游原文、账户信息、请求 URL 一律不进入响应，只返回固定消息与分类。
func mapError(err error) (int, string, string) {
	switch {
	case errors.Is(err, core.ErrNoProvider):
		return http.StatusServiceUnavailable, "no search provider available", "api_error"
	case errors.Is(err, core.ErrAllFailed):
		return http.StatusBadGateway, "all upstream providers failed", "api_error"
	case errors.Is(err, context.DeadlineExceeded) || provider.KindOf(err) == provider.ErrTimeout:
		return http.StatusGatewayTimeout, "search timeout", "api_error"
	case errors.Is(err, context.Canceled) || provider.KindOf(err) == provider.ErrCanceled:
		return http.StatusRequestTimeout, "search canceled", "api_error"
	default:
		return http.StatusBadGateway, "upstream search failed", "api_error"
	}
}

func extractBearer(header string) string {
	const p = "Bearer "
	if len(header) >= len(p) && strings.EqualFold(header[:len(p)], p) {
		return strings.TrimSpace(header[len(p):])
	}
	return ""
}

func writeError(w http.ResponseWriter, status int, message, typ string, code *string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.NewErrorBody(message, typ, code))
}
