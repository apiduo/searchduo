package provider

import (
	"context"
	"strings"
	"time"

	"search-aggregator/internal/api"
	"search-aggregator/internal/config"
)

// Jina Search API（s.jina.ai）
// GET https://s.jina.ai/{encoded_query}   Bearer（可选）  Accept: application/json
// 响应为条目数组，每条 {url, title, content, timestamp}；Jina 会抓取 top5 正文。
// 注意：Jina 按输出 token 计费，need_content=true 时成本显著上升，交由调用方控制。
type Jina struct {
	key     string
	base    string
	timeout time.Duration
}

func init() {
	Register("jina", func(cfg config.ProviderConfig, timeout time.Duration) (Provider, error) {
		return NewJina(cfg.APIKey, cfg.BaseURL, timeout), nil
	})
}

func NewJina(key, base string, timeout time.Duration) *Jina {
	if base == "" {
		base = "https://s.jina.ai"
	}
	return &Jina{key: key, base: strings.TrimRight(base, "/"), timeout: timeout}
}

func (p *Jina) Name() string { return "jina" }

type jinaItem struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp"`
}

func (p *Jina) Search(ctx context.Context, req *Request) ([]api.SearchResult, error) {
	url := p.base + "/" + urlQueryEscape(req.Query)
	headers := map[string]string{"Accept": "application/json"}
	if p.key != "" {
		headers["Authorization"] = "Bearer " + p.key
	}
	// Jina JSON 模式（Accept: application/json）直接返回条目数组。
	var arr *[]jinaItem
	if err := doJSON(ctx, httpMethodGet, url, headers, nil, &arr, p.timeout); err != nil {
		return nil, err
	}
	// H3：null 或非数组 → 协议异常；空数组 → 合法零命中。
	if arr == nil {
		return nil, NewError(ErrInvalidResp, "jina missing result array")
	}
	items := *arr
	results := make([]api.SearchResult, 0, len(items))
	for i, it := range items {
		content := ""
		if req.NeedContent {
			content = it.Content
		}
		results = append(results, api.SearchResult{
			RerankScore: RankScore(i, len(items)),
			Title:       it.Title,
			URL:         it.URL,
			Snippet:     Truncate(it.Content, 200),
			Summary:     Truncate(it.Content, 800),
			Content:     Truncate(content, 8000),
			SiteName:    StrPtr(hostFromURL(it.URL)),
			SiteIcon:    nil,
			Date:        ParseDate(it.Timestamp),
			Authority:   -1,
		})
	}
	return results, nil
}
