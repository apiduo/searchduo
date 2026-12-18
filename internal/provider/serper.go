package provider

import (
	"context"
	"strings"
	"time"

	"search-aggregator/internal/api"
	"search-aggregator/internal/config"
)

func init() {
	Register("serper", func(cfg config.ProviderConfig, timeout time.Duration) (Provider, error) {
		return NewSerper(cfg.APIKey, cfg.BaseURL, timeout), nil
	})
}

// Serper (Google SERP)
// POST {base}/search  X-API-KEY  {q, num}
// 响应 organic[]: title/link/snippet/date/siteName
type Serper struct {
	key     string
	base    string
	timeout time.Duration
}

func NewSerper(key, base string, timeout time.Duration) *Serper {
	if base == "" {
		base = "https://google.serper.dev"
	}
	return &Serper{key: key, base: strings.TrimRight(base, "/"), timeout: timeout}
}

func (p *Serper) Name() string { return "serper" }

type serperResp struct {
	Organic *[]struct {
		Title    string `json:"title"`
		Link     string `json:"link"`
		Snippet  string `json:"snippet"`
		Date     string `json:"date"`
		SiteName string `json:"siteName"`
	} `json:"organic"`
	Error string `json:"error"`
}

func (p *Serper) Search(ctx context.Context, req *Request) ([]api.SearchResult, error) {
	body := map[string]any{"q": req.Query, "num": req.Count}
	var out serperResp
	err := doJSON(ctx, httpMethodPost, p.base+"/search",
		map[string]string{"X-API-KEY": p.key}, body, &out, p.timeout)
	if err != nil {
		return nil, err
	}
	if out.Error != "" {
		return nil, NewError(ErrInvalidResp, "serper business error")
	}
	if out.Organic == nil {
		return nil, NewError(ErrInvalidResp, "serper missing result container")
	}
	items := *out.Organic
	results := make([]api.SearchResult, 0, len(items))
	for i, it := range items {
		results = append(results, api.SearchResult{
			RerankScore: RankScore(i, len(items)),
			Title:       it.Title,
			URL:         it.Link,
			Snippet:     Truncate(it.Snippet, 200),
			Summary:     Truncate(it.Snippet, 800),
			Content:     "",
			SiteName:    StrPtr(it.SiteName),
			SiteIcon:    nil,
			Date:        ParseDate(it.Date),
			Authority:   -1,
		})
	}
	return results, nil
}
