package provider

import (
	"context"
	"strings"
	"time"

	"search-aggregator/internal/api"
	"search-aggregator/internal/config"
)

// Exa Search API
// POST {base}/search  x-api-key  {query, numResults, type, contents:{text,summary}}
// 响应 results[]: title/url/score/publishedDate/text/summary
// Exa 原生 score 0~1 → 0~3。
type Exa struct {
	key     string
	base    string
	timeout time.Duration
}

func init() {
	Register("exa", func(cfg config.ProviderConfig, timeout time.Duration) (Provider, error) {
		return NewExa(cfg.APIKey, cfg.BaseURL, timeout), nil
	})
}

func NewExa(key, base string, timeout time.Duration) *Exa {
	if base == "" {
		base = "https://api.exa.ai"
	}
	return &Exa{key: key, base: strings.TrimRight(base, "/"), timeout: timeout}
}

func (p *Exa) Name() string { return "exa" }

type exaResp struct {
	Results *[]struct {
		Title         string   `json:"title"`
		URL           string   `json:"url"`
		Score         *float64 `json:"score"`
		PublishedDate string   `json:"publishedDate"`
		Text          string   `json:"text"`
		Summary       string   `json:"summary"`
	} `json:"results"`
}

func (p *Exa) Search(ctx context.Context, req *Request) ([]api.SearchResult, error) {
	contents := map[string]any{"summary": true}
	if req.NeedContent {
		contents["text"] = true
	}
	body := map[string]any{
		"query":      req.Query,
		"numResults": req.Count,
		"type":       "auto",
		"contents":   contents,
	}
	var out exaResp
	err := doJSON(ctx, httpMethodPost, p.base+"/search",
		map[string]string{"x-api-key": p.key}, body, &out, p.timeout)
	if err != nil {
		return nil, err
	}
	if out.Results == nil {
		return nil, NewError(ErrInvalidResp, "exa missing results")
	}
	items := *out.Results
	results := make([]api.SearchResult, 0, len(items))
	for i, it := range items {
		// M4：只有 score 字段缺失（nil）才用位置估算；明确的 0 分保持为 0。
		score := RankScore(i, len(items))
		if it.Score != nil {
			score = ScaleScore(*it.Score, 1.0)
		}
		summary := it.Summary
		if summary == "" {
			summary = it.Text
		}
		content := ""
		if req.NeedContent {
			content = it.Text
		}
		results = append(results, api.SearchResult{
			RerankScore: score,
			Title:       it.Title,
			URL:         it.URL,
			Snippet:     Truncate(summary, 200),
			Summary:     Truncate(summary, 800),
			Content:     Truncate(content, 8000),
			SiteName:    StrPtr(hostFromURL(it.URL)),
			SiteIcon:    nil,
			Date:        ParseDate(it.PublishedDate),
			Authority:   -1,
		})
	}
	return results, nil
}
