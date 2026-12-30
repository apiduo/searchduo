package gateway

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"search-aggregator/internal/core"
)

func getHome(t *testing.T, method string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewHandler(core.NewEngine(nil, "fallback"), "", 0)
	r := httptest.NewRequest(method, "/", nil)
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHomepageSecurityHeaders(t *testing.T) {
	w := getHome(t, http.MethodGet, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{
		"default-src 'none'", "script-src 'sha256-", "style-src 'sha256-",
		"connect-src 'self'", "form-action 'self'", "base-uri 'none'", "frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP missing %q: %s", want, csp)
		}
	}
	// 策略的意义就在于不放行任意内联代码；一旦出现 unsafe-* 即等于没有策略。
	for _, bad := range []string{"unsafe-inline", "unsafe-eval", "http:", "https:", " *"} {
		if strings.Contains(csp, bad) {
			t.Errorf("CSP must not contain %q: %s", bad, csp)
		}
	}
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
		"Cache-Control":          "no-cache",
		"Vary":                   "Accept-Encoding",
		"Content-Type":           "text/html; charset=utf-8",
	} {
		if got := w.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

// 页面必须在自己的策略下可运行：每个内联脚本 / 样式都有对应哈希，且不存在哈希覆盖不到的内联代码。
func TestHomepageCompatibleWithCSP(t *testing.T) {
	html := string(homepageHTML)
	scripts := inlineScriptRe.FindAllStringSubmatch(html, -1)
	styles := inlineStyleRe.FindAllStringSubmatch(html, -1)
	if len(scripts) == 0 || len(styles) == 0 {
		t.Fatalf("expected inline script and style blocks, got %d / %d", len(scripts), len(styles))
	}
	// 所有 <script / <style 开标签都必须是不带属性的内联块，否则哈希正则会漏掉它。
	if n := strings.Count(html, "<script"); n != len(scripts) {
		t.Errorf("%d <script tags but only %d hashed (external or attributed script?)", n, len(scripts))
	}
	if n := strings.Count(html, "<style"); n != len(styles) {
		t.Errorf("%d <style tags but only %d hashed", n, len(styles))
	}
	csp := homepageCSP(homepageHTML)
	if got := strings.Count(csp, "'sha256-"); got != len(scripts)+len(styles) {
		t.Errorf("CSP has %d hashes, want %d", got, len(scripts)+len(styles))
	}

	// 去掉脚本块之后的标记里，不允许出现哈希策略会拦截的写法。
	markup := inlineScriptRe.ReplaceAllString(html, "")
	for name, re := range map[string]*regexp.Regexp{
		"inline event handler": regexp.MustCompile(`(?i)\son[a-z]+\s*=`),
		"style attribute":      regexp.MustCompile(`(?i)\sstyle\s*=`),
		"javascript: URL":      regexp.MustCompile(`(?i)javascript:`),
		"meta CSP":             regexp.MustCompile(`(?i)http-equiv`),
	} {
		if loc := re.FindStringIndex(markup); loc != nil {
			t.Errorf("homepage markup contains %s near %q", name, markup[loc[0]:min(loc[1]+40, len(markup))])
		}
	}
	// 脚本里同样不能有运行时会被拦截的写法：eval 类调用，以及经 innerHTML / setAttribute 写入的
	// style 属性（它们在 CSP 下会静默失效）。通过 CSSOM 改样式不受限，但本页一律用 class 切换。
	for _, s := range scripts {
		for _, bad := range []string{"eval(", "new Function", "style=", "setAttribute('style'", "document.write"} {
			if strings.Contains(s[1], bad) {
				t.Errorf("inline script uses %q, which the CSP blocks", bad)
			}
		}
	}
	// 页面不引用任何外部子资源（外链只出现在 <a href> 里）。
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)<(script|img|iframe|video|audio|source|embed|object)[^>]+src\s*=`),
		regexp.MustCompile(`(?i)<link[^>]+href\s*=\s*["']?https?:`),
		regexp.MustCompile(`(?i)@import|url\(\s*["']?https?:`),
	} {
		if loc := re.FindStringIndex(markup); loc != nil {
			t.Errorf("homepage references an external subresource: %q", markup[loc[0]:min(loc[1]+40, len(markup))])
		}
	}
}

func TestHomepageGzip(t *testing.T) {
	plain := getHome(t, http.MethodGet, nil)
	if enc := plain.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("unexpected Content-Encoding %q without Accept-Encoding", enc)
	}
	if !bytes.Equal(plain.Body.Bytes(), homepageHTML) {
		t.Fatal("identity body differs from embedded page")
	}

	w := getHome(t, http.MethodGet, map[string]string{"Accept-Encoding": "gzip, deflate, br"})
	if enc := w.Header().Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", enc)
	}
	if w.Body.Len() >= len(homepageHTML)/2 {
		t.Errorf("gzip body %d bytes is not meaningfully smaller than %d", w.Body.Len(), len(homepageHTML))
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, homepageHTML) {
		t.Fatal("gzip body does not decode to the embedded page")
	}
	if a, b := plain.Header().Get("ETag"), w.Header().Get("ETag"); a == "" || b == "" || a == b {
		t.Errorf("identity and gzip representations need distinct ETags, got %q / %q", a, b)
	}
}

