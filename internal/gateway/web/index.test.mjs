// 搜索主页 index.html 里纯函数的单元断言（转义、链接白名单、高亮与中文分词、日期、错误文案、密钥校验）。
// 运行：node internal/gateway/web/index.test.mjs        （需要 Node 18+；不需要 npm 依赖）
// `go test ./internal/gateway/` 在本机装有 Node 18+ 时会顺带执行它（没有则跳过）。
//
// 做法：直接从 index.html 的内联脚本里按函数名取出源码再执行——测的就是线上那份代码，没有第二份实现。
// 浏览器里的交互（键盘、焦点、历史、主题、响应式）不在此列，见 README「验证」一节。
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const html = fs.readFileSync(new URL('./index.html', import.meta.url), 'utf8').replace(/\r\n?/g, '\n');   // 兼容 CRLF 检出
const scripts = [...html.matchAll(/<script>\n([\s\S]*?)<\/script>/g)].map((m) => m[1]);
assert.equal(scripts.length, 2, 'expected exactly two inline scripts');
const js = scripts[1];

function grab(pattern) {
  const m = js.match(pattern);
  assert.ok(m, 'not found in index.html: ' + pattern);
  return m[0];
}
const fn = (name) => grab(new RegExp('^  function ' + name + '\\([\\s\\S]*?^  }\\n', 'm'));
const source = [
  grab(/^  var AVATAR_CLASSES = .*\n/m),
  grab(/^  var KEY_RE = .*\n/m),
  grab(/^  var STOP_WORDS = [\s\S]*?^  try \{[\s\S]*?catch \(e\) \{\}\n/m),
  ...['esc', 'resultUrl', 'pad2', 'fmtDate', 'fmtDuration', 'firstChar', 'avatarClass',
    'scoreOf', 'hostOf', 'siteOf', 'sortItems', 'filterItems',
    'queryTerms', 'makeHighlighter', 'describeError', 'canRetry', 'keyProblem'].map(fn),
].join('\n');

const sandbox = { Intl, URL, Date, Headers, console };
vm.createContext(sandbox);
vm.runInContext(source, sandbox);
const { esc, resultUrl, fmtDate, fmtDuration, firstChar, avatarClass, makeHighlighter, describeError, canRetry, keyProblem, sortItems, filterItems } = sandbox;
// 沙箱里创建的数组与外层的 Array 原型不同：取词结果先转成本域数组再比较。
const queryTerms = (q) => Array.from(sandbox.queryTerms(q));
const sorted = (q) => queryTerms(q).sort();

// ---- 转义与链接协议白名单 ----
assert.equal(esc('<img src=x onerror="a">&\''), '&lt;img src=x onerror=&quot;a&quot;&gt;&amp;&#39;');
assert.equal(resultUrl('javascript:alert(1)'), null);
assert.equal(resultUrl('data:text/html,x'), null);
assert.equal(resultUrl('//evil.example/x'), null);
assert.ok(resultUrl('https://a.com/x'));

// ---- 高亮：先切分再转义 ----
assert.equal(makeHighlighter('DeepSeek V4 发布')('DeepSeek V4 今日发布 <b>'),
  '<mark>DeepSeek</mark> <mark>V4</mark> 今日<mark>发布</mark> &lt;b&gt;');
// 检索词恰好是 amp / lt 时，不会把标记插进 &amp; 这样的实体里
assert.equal(makeHighlighter('amp')('a & b amp'), 'a &amp; b <mark>amp</mark>');
// 纯 ASCII 词按整词匹配；与汉字相邻时仍算词边界
assert.equal(makeHighlighter('Go 限流')('Google Go 限流器'), 'Google <mark>Go</mark> <mark>限流</mark>器');
assert.equal(makeHighlighter('Go 限流')('Go语言 Google'), '<mark>Go</mark>语言 Google');
// 检索算子、排除词、单字符不高亮；首尾标点被剥离
assert.deepEqual(queryTerms('site:github.com -广告 "new-api" a 发布？'), ['new-api', '发布']);
// 原型属性名可以作为检索词
assert.deepEqual(queryTerms('constructor toString'), ['constructor', 'toString']);
// 正则元字符安全
assert.equal(makeHighlighter('C++ (test)')('use C++ (test) now'), 'use <mark>C++</mark> (<mark>test</mark>) now');
// 没有可高亮的词时退化为纯转义
assert.equal(makeHighlighter('a')('<x>'), '&lt;x&gt;');
// 查询本身含 HTML：命中的词与其余文本都被转义
assert.equal(makeHighlighter('<script>')('<script>alert(1)</script>'), '<mark>&lt;script&gt;</mark>alert(1)&lt;/script&gt;');
// 性质断言：无论查询与正文里有什么，输出里除了 <mark> 之外不存在任何原始尖括号或引号
for (const [q, text] of [
  ['"><img src=x>', 'a "><img src=x> b'], ['<svg/onload=1>', 'x <svg/onload=1> y'], ["'onmouseover='", "t 'onmouseover=' u"],
  ['mark', '</mark><script>1</script> mark'], ['&lt; &amp;', '&lt;b&gt; &amp;amp; <i>'],
]) {
  const rest = makeHighlighter(q)(text).replace(/<\/?mark>/g, '');
  assert.ok(!/[<>"']/.test(rest), 'raw markup leaked for ' + JSON.stringify([q, text]) + ' -> ' + rest);
}

// 中文按词切分依赖运行环境自带的词典（完整 ICU）。精简 ICU 的 Node 没有词典，页面会退化为「整句当一个词」——
// 那是预期内的降级，不是缺陷，所以这一组只在有词典时断言，避免 go test 因环境差异误报。
const hasZhDict = Array.from(new Intl.Segmenter('zh', { granularity: 'word' }).segment('实现并发'), (x) => x.segment).join('|') === '实现|并发';
if (hasZhDict) {
  // ---- 中文分词：词典没收录的词会被拆成单字，要拼回去 ----
  assert.deepEqual(sorted('Go 如何实现并发限流？'), ['Go', '如何实现并发限流', '实现', '并发', '限流'].sort());
  assert.deepEqual(sorted('上海有哪些免费博物馆？'), ['上海有哪些免费博物馆', '上海', '免费', '博物', '博物馆'].sort());
  assert.deepEqual(sorted('电子书阅读器怎么选？'), ['电子书阅读器怎么选', '电子', '电子书', '阅读', '阅读器'].sort());
  assert.deepEqual(sorted('秘塔搜索接口鉴权'), ['秘塔搜索接口鉴权', '秘塔', '搜索', '接口', '鉴权'].sort());
  assert.deepEqual(sorted('手冲咖啡怎么控制水温？'), ['手冲咖啡怎么控制水温', '手冲', '咖啡', '控制', '水温'].sort());
  assert.equal(makeHighlighter('Go 如何实现并发限流？')('用 Go 实现高并发场景下的限流'),
    '用 <mark>Go</mark> <mark>实现</mark>高<mark>并发</mark>场景下的<mark>限流</mark>');
  assert.equal(makeHighlighter('上海有哪些免费博物馆？')('上海有 20 家免费的博物馆'),
    '<mark>上海</mark>有 20 家<mark>免费</mark>的<mark>博物馆</mark>');
  assert.equal(makeHighlighter('电子书阅读器怎么选？')('怎么选电子书阅读器'), '怎么选<mark>电子书</mark><mark>阅读器</mark>');
  assert.equal(makeHighlighter('如何评估 RAG 检索质量？')('RAG 的检索质量评估方法'),
    '<mark>RAG</mark> 的<mark>检索质量</mark><mark>评估</mark>方法');
  // 疑问词、常见代词、「A不A」正反问结构不高亮；落单的虚词不并到前一个词上
  assert.deepEqual(sorted('这个是不是真的'), ['这个是不是真的', '真的'].sort());
  assert.ok(!queryTerms('可可粉能不能直接喝').includes('能不能'));
  assert.ok(!queryTerms('上海有哪些免费博物馆？').includes('上海有'));
  // 但叠字词与含虚词用字的正常词不能被误伤
  assert.ok(queryTerms('可可').includes('可可'));
  assert.ok(queryTerms('对等网络').includes('对等'));
} else {
  console.log('skipped: Chinese word segmentation assertions (no ICU dictionary in this Node build)');
}
// 超长查询：按出现顺序保留前 16 个词，靠前的短词不会因为按长度排序被挤掉
const longQ = 'Go ' + Array.from({ length: 30 }, (_, i) => 'keyword' + i).join(' ');
assert.equal(queryTerms(longQ).length, 16);
assert.ok(queryTerms(longQ).includes('Go'));

// ---- 日期 / 耗时 / 头像 ----
// 网关把「只有日期」的来源归一化为 UTC 零点：无论本机在哪个时区，都按 UTC 取日（用 TZ=America/Los_Angeles 运行可验证）
assert.equal(fmtDate('2026-12-01T00:00:00Z'), '2026-12-01');
assert.equal(fmtDate('2026-12-01T00:00:00+00:00'), '2026-12-01');
assert.equal(fmtDate('garbage'), '');
assert.equal(fmtDate(null), '');
assert.equal(fmtDate(1700000000), '');   // 非字符串一律不显示，而不是当成时间戳
assert.equal(fmtDate({}), '');
assert.equal(fmtDuration(38.4), '38 ms');
assert.equal(fmtDuration(0.2), '1 ms');
assert.equal(fmtDuration(1234), '1.23 s');
assert.equal(firstChar('😀abc'), '😀');   // 按码点取首字符，不切坏代理对
assert.equal(firstChar(''), '?');
assert.match(avatarClass('github.com'), /^av[0-8]$/);

// ---- 错误文案与重试判定 ----
assert.ok(describeError(401, 'invalid api key').startsWith('访问密钥'));
assert.ok(describeError(503, '').includes('没有可用的搜索来源'));
assert.equal(canRetry(401), false);   // 密钥不对，重试没有意义
assert.equal(canRetry(400), false);
assert.equal(canRetry(502), true);
assert.equal(canRetry(0), true);      // 网络错误

// ---- 访问密钥：只接受可见 ASCII ----
assert.equal(keyProblem('sk-local-demo'), '');
assert.equal(keyProblem(''), '');
for (const bad of ['sk-测试', 'sk a', 'sk-abc\u200b', 'ｓｋ-abc', 'sk-abc\n']) {
  assert.notEqual(keyProblem(bad), '', JSON.stringify(bad) + ' should be rejected');
}
// 校验存在的理由：非 ASCII 密钥放进请求头会让 fetch 直接抛 TypeError（旧实现把它误报成「无法连接」）
new Headers({ Authorization: 'Bearer sk-local-demo' });
assert.throws(() => new Headers({ Authorization: 'Bearer sk-测试' }), TypeError);

// ---- 结果排序与筛选（纯前端，不改写原数组） ----
const list = [
  { title: 'a', url: 'https://a.com/1', rerank_score: 1.2, date: '2026-12-01T00:00:00Z', site_name: '甲' },
  { title: 'b', url: 'https://b.com/2', rerank_score: 2.4, date: '2026-12-03T00:00:00Z', site_name: '乙' },
  { title: 'c', url: 'https://c.com/3', rerank_score: 2.4, date: null, site_name: '甲' },
  { title: 'd', url: 'javascript:alert(1)', rerank_score: '2.9', date: 'invalid' },
];
const ids = (arr) => Array.from(arr, (x) => x.title);   // 转成本域数组再比较（沙箱数组原型不同）
assert.deepEqual(ids(sortItems(list, 'default')), ['a', 'b', 'c', 'd']);
assert.deepEqual(ids(sortItems(list, 'score')), ['b', 'c', 'a', 'd']);          // 同分保持原顺序；非数字分按 0
assert.deepEqual(ids(sortItems(list, 'date')), ['b', 'a', 'c', 'd']);            // 无日期 / 非法日期排最后，同无日期保持原序
assert.deepEqual(ids(list), ['a', 'b', 'c', 'd']);                                 // 不修改入参
assert.deepEqual(ids(filterItems(list, true, '')), ['b', 'c']);                    // ≥ 1.5 为优质
assert.deepEqual(ids(filterItems(list, false, '甲')), ['a', 'c']);
assert.deepEqual(ids(filterItems(list, true, '甲')), ['c']);
assert.deepEqual(ids(filterItems(list, false, '不存在的站点')), []);
assert.equal(filterItems([{ url: 'https://x.com/' }], false, 'x.com').length, 1);  // 无 site_name 时按域名归组

console.log('homepage unit tests: ok');
