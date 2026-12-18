package provider

import (
	"context"
	"strings"
	"time"

	"search-aggregator/internal/api"
	"search-aggregator/internal/config"
)

// Bocha 博查 Web Search API
// POST {base}/v1/web-search  Authorization: Bearer
// 响应 data.webPages.value[]: name/url/snippet/summary/siteName/siteIcon/datePublished
type Bocha struct {
	key     string
	base    string
	timeout time.Duration
}

func init() {
	Register("bocha", func(cfg config.ProviderConfig, timeout time.Duration) (Provider, error) {
		return NewBocha(cfg.APIKey, cfg.BaseURL, timeout), nil
	})
}

func NewBocha(key, base string, timeout time.Duration) *Bocha {
	if base == "" {
		base = "https://api.bocha.cn"
	}
	return &Bocha{key: key, base: strings.TrimRight(base, "/"), timeout: timeout}
}

func (p *Bocha) Name() string { return "bocha" }

type bochaResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		WebPages struct {
			Value *[]struct {
				Name          string `json:"name"`
				URL           string `json:"url"`
				Snippet       string `json:"snippet"`
				Summary       string `json:"summary"`
				SiteName      string `json:"siteName"`
				SiteIcon      string `json:"siteIcon"`
				DatePublished string `json:"datePublished"`
			} `json:"value"`
		} `json:"webPages"`
	} `json:"data"`
}

func (p *Bocha) Search(ctx context.Context, req *Request) ([]api.SearchResult, error) {
	body := map[string]any{
		"query":   req.Query,
		"count":   req.Count,
		"summary": true,
	}
	// localization 博查不支持，忽略。
	var out bochaResp
	err := doJSON(ctx, httpMethodPost, p.base+"/v1/web-search",
		map[string]string{"Authorization": "Bearer " + p.key}, body, &out, p.timeout)
	if err != nil {
		return nil, err
	}
	if out.Code != 200 && out.Code != 0 {
		return nil, NewError(ErrInvalidResp, "bocha business error")
	}
	// H3：value 缺失或为 null → 协议异常；空数组 [] → 合法零命中。
	if out.Data.WebPages.Value == nil {
		return nil, NewError(ErrInvalidResp, "bocha missing result container")
	}
	items := *out.Data.WebPages.Value
	results := make([]api.SearchResult, 0, len(items))
	for i, it := range items {
		summary := it.Summary
		if summary == "" {
			summary = it.Snippet
		}
		content := ""
		if req.NeedContent {
			content = summary
		}
		results = append(results, api.SearchResult{
			RerankScore: RankScore(i, len(items)),
			Title:       it.Name,
			URL:         it.URL,
			Snippet:     Truncate(it.Snippet, 200),
			Summary:     Truncate(summary, 800),
			Content:     Truncate(content, 8000),
			SiteName:    StrPtr(it.SiteName),
			SiteIcon:    StrPtr(it.SiteIcon),
			Date:        ParseDate(it.DatePublished),
			Authority:   -1,
		})
	}
	return results, nil
}