func TestAcceptsGzip(t *testing.T) {
	for header, want := range map[string]bool{
		"":                        false,
		"gzip":                    true,
		"GZIP":                    true,
		"gzip, deflate, br, zstd": true,
		"br;q=1.0, gzip;q=0.8":    true,
		"gzip;q=0":                false,
		"gzip; q=0.0, br":         false,
		"identity":                false,
		"br, zstd":                false,
		"*":                       true,
		"*;q=0":                   false,
		"gzip;q=0, *":             false, // 显式拒绝优先于通配
		"x-gzip":                  true,
		"gzip;q=abc":              true, // 权重写错时按接受处理
	} {
		if got := acceptsGzip(header); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", header, got, want)
		}
	}
}

func TestHomepageConditionalGet(t *testing.T) {
	first := getHome(t, http.MethodGet, map[string]string{"Accept-Encoding": "gzip"})
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	for _, inm := range []string{etag, "W/" + etag, `"other", ` + etag, "*"} {
		w := getHome(t, http.MethodGet, map[string]string{"Accept-Encoding": "gzip", "If-None-Match": inm})
		if w.Code != http.StatusNotModified {
			t.Errorf("If-None-Match %q: status = %d, want 304", inm, w.Code)
		}
		if w.Body.Len() != 0 {
			t.Errorf("If-None-Match %q: 304 must not carry a body", inm)
		}
		if w.Header().Get("ETag") != etag || w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("If-None-Match %q: 304 should repeat ETag and security headers", inm)
		}
	}
	// 另一种表示的校验器不能命中。
	plainTag := getHome(t, http.MethodGet, nil).Header().Get("ETag")
	if w := getHome(t, http.MethodGet, map[string]string{"Accept-Encoding": "gzip", "If-None-Match": plainTag}); w.Code != http.StatusOK {
		t.Errorf("identity ETag matched the gzip representation: status = %d", w.Code)
	}
	if w := getHome(t, http.MethodGet, map[string]string{"If-None-Match": `"stale"`}); w.Code != http.StatusOK {
		t.Errorf("stale ETag: status = %d, want 200", w.Code)
	}
}

func TestHomepageHeadAndMethods(t *testing.T) {
	w := getHome(t, http.MethodHead, nil)
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("HEAD: status = %d, body = %d bytes", w.Code, w.Body.Len())
	}
	if w.Header().Get("Content-Length") == "" || w.Header().Get("Content-Security-Policy") == "" {
		t.Error("HEAD should carry the same headers as GET")
	}
	if w := getHome(t, http.MethodPost, nil); w.Code != http.StatusNotFound {
		t.Errorf("POST /: status = %d, want 404", w.Code)
	}
}

// 换行符不同（LF / CRLF）的同一份页面必须得到同一份策略：浏览器求哈希前会把换行归一化为 LF。
func TestHomepageCSPIgnoresLineEndings(t *testing.T) {
	lf := []byte("<style>\na{}\n</style><script>\nvar a = 1;\n</script>")
	crlf := bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n"))
	if a, b := homepageCSP(lf), homepageCSP(crlf); a != b {
		t.Errorf("CSP differs by line ending:\n LF:   %s\n CRLF: %s", a, b)
	}
	if got := homepageCSP([]byte("<p>no inline code</p>")); !strings.Contains(got, "script-src 'none'") || !strings.Contains(got, "style-src 'none'") {
		t.Errorf("page without inline code should get 'none': %s", got)
	}
}

// 主页内联脚本里的纯函数（转义、链接白名单、高亮分词、日期、密钥校验）由 web/index.test.mjs 断言，
// 这里在装有 Node 18+ 的机器上顺带执行；没有 Node 时跳过，不影响纯 Go 环境（如 Docker 构建）。
func TestHomepageScriptUnits(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH; skipping homepage script unit tests")
	}
	out, err := exec.Command(node, "-p", "process.versions.node.split('.')[0]").Output()
	major, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || major < 18 {
		t.Skipf("node 18+ required, found %q", strings.TrimSpace(string(out)))
	}
	cmd := exec.Command(node, "web/index.test.mjs")
	// 日期断言只有在 UTC 以西的时区才有区分力：固定一个，避免在东八区「碰巧通过」。
	cmd.Env = append(os.Environ(), "TZ=America/Los_Angeles")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("homepage script unit tests failed: %v\n%s", err, out)
	}
}
