// Package provider 定义南向适配器接口与归一化工具。
//
// 设计原则（第一性原理）：
// 上游各家的 score 尺度、日期格式、字段命名互不相同。若每家各写一套转换，
// 核心层就要理解 N 种方言。因此收敛为：每个 adapter 输出统一的
// api.SearchResult，所有脏活（截断/解析/打分）在 adapter 内闭环。
package provider

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"search-aggregator/internal/api"
)

// Request 是 adapter 视角的归一化请求，字段与北向一一对应。
type Request struct {
	Query        string
	Count        int
	OriQuestion  string
	Localization string
	NeedContent  bool
}

// Provider 是南向适配器契约。新增一家 = 一个文件 + Register 一次。
type Provider interface {
	Name() string
	Search(ctx context.Context, req *Request) ([]api.SearchResult, error)
}

// ---------- 归一化工具 ----------

// ClampCount 把 count 收敛到 [1, MaxCount]。
func ClampCount(n int) int {
	if n < 1 {
		return api.DefaultCount
	}
	if n > api.MaxCount {
		return api.MaxCount
	}
	return n
}

// StrPtr 返回字符串指针，nil 用于表达官方的 null。
func StrPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

var (
	reYear   = regexp.MustCompile(`^\d{4}$`)
	reDate   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reEpochS = regexp.MustCompile(`^\d{10}$`)
	reEpochM = regexp.MustCompile(`^\d{13}$`)
)

// ParseDate 把各家五花八门的日期统一为 UTC RFC3339；无法解析返回 nil。
func ParseDate(raw string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var t time.Time
	// 标准 RFC3339 / RFC3339Nano
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		t = parsed
	} else if reEpochM.MatchString(raw) {
		v, _ := strconv.ParseInt(raw, 10, 64)
		t = time.UnixMilli(v)
	} else if reEpochS.MatchString(raw) {
		v, _ := strconv.ParseInt(raw, 10, 64)
		t = time.Unix(v, 0)
	} else if reDate.MatchString(raw) {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return nil // 如 2026-02-30：正则通过但非法日历日期
		}
		t = parsed
	} else if reYear.MatchString(raw) {
		parsed, err := time.Parse("2006", raw)
		if err != nil {
			return nil
		}
		t = parsed
	} else {
		return nil
	}
	t = t.UTC()
	s := t.Format(time.RFC3339)
	return &s
}

// RankScore 在无原生 score 时按位次给分。
// DeepSeek 官方示例中优质结果为 2.4/2.39/2.34，≥1.5 视为优质，
// 因此首位给 2.4，逐位递减 0.06，下限 1.0。
func RankScore(rank, total int) float64 {
	s := 2.4 - float64(rank)*0.06
	if s < 1.0 {
		s = 1.0
	}
	return math.Round(s*100) / 100
}

// ScaleScore 把上游 score 线性映射到 DeepSeek 的 0~3 区间。
// max 为该上游的满分上限（如 Tavily/Exa 为 1.0）。
func ScaleScore(raw, max float64) float64 {
	if max <= 0 {
		return 0
	}
	s := (raw / max) * 3.0
	if s < 0 {
		s = 0
	}
	if s > 3 {
		s = 3
	}
	return math.Round(s*100) / 100
}

// Truncate 按 rune 截断，避免多字节字符被切断。
func Truncate(s string, runes int) string {
	if runes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= runes {
		return s
	}
	return string(r[:runes])
}

// CloneReq 把北向请求转为 adapter 请求，并预填默认值。
func CloneReq(r *api.SearchRequest) *Request {
	ori := ""
	if r.OriQuestion != nil {
		ori = *r.OriQuestion
	}
	return &Request{
		Query:        r.Query,
		Count:        ClampCount(r.Count),
		OriQuestion:  ori,
		Localization: r.Localization,
		NeedContent:  r.NeedContent,
	}
}
