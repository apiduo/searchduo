// Package core 实现路由策略与结果聚合。
//
// 三种策略：
//
//	single   —— 只用优先级最高的可用 provider（最省成本）
//	fallback —— 按优先级依次尝试，第一个「成功判定」即返回（合法空结果也算成功）
//	all      —— 并发调用全部 provider，按规范化 URL 去重保留最佳候选，确定性排序（质量优先）
//
// 正确性约定（来自对抗审查）：
//   - 零可用 provider / 全部上游失败 → 返回错误，绝不伪装成 HTTP 200 空结果。
//   - 去重按高分优先而非到达顺序，排序含确定性裁决条件。
//   - 三种策略共享最终 count 截断与有效链接过滤。
package core

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"sync"

	"search-aggregator/internal/api"
	"search-aggregator/internal/provider"
)

// ErrNoProvider 无可用上游；ErrAllFailed 全部上游失败（均映射为 503/502）。
var (
	ErrNoProvider = errors.New("no enabled search provider")
	ErrAllFailed  = errors.New("all upstream providers failed")
)

type Engine struct {
	entries  []*provider.Entry
	strategy string
}

func NewEngine(entries []*provider.Entry, strategy string) *Engine {
	active := make([]*provider.Entry, 0, len(entries))
	for _, e := range entries {
		if e.Enabled {
			active = append(active, e)
		}
	}
	return &Engine{entries: active, strategy: strategy}
}

func (e *Engine) Search(ctx context.Context, req *api.SearchRequest) ([]api.SearchResult, string, error) {
	preq := provider.CloneReq(req)
	if len(e.entries) == 0 {
		return nil, "", ErrNoProvider
	}
	switch e.strategy {
	case "single":
		return e.single(ctx, preq)
	case "all":
		return e.all(ctx, preq)
	default: // fallback
		return e.fallback(ctx, preq)
	}
}

func (e *Engine) single(ctx context.Context, req *provider.Request) ([]api.SearchResult, string, error) {
	p := e.entries[0]
	res, err := p.Provider.Search(ctx, req)
	if err != nil {
		return nil, "", err
	}
	out, err := validated(res, req.Count)
	return out, p.Provider.Name(), err
}

func (e *Engine) fallback(ctx context.Context, req *provider.Request) ([]api.SearchResult, string, error) {
	var lastErr error
	for _, entry := range e.entries {
		// M1：客户端取消或总预算耗尽时立即停止切换，不再发起新调用。
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		res, err := entry.Provider.Search(ctx, req)
		if err == nil {
			out, valErr := validated(res, req.Count)
			if valErr == nil {
				return out, entry.Provider.Name(), nil
			}
			// H3：上游返回了条目但全部无效 → 数据质量错误，继续尝试下一家。
			err = valErr
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrAllFailed
	}
	return nil, "", lastErr
}

// candidate 是 core 内部包装，携带聚合所需的元信息，不暴露到北向响应。
type candidate struct {
	result   api.SearchResult
	provider string
	priority int
	rank     int // 上游原始位置
}

type callResult struct {
	results  []api.SearchResult
	name     string
	priority int
	err      error
}

func (e *Engine) all(ctx context.Context, req *provider.Request) ([]api.SearchResult, string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ch := make(chan callResult, len(e.entries))
	var wg sync.WaitGroup
	for _, entry := range e.entries {
		entry := entry
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := entry.Provider.Search(ctx, req)
			ch <- callResult{results: res, err: err, name: entry.Provider.Name(), priority: entry.Priority}
		}()
	}
	go func() {
		wg.Wait()
		close(ch)
	}()

	best := make(map[string]candidate)
	used := make([]string, 0, len(e.entries))
	successes := 0
	for r := range ch {
		if r.err != nil {
			continue // 单家失败不拖垮整体
		}
		// H3：返回了条目但全部无效链接 → 视为该家数据质量失败，不计成功。
		if len(r.results) > 0 && !anyValid(r.results) {
			continue
		}
		successes++
		used = append(used, r.name)
		for i, item := range r.results {
			key := canonicalURL(item.URL)
			if key == "" {
				continue
			}
			c := candidate{result: item, provider: r.name, priority: r.priority, rank: i}
			// M3：高分优先保留，与到达顺序无关；全维度相同时按 provider 名裁决。
			if old, exists := best[key]; !exists || better(c, old) {
				best[key] = c
			}
		}
	}
	// H2：全部失败是故障，不是「零命中」。
	if successes == 0 {
		return nil, "", ErrAllFailed
	}

	cands := make([]candidate, 0, len(best))
	for _, c := range best {
		cands = append(cands, c)
	}
	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.result.RerankScore != b.result.RerankScore {
			return a.result.RerankScore > b.result.RerankScore
		}
		if a.priority != b.priority {
			return a.priority < b.priority
		}
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.provider != b.provider {
			return a.provider < b.provider
		}
		return a.result.URL < b.result.URL
	})
	out := make([]api.SearchResult, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.result)
	}
	sort.Strings(used) // 确定性：响应头中的来源列表与并发顺序无关
	return finalize(out, req.Count), strings.Join(used, ","), nil
}

