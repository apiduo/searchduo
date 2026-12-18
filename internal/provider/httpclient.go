package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	httpMethodGet  = http.MethodGet
	httpMethodPost = http.MethodPost
	maxRespBytes   = 16 << 20
)

func urlQueryEscape(s string) string { return url.QueryEscape(s) }

// newClient 禁止自动跟随重定向：对固定第三方 API，3xx 一律视为上游异常，
// 避免 X-Subscription-Token / X-API-KEY 等自定义头被复制到其他主机（H5）。
func newClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// doJSON 是各适配器共用的 HTTP 调用骨架。
// 关键：错误一律分类返回，原始上游响应体只保留在内部 Msg，不外传（H4）。
func doJSON(ctx context.Context, method, reqURL string, headers map[string]string, body any, out any, timeout time.Duration) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return NewError(ErrInvalidResp, "marshal request failed")
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return NewError(ErrNetwork, "build request failed")
	}
	req.Header.Set("User-Agent", "search-aggregator/1.0")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := newClient(timeout).Do(req)
	if err != nil {
		switch {
		case errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled:
			return NewError(ErrCanceled, "request canceled")
		case errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded:
			return NewError(ErrTimeout, "request deadline")
		default:
			return NewError(ErrNetwork, "upstream transport failed")
		}
	}
	defer resp.Body.Close()

	rb, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes+1))
	if err != nil {
		// N3：响应体读取超时须归为 timeout，而非普通网络错误。
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
			return NewError(ErrTimeout, "response body deadline")
		}
		if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
			return NewError(ErrCanceled, "response body canceled")
		}
		return NewError(ErrNetwork, "read response failed")
	}
	if len(rb) > maxRespBytes {
		return NewError(ErrInvalidResp, "response too large")
	}

	// 3xx（禁止重定向后直接返回）与所有非 2xx 统一分类，不拼原文（H4/H5）。
	if resp.StatusCode >= 300 {
		return NewError(classifyStatus(resp.StatusCode), fmt.Sprintf("upstream status %d", resp.StatusCode))
	}
	if resp.StatusCode < 200 {
		return NewError(ErrInvalidResp, fmt.Sprintf("unexpected status %d", resp.StatusCode))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(rb, out); err != nil {
		return NewError(ErrInvalidResp, "decode response failed")
	}
	return nil
}

func classifyStatus(code int) ErrorKind {
	switch {
	case code == 401 || code == 403:
		return ErrAuth
	case code == 402 || code == 429:
		// 429 由调用方按限流冷却；402 多为额度不足。分别归类。
		if code == 429 {
			return ErrRateLimit
		}
		return ErrQuota
	case code >= 500:
		return ErrUpstream5xx
	case code >= 300 && code < 400:
		return ErrInvalidResp // 重定向被禁止
	default:
		return ErrInvalidResp
	}
}

// ValidHTTPURL 校验结果链接有效性（M6）：必须可解析、HTTP(S)、有主机。
func ValidHTTPURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return false // M6：https://:443/a 的 Hostname 为空
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "http" || scheme == "https"
}
