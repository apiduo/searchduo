package gateway

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

//go:embed web/index.html
var homepageHTML []byte

// homepageAsset 是搜索主页在进程启动时一次性算好的派生物：压缩体、校验器与内容安全策略。
type homepageAsset struct {
	raw    []byte
	gz     []byte
	etag   string // 未压缩表示的校验器
	etagGz string // gzip 表示的校验器（内容编码不同，强校验器必须不同）
	csp    string
}

var homepage = newHomepageAsset(homepageHTML)

var (
	inlineScriptRe = regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	inlineStyleRe  = regexp.MustCompile(`(?s)<style>(.*?)</style>`)
)

func newHomepageAsset(html []byte) homepageAsset {
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression) // 级别为合法常量，不会出错
	_, _ = zw.Write(html)
	_ = zw.Close()

	sum := sha256.Sum256(html)
	tag := hex.EncodeToString(sum[:8])
	return homepageAsset{
		raw:    html,
		gz:     buf.Bytes(),
		etag:   `"` + tag + `"`,
		etagGz: `"` + tag + `-gz"`,
		csp:    homepageCSP(html),
	}
}

// homepageCSP 按页面里每个内联 <script> / <style> 的内容哈希生成策略，不含 'unsafe-inline'：
// 页面自带的脚本与样式可以运行，其余一律不行。结果正文来自第三方搜索源，前端虽然逐字段转义，
// 但即使某处转义出现疏漏，被注入的 <script>、on* 事件属性、style 属性也不会生效，
// 页面同样无法加载外部资源或向其他域名发请求。
// frame-ancestors 'none'：页面保存着访问密钥，并且会自动执行 ?q= 搜索，因此不允许被任何站点嵌入——
// 防点击劫持；在没有做第三方存储分区的浏览器里，也避免他人内嵌 ?q= 链接、借用户的密钥消耗上游额度。
func homepageCSP(html []byte) string {
	return strings.Join([]string{
		"default-src 'none'",
		"script-src" + cspHashes(inlineScriptRe, html),
		"style-src" + cspHashes(inlineStyleRe, html),
		"img-src data:",
		"connect-src 'self'",
		"form-action 'self'",
		"base-uri 'none'",
		"frame-ancestors 'none'",
	}, "; ")
}

// 浏览器解析 HTML 时会先把 CRLF / CR 归一化为 LF，再对脚本文本求哈希。
// 源文件若被检出成 CRLF（Windows 上的 git autocrlf），按原始字节求出的哈希就对不上，页面脚本会被整体拦截。
var newlineNormalizer = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func cspHashes(re *regexp.Regexp, html []byte) string {
	var b strings.Builder
	for _, m := range re.FindAllSubmatch(html, -1) {
		sum := sha256.Sum256([]byte(newlineNormalizer.Replace(string(m[1]))))
		b.WriteString(" 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'")
	}
	if b.Len() == 0 {
		return " 'none'"
	}
	return b.String()
}

// serveHomepage 响应 GET / HEAD "/"。
func serveHomepage(w http.ResponseWriter, r *http.Request) {
	a := homepage
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-cache") // 每次都校验：升级后立即生效，未变化时只回 304
	hd.Set("Vary", "Accept-Encoding")
	hd.Set("Content-Security-Policy", a.csp)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("Referrer-Policy", "no-referrer")

	body, etag := a.raw, a.etag
	gz := acceptsGzip(r.Header.Get("Accept-Encoding"))
	if gz {
		body, etag = a.gz, a.etagGz
	}
	hd.Set("ETag", etag)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if gz {
		hd.Set("Content-Encoding", "gzip")
	}
	hd.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

// acceptsGzip 解析 Accept-Encoding：显式的 gzip 条目优先于 "*"，q=0 表示拒绝。
func acceptsGzip(header string) bool {
	explicit, found, star := false, false, false
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(part, ";")
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "gzip", "x-gzip":
			explicit, found = qPositive(params), true
		case "*":
			star = qPositive(params)
		}
	}
	if found {
		return explicit
	}
	return star
}

func qPositive(params string) bool {
	for _, p := range strings.Split(params, ";") {
		k, v, ok := strings.Cut(p, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return err != nil || q > 0
	}
	return true
}

// etagMatches 按弱比较判断 If-None-Match（前置代理压缩时会把校验器改写成 W/ 形式）。
func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		t := strings.TrimSpace(part)
		if t == "*" || strings.TrimPrefix(t, "W/") == etag {
			return true
		}
	}
	return false
}
