// Package api 定义北向契约。
//
// 北向完全复用 DeepSeek 官方 Search API 的请求/响应结构：
//
//	POST /v1/tools/search
//	请求: {query, count, ori_question, localization, need_content}
//	响应: {"results":[{rerank_score,title,url,snippet,summary,content,
//	                   site_name,site_icon,date,authority}]}
//
// 任何 DeepSeek search 客户端只需把 base_url 指向本网关即可接入。
// 内部统一 schema 直接采用 SearchResult，省掉一层转换。
package api

const (
	MaxQueryRunes = 10000
	MaxCount      = 50
	DefaultCount  = 10
)

// SearchRequest 与 DeepSeek /v1/tools/search 请求体逐字段兼容。
// 未知字段由调用方忽略（与官方行为一致）。
type SearchRequest struct {
	Query        string  `json:"query"`
	Count        int     `json:"count"`
	OriQuestion  *string `json:"ori_question"`
	Localization string  `json:"localization"`
	NeedContent  bool    `json:"need_content"`
}

// SearchResult 与 DeepSeek Search 响应中的单条结果逐字段兼容。
// 指针字段为 nullable，对应官方的 string|null。
type SearchResult struct {
	RerankScore float64 `json:"rerank_score"`
	Title       string  `json:"title"`
	URL         string  `json:"url"`
	Snippet     string  `json:"snippet"`
	Summary     string  `json:"summary"`
	Content     string  `json:"content"`
	SiteName    *string `json:"site_name"`
	SiteIcon    *string `json:"site_icon"`
	Date        *string `json:"date"`
	Authority   int     `json:"authority"`
}

// SearchResponse 与 DeepSeek 响应体一致：无命中时 results 为空数组。
type SearchResponse struct {
	Results []SearchResult `json:"results"`
}

// ErrorBody 为 OpenAI 兼容错误格式，param 恒为 null（与官方一致）。
type ErrorBody struct {
	Error struct {
		Message string  `json:"message"`
		Type    string  `json:"type"`
		Param   *string `json:"param"`
		Code    *string `json:"code"`
	} `json:"error"`
}

func NewErrorBody(message, typ string, code *string) ErrorBody {
	var b ErrorBody
	b.Error.Message = message
	b.Error.Type = typ
	b.Error.Param = nil
	b.Error.Code = code
	return b
}
