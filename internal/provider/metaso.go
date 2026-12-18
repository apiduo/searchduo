package provider

import (
	"context"
	"strings"
	"time"

	"search-aggregator/internal/api"
	"search-aggregator/internal/config"
)

// Metaso 秘塔搜索 API（取其中的网页来源，归一化到链接检索 schema）。
// POST {base}/search  Bearer  {query, mode:"web", sources:["web"], size}
// 秘塔是「答案型」接口：响应除 sources 外还含 answer/mindmap；本网关首期只取
// sources[] 里的网页结果，answer 一律丢弃，保持与其余 SERP adapter 同构。
// 响应结构在不同版本间有差异，故对 sources/webPages/results 做弹性解析。
type Metaso struct {
	key     string
	base    string
	timeout time.Duration
}

func init() {
	Register("metaso", func(cfg config.ProviderConfig, timeout time.Duration) (Provider, error) {
		return NewMetaso(cfg.APIKey, cfg.BaseURL, timeout), nil
	})
}

func NewMetaso(key, base string, timeout time.Duration) *Metaso {
	if base == "" {
		base = "https://api.metaso.cn/v1"
	}
	return &Metaso{key: key, base: strings.TrimRight(base, "/"), timeout: timeout}
}

func (p *Metaso) Name() string { return "metaso" }

// metasoResp 用 map 做弹性解析，兼容 result.sources / data.webPages / sources 等多种包装。
type metasoResp struct {
	Result  jsonRaw `json:"result"`
	Data    jsonRaw `json:"data"`
	Sources jsonRaw `json:"sources"`
	Answer  string  `json:"answer"`
	Code    int     `json:"code"`
}

// jsonRaw 延迟解析：先拿到原始字节，再由 extractMetasoItems 按候选路径探测。
type jsonRaw = map[string]any

func (p *Metaso) Search(ctx context.Context, req *Request) ([]api.SearchResult, error) {
	body := map[string]any{
		"query":   req.Query,
		"mode":    "web",
		"sources": []string{"web"},
		"size":    req.Count,
	}
	var raw map[string]any
	headers := map[string]string{"Authorization": "Bearer " + p.key}
	if err := doJSON(ctx, httpMethodPost, p.base+"/search", headers, body, &raw, p.timeout); err != nil {
		return nil, err
	}
	items, found := extractMetasoItems(raw)
	if !found {
		return nil, NewError(ErrInvalidResp, "metaso missing result container")
	}
	results := make([]api.SearchResult, 0, len(items))
	for i, m := range items {
		title := firstString(m, "title", "name", "siteName")
		url := firstString(m, "url", "link", "href")
		snippet := firstString(m, "snippet", "description", "summary", "content")
		content := ""
		if req.NeedContent {
			content = firstString(m, "content", "rowContent", "text")
		}
		results = append(results, api.SearchResult{
			RerankScore: RankScore(i, len(items)),
			Title:       title,
			URL:         url,
			Snippet:     Truncate(snippet, 200),
			Summary:     Truncate(snippet, 800),
			Content:     Truncate(content, 8000),
			SiteName:    StrPtr(firstString(m, "siteName", "host")),
			SiteIcon:    StrPtr(firstString(m, "favicon", "icon", "siteIcon")),
			Date:        ParseDate(firstString(m, "date", "publishTime", "publishedAt")),
			Authority:   -1,
		})
	}
	return results, nil
}

// extractMetasoItems 依次探测常见的来源包装路径。
// 返回 (列表, found)：found=true 表示找到了支持的容器（即使为空数组）；
// found=false 表示响应结构不符合任何已知路径，应判为协议异常（H3）。
func extractMetasoItems(raw map[string]any) ([]map[string]any, bool) {
	paths := [][]string{
		{"result", "sources"},
		{"result", "webPages"},
		{"data", "sources"},
		{"data", "webPages"},
		{"sources"},
		{"results"},
	}
	for _, path := range paths {
		cur := any(raw)
		ok := true
		for _, key := range path {
			m, isMap := cur.(map[string]any)
			if !isMap {
				ok = false
				break
			}
			cur, ok = m[key]
			if !ok {
				break
			}
		}
		if !ok || cur == nil {
			continue
		}
		if arr, isArr := cur.([]any); isArr {
			out := make([]map[string]any, 0, len(arr))
			for _, v := range arr {
				if m, isMap := v.(map[string]any); isMap {
					out = append(out, m)
				}
			}
			return out, true
		}
	}
	return nil, false
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if s, isStr := v.(string); isStr && strings.TrimSpace(s) != "" {
				return s // M6：跳过空白字符串，继续尝试备用字段
			}
		}
	}
	return ""
}
