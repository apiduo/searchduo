package core

import (
	"testing"

	"search-aggregator/internal/api"
)

// M2：跟踪参数被剔除，业务参数保留，不同业务参数不得误去重。
func TestCanonicalURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://Example.com:443/a/?utm_source=x&id=100", "https://example.com/a?id=100"},
		{"https://example.com/a?id=200", "https://example.com/a?id=200"},
		{"http://x.com:80/p#frag", "http://x.com/p"},
		{"https://x.com/a?utm_source=a&utm_medium=b", "https://x.com/a"},
		{"", ""},
		{"javascript:alert(1)", ""},
	}
	for _, c := range cases {
		got := canonicalURL(c.in)
		if got != c.want {
			t.Fatalf("canonicalURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// 关键：id=100 与 id=200 必须不同（避免误去重丢失网页）。
	if canonicalURL("https://x.com/a?id=100") == canonicalURL("https://x.com/a?id=200") {
		t.Fatal("business query params must not be stripped")
	}
}

// H3：上游返回条目但全部无效链接 → 数据质量错误，而非 200 空结果。
func TestValidatedAllInvalidIsError(t *testing.T) {
	bad := []api.SearchResult{{Title: "x", URL: ""}, {Title: "y", URL: "not-a-url"}}
	if _, err := validated(bad, 10); err == nil {
		t.Fatal("all-invalid results must be rejected")
	}
}

// H3 补充：合法空数组是成功。
func TestValidatedEmptyIsSuccess(t *testing.T) {
	out, err := validated(nil, 10)
	if err != nil || len(out) != 0 {
		t.Fatalf("empty results should succeed: %v %v", out, err)
	}
}
