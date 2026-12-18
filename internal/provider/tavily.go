package provider

import (
	"context"
	"strings"
	"time"

	"search-aggregator/internal/api"
	"search-aggregator/internal/config"
)

// Tavily Search API
// POST {base}/search  Bearer  {query, max_results, search_depth, include_answer:false}
// 响应 results[]: title/url/content/score/published_date
// Tavily 自带原生 score（0~1），映射到 DeepSeek 的 0~3。
type Tavily struct {
	key     string
	base    string
	timeout time.Duration
}

func init() {
	Register("tavily", func(cfg config.ProviderConfig, timeout time.Duration) (Provider, error) {
		return NewTavily(cfg.APIKey, cfg.BaseURL, timeout), nil
	})
}

func NewTavily(key, base string, timeout time.Duration) *Tavily {
	if base == "" {
		base = "https://api.tavily.com"
	}
	return &Tavily{key: key, base: strings.TrimRight(base, "/"), timeout: timeout}
}

func (p *Tavily) Name() string { return "tavily" }

type tavilyResp struct {
	Results *[]struct {
		Title         string   `json:"title"`
		URL           string   `json:"url"`
		Content       string   `json:"content"`
		RawContent    string   `json:"raw_content"`
		Score         *float64 `json:"score"`
		PublishedDate string   `json:"published_date"`
	} `json:"results"`
}

func (p *Tavily) Search(ctx context.Context, req *Request) ([]api.SearchResult, error) {
	body := map[string]any{
		"query":          req.Query,
		"max_results":    req.Count,
		"search_depth":   "basic",
		"include_answer": false,
	}
	if req.NeedContent {
		body["include_raw_content"] = true
	}
	var out tavilyResp
	err := doJSON(ctx, httpMethodPost, p.base+"/search",
		map[string]string{"Authorization": "Bearer " + p.key}, body, &out, p.timeout)
	if err != nil {
		return nil, err
	}
	if out.Results == nil {
		return nil, NewError(ErrInvalidResp, "tavily missing results")
	}
	items := *out.Results
	results := make([]api.SearchResult, 0, len(items))
	for i, it := range items {
		// M4：只有 score 字段缺失（nil）才用位置估算；明确的 0 分保持为 0。
		score := RankScore(i, len(items))
		if it.Score != nil {
			score = ScaleScore(*it.Score, 1.0)
		}
		content := ""
		if req.NeedContent {
			if it.RawContent != "" {
				content = it.RawContent
			} else {
				content = it.Content
			}
		}
		results = append(results, api.SearchResult{
			RerankScore: score,
			Title:       it.Title,
			URL:         it.URL,
			Snippet:     Truncate(it.Content, 200),
			Summary:     Truncate(it.Content, 800),
			Content:     Truncate(content, 8000),
			SiteName:    StrPtr(hostFromURL(it.URL)),
			SiteIcon:    nil,
			Date:        ParseDate(it.PublishedDate),
			Authority:   -1,
		})
	}
	return results, nil
}

func hostFromURL(raw string) string {
	if i := strings.Index(raw, "://"); i >= 0 {
		rest := raw[i+3:]
		if j := strings.IndexAny(rest, "/?#"); j >= 0 {
			rest = rest[:j]
		}
		return strings.TrimPrefix(rest, "www.")
	}
	return ""
}
