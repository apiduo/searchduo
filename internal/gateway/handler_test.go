package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"search-aggregator/internal/api"
	"search-aggregator/internal/core"
	"search-aggregator/internal/provider"
)

// fakeProvider 用于钉住引擎与网关行为，不依赖真实上游。
type fakeProvider struct {
	name    string
	results []api.SearchResult
	err     error
}

func (f *fakeProvider) Name() string { return f.name }
func (f *fakeProvider) Search(ctx context.Context, req *provider.Request) ([]api.SearchResult, error) {
	return f.results, f.err
}

func entry(name string, results []api.SearchResult) *provider.Entry {
	return &provider.Entry{Provider: &fakeProvider{name: name, results: results}, Enabled: true, Priority: 1}
}

func doReq(h http.Handler, body, auth string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/tools/search", bytes.NewBufferString(body))
	if auth != "" {
		r.Header.Set("Authorization", "Bearer "+auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHealth(t *testing.T) {
	h := NewHandler(core.NewEngine(nil, "fallback"), "", 0)
	r := httptest.NewRequest(http.MethodGet, "/health", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Fatalf("health failed: %d %s", w.Code, w.Body.String())
	}
}

func TestAuthRequired(t *testing.T) {
	h := NewHandler(core.NewEngine(nil, "fallback"), "sk-secret", 0)
	w := doReq(h, `{"query":"x"}`, "wrong")
	if w.Code != 401 {
		t.Fatalf("want 401, got %d", w.Code)
	}
	// OpenAI 兼容错误格式：error.param 与 error.code 必须为 null。
	var b api.ErrorBody
	json.Unmarshal(w.Body.Bytes(), &b)
	if b.Error.Type != "authentication_error" {
		t.Fatalf("bad error type: %+v", b)
	}
	if b.Error.Param != nil || b.Error.Code != nil {
		t.Fatalf("param/code must be null: %+v", b.Error)
	}
	if !strings.Contains(w.Body.String(), `"param":null`) || !strings.Contains(w.Body.String(), `"code":null`) {
		t.Fatalf("error body must serialize param/code as null: %s", w.Body.String())
	}
}

func TestSearchAllDedupAndSort(t *testing.T) {
	e1 := entry("a", []api.SearchResult{
		{Title: "low", URL: "https://x.com/1", RerankScore: 1.2},
		{Title: "dup", URL: "https://x.com/2?utm_source=x", RerankScore: 2.0},
	})
	e2 := entry("b", []api.SearchResult{
		{Title: "high", URL: "https://y.com/1", RerankScore: 2.9},
		{Title: "dup2", URL: "https://x.com/2", RerankScore: 1.5},
	})
	eng := core.NewEngine([]*provider.Entry{e1, e2}, "all")
	h := NewHandler(eng, "", 0)
	w := doReq(h, `{"query":"x","count":10}`, "")
	if w.Code != 200 {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	var out api.SearchResponse
	json.Unmarshal(w.Body.Bytes(), &out)
	// 4 条输入中 x.com/2?utm_source=x 与 x.com/2 归一化为同一 URL，去重后应剩 3 条。
	if len(out.Results) != 3 {
		t.Fatalf("dedup failed, want 3 got %d: %+v", len(out.Results), out.Results)
	}
	if out.Results[0].Title != "high" {
		t.Fatalf("sort failed: %+v", out.Results[0])
	}
	// M3：重复 URL 必须保留高分候选（dup=2.0），而非先到达的低分候选（dup2=1.5）。
	for _, r := range out.Results {
		if strings.HasPrefix(r.URL, "https://x.com/2") && r.RerankScore != 2.0 {
			t.Fatalf("dedup kept lower score: %+v", r)
		}
	}
	// 并发聚合下头中 provider 顺序不确定，只校验两者都出现。
	providers := w.Header().Get("X-Search-Providers")
	for _, name := range []string{"a", "b"} {
		if !strings.Contains(providers, name) {
			t.Fatalf("providers header %q missing %s", providers, name)
		}
	}
}

func TestEmptyResultsIsArray(t *testing.T) {
	// 合法零命中：一个正常返回空结果的上游，应得到 200 + results:[]。
	eng := core.NewEngine([]*provider.Entry{entry("empty", nil)}, "fallback")
	h := NewHandler(eng, "", 0)
	w := doReq(h, `{"query":"x"}`, "")
	if w.Code != 200 {
		t.Fatalf("want 200 for legit empty result, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"results":[]`) {
		t.Fatalf("results must be [] not null: %s", w.Body.String())
	}
}

func TestNoProviderReturns503(t *testing.T) {
	// H2：零可用 provider 是故障，不是零命中。
	h := NewHandler(core.NewEngine(nil, "fallback"), "", 0)
	w := doReq(h, `{"query":"x"}`, "")
	if w.Code != 503 {
		t.Fatalf("want 503 when no provider, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAllFailedReturns502(t *testing.T) {
	// H2：all 全部失败是故障；用返回错误的 fake provider 触发。
	e := &provider.Entry{Provider: &fakeProvider{name: "bad", err: core.ErrAllFailed}, Enabled: true}
	h := NewHandler(core.NewEngine([]*provider.Entry{e}, "all"), "", 0)
	w := doReq(h, `{"query":"x"}`, "")
	if w.Code != 502 {
		t.Fatalf("want 502 when all fail, got %d: %s", w.Code, w.Body.String())
	}
}

func TestErrorNoUpstreamLeak(t *testing.T) {
	// H4：上游错误原文（含敏感串）不得进入北向响应。
	leaky := &provider.Entry{Provider: &fakeProvider{name: "bad", err: errors.New("sk-secret upstream detail https://evil")}, Enabled: true}
	h := NewHandler(core.NewEngine([]*provider.Entry{leaky}, "single"), "", 0)
	w := doReq(h, `{"query":"x"}`, "")
	if strings.Contains(w.Body.String(), "sk-secret") || strings.Contains(w.Body.String(), "evil") {
		t.Fatalf("upstream error leaked: %s", w.Body.String())
	}
}

func TestBadQuery(t *testing.T) {
	h := NewHandler(core.NewEngine(nil, "fallback"), "", 0)
	w := doReq(h, `{"query":""}`, "")
	if w.Code != 400 {
		t.Fatalf("want 400, got %d", w.Code)
	}
}

func TestHomepage(t *testing.T) {
	h := NewHandler(core.NewEngine(nil, "fallback"), "", 0)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("want 200 for homepage, got %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("homepage content-type = %q", ct)
	}
	if !strings.Contains(w.Body.String(), "searchduo") {
		t.Fatal("homepage body missing brand")
	}
}
