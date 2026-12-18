package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"search-aggregator/internal/api"
)

// 钉住 DeepSeek 响应形状：每个字段都必须存在，nullable 字段可为 null。
func TestDeepSeekResponseShape(t *testing.T) {
	r := api.SearchResult{
		Title: "t", URL: "https://a.com", Snippet: "s", Summary: "sum", Content: "",
		RerankScore: 2.4, SiteName: nil, SiteIcon: nil, Date: nil, Authority: -1,
	}
	b, _ := json.Marshal(api.SearchResponse{Results: []api.SearchResult{r}})
	s := string(b)
	for _, field := range []string{"rerank_score", "title", "url", "snippet", "summary", "content", "site_name", "site_icon", "date", "authority"} {
		if !strings.Contains(s, "\""+field+"\"") {
			t.Fatalf("missing field %s in %s", field, s)
		}
	}
}

func TestBochaMapping(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/web-search" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("bad auth header %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"code":200,"data":{"webPages":{"value":[
			{"name":"标题","url":"https://x.com/a","snippet":"短摘要","summary":"长摘要","siteName":"X站","siteIcon":"https://x.com/favicon.ico","datePublished":"2026-01-02"}
		]}}}`))
	}))
	defer mock.Close()

	p := NewBocha("test-key", mock.URL, 2*time.Second)
	res, err := p.Search(context.Background(), &Request{Query: "q", Count: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 {
		t.Fatalf("want 1 result, got %d", len(res))
	}
	got := res[0]
	if got.Title != "标题" || got.URL != "https://x.com/a" || got.Summary != "长摘要" {
		t.Fatalf("bad mapping: %+v", got)
	}
	if got.SiteName == nil || *got.SiteName != "X站" {
		t.Fatalf("bad site_name: %v", got.SiteName)
	}
	if got.Date == nil || *got.Date != "2026-01-02T00:00:00Z" {
		t.Fatalf("bad date normalization: %v", got.Date)
	}
	if got.Authority != -1 {
		t.Fatalf("authority should be -1, got %d", got.Authority)
	}
}

func TestTavilyScoreMapping(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results":[
			{"title":"a","url":"https://a.com","content":"ca","score":0.9},
			{"title":"b","url":"https://b.com","content":"cb","score":0.5}
		]}`))
	}))
	defer mock.Close()
	p := NewTavily("k", mock.URL, 2*time.Second)
	res, err := p.Search(context.Background(), &Request{Query: "q", Count: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].RerankScore != 2.7 || res[1].RerankScore != 1.5 {
		t.Fatalf("score mapping wrong: %v %v", res[0].RerankScore, res[1].RerankScore)
	}
}

func TestParseDateVariants(t *testing.T) {
	cases := map[string]string{
		"2026-06-01T00:00:00+00:00": "2026-06-01T00:00:00Z",
		"2026-01-02":                "2026-01-02T00:00:00Z",
		"2025":                      "2025-01-01T00:00:00Z",
		"garbage":                   "",
		"2026-02-30":                "", // L1：非法日历日期必须返回 nil
		"2026-13-01":                "", // 非法月份
	}
	for in, want := range cases {
		got := ParseDate(in)
		if want == "" {
			if got != nil {
				t.Fatalf("ParseDate(%s) want nil, got %v", in, *got)
			}
			continue
		}
		if got == nil || *got != want {
			t.Fatalf("ParseDate(%s) = %v, want %s", in, got, want)
		}
	}
}

// M4：原生 0 分必须保持为 0，缺失 score 才用位置估算。
func TestTavilyZeroAndMissingScore(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results":[
			{"title":"zero","url":"https://a.com","score":0},
			{"title":"missing","url":"https://b.com"}
		]}`))
	}))
	defer mock.Close()
	p := NewTavily("k", mock.URL, 2*time.Second)
	res, err := p.Search(context.Background(), &Request{Query: "q", Count: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].RerankScore != 0 {
		t.Fatalf("native zero score must stay 0, got %v", res[0].RerankScore)
	}
	if res[1].RerankScore < 1.0 {
		t.Fatalf("missing score should use rank fallback, got %v", res[1].RerankScore)
	}
}

// H3：上游返回结构异常（缺结果容器）必须报协议错误，而非静默空结果。
func TestBochaMissingContainerIsError(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"error":"unexpected response"}`))
	}))
	defer mock.Close()
	p := NewBocha("k", mock.URL, 2*time.Second)
	_, err := p.Search(context.Background(), &Request{Query: "q", Count: 10})
	if err == nil {
		t.Fatal("expected invalid_response error for malformed upstream body")
	}
	if KindOf(err) != ErrInvalidResp {
		t.Fatalf("expected ErrInvalidResp, got %v", KindOf(err))
	}
}

// H3 补充：合法空数组是零命中，不是错误。
func TestBochaEmptyArrayIsSuccess(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"code":200,"data":{"webPages":{"value":[]}}}`))
	}))
	defer mock.Close()
	p := NewBocha("k", mock.URL, 2*time.Second)
	res, err := p.Search(context.Background(), &Request{Query: "q", Count: 10})
	if err != nil {
		t.Fatalf("empty array must be success, got %v", err)
	}
	if len(res) != 0 {
		t.Fatalf("want 0 results, got %d", len(res))
	}
}
