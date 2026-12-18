package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"search-aggregator/internal/api"
	"search-aggregator/internal/config"
)

func init() {
	Register("brave", func(cfg config.ProviderConfig, timeout time.Duration) (Provider, error) {
		return NewBrave(cfg.APIKey, cfg.BaseURL, timeout), nil
	})
}

// Brave Search API
// GET {base}/res/v1/web/search?q=&count=  X-Subscription-Token
// 响应 web.results[]: title/url/description/page_age/profile.name/profile.img
type Brave struct {
	key     string
	base    string
	timeout time.Duration
}

func NewBrave(key, base string, timeout time.Duration) *Brave {
	if base == "" {
		base = "https://api.search.brave.com/res/v1"
	}
	return &Brave{key: key, base: strings.TrimRight(base, "/"), timeout: timeout}
}

func (p *Brave) Name() string { return "brave" }

type braveResp struct {
	Web *struct {
		Results *[]struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
			PageAge     string `json:"page_age"`
			Age         string `json:"age"`
			Profile     struct {
				Name string `json:"name"`
				Img  string `json:"img"`
			} `json:"profile"`
			ExtraSnippets []string `json:"extra_snippets"`
		} `json:"results"`
	} `json:"web"`
	Error string `json:"error"`
}

func (p *Brave) Search(ctx context.Context, req *Request) ([]api.SearchResult, error) {
	url := fmt.Sprintf("%s/web/search?q=%s&count=%d", p.base, urlQueryEscape(req.Query), req.Count)
	var out braveResp
	err := doJSON(ctx, httpMethodGet, url,
		map[string]string{"X-Subscription-Token": p.key}, nil, &out, p.timeout)
	if err != nil {
		return nil, err
	}
	if out.Error != "" {
		return nil, NewError(ErrInvalidResp, "brave business error")
	}
	// H3：web 或 results 缺失 → 协议异常；空数组 → 合法零命中。
	if out.Web == nil || out.Web.Results == nil {
		return nil, NewError(ErrInvalidResp, "brave missing result container")
	}
	items := *out.Web.Results
	results := make([]api.SearchResult, 0, len(items))
	for i, it := range items {
		date := it.PageAge
		if date == "" {
			date = it.Age
		}
		summary := it.Description
		if len(it.ExtraSnippets) > 0 {
			summary = it.Description + "\n" + strings.Join(it.ExtraSnippets, "\n")
		}
		results = append(results, api.SearchResult{
			RerankScore: RankScore(i, len(items)),
			Title:       it.Title,
			URL:         it.URL,
			Snippet:     Truncate(it.Description, 200),
			Summary:     Truncate(summary, 800),
			Content:     "",
			SiteName:    StrPtr(it.Profile.Name),
			SiteIcon:    StrPtr(it.Profile.Img),
			Date:        ParseDate(date),
			Authority:   -1,
		})
	}
	return results, nil
}