func better(a, b candidate) bool {
	if a.result.RerankScore != b.result.RerankScore {
		return a.result.RerankScore > b.result.RerankScore
	}
	if a.priority != b.priority {
		return a.priority < b.priority
	}
	if a.rank != b.rank {
		return a.rank < b.rank
	}
	if a.provider != b.provider {
		return a.provider < b.provider // M3：完全同分时按来源名裁决，消除到达顺序依赖
	}
	return a.result.URL < b.result.URL
}

// validated 区分「合法零命中」与「返回了条目但全部无效」（H3）。
func validated(results []api.SearchResult, count int) ([]api.SearchResult, error) {
	if len(results) == 0 {
		return []api.SearchResult{}, nil // 上游确认零命中
	}
	out := finalize(results, count)
	if len(out) == 0 {
		return nil, provider.NewError(provider.ErrDataQuality, "upstream returned only invalid results")
	}
	return out, nil
}

func anyValid(results []api.SearchResult) bool {
	for _, r := range results {
		if provider.ValidHTTPURL(r.URL) {
			return true
		}
	}
	return false
}

// finalize 统一执行有效链接过滤与 count 截断（M5/M6），所有策略共用。
func finalize(results []api.SearchResult, count int) []api.SearchResult {
	out := make([]api.SearchResult, 0, len(results))
	for _, r := range results {
		if !provider.ValidHTTPURL(r.URL) {
			continue
		}
		out = append(out, r)
		if len(out) >= count {
			break
		}
	}
	return out
}

// trackingParams 仅剔除明确的跟踪参数，保留 id/p/v 等业务参数（M2）。
var trackingParams = map[string]bool{
	"utm_source": true, "utm_medium": true, "utm_campaign": true,
	"utm_term": true, "utm_content": true, "utm_id": true,
	"fbclid": true, "gclid": true, "gbraid": true, "wbraid": true,
	// 注意：ref / source / spm 可能承载业务含义（如 ?ref=main），不在此剔除。
}

// canonicalURL 结构化归一化：scheme/host 小写、去默认端口、剔除跟踪参数、
// 保留业务参数并排序，尾斜杠不影响去重但保留原 URL 用于返回。
func canonicalURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "" // M6：https://:443/a 的 Host 非空但 Hostname 为空
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	q := u.Query()
	for k := range q {
		if trackingParams[strings.ToLower(k)] {
			q.Del(k)
		}
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	result := scheme + "://" + host
	if port != "" {
		result += ":" + port
	}
	result += path
	if encoded := q.Encode(); encoded != "" {
		result += "?" + encoded
	}
	return result
}
