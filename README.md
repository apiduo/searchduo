# search-aggregator

搜索聚合 API。北向**完全兼容 DeepSeek 官方 Search API**，南向把多家搜索服务归一化到统一契约。首期只做**链接检索（SERP）**，不做答案生成与正文 Reader。

任何 DeepSeek search 客户端只需把 base_url 指向本服务，即可无改造接入。

内置搜索主页：服务启动后访问 `GET /` 即可使用——搜索框、聚合结果、关键词高亮、深浅色主题，直接调用同源的 `/v1/tools/search`。单文件内嵌进二进制，不依赖任何外部资源，详见 [§4 搜索主页](#搜索主页)。

---

## 1. 北向契约

```
POST /v1/tools/search
Authorization: Bearer <SEARCH_AUTH_KEY>
Content-Type: application/json
```

请求（与 DeepSeek `/v1/tools/search` 逐字段兼容）：

```json
{
  "query": "DeepSeek V4 发布",
  "count": 10,
  "ori_question": "用户原始问题",
  "localization": "",
  "need_content": false
}
```

响应：

```json
{
  "results": [
    {
      "rerank_score": 2.4,
      "title": "标题",
      "url": "https://example.com/a?id=100",
      "snippet": "短摘要（100~200 字符）",
      "summary": "长摘要（600~800 字符）",
      "content": "",
      "site_name": "站点名",
      "site_icon": "https://example.com/favicon.ico",
      "date": "2026-01-02T00:00:00Z",
      "authority": -1
    }
  ]
}
```

- `site_name` / `site_icon` / `date` 为 nullable，缺失返回 `null`。
- `authority`：本网关统一返回 `-1`（未知），上游未提供该维度。
- `rerank_score` 0~3，≥1.5 视为优质；原生分（Tavily/Exa）线性映射到 0~3，无原生分来源用位置估算。
- 错误为 OpenAI 兼容格式，`param` / `code` 恒为 `null`：

```json
{"error":{"message":"all upstream providers failed","type":"api_error","param":null,"code":null}}
```

状态码映射：`200` 命中/合法零命中 · `400` 参数错误 · `401` 鉴权失败 · `413` 请求体过大 · `502` 上游全失败 · `503` 无可用 provider · `504` 超时。

其他端点：`GET /health`。响应头 `X-Search-Providers` 透出本次成功来源（逗号分隔）。

### 尚未实现的行为级兼容

`ori_question`、`localization` 会被反序列化并透传到内部请求，但**目前没有映射到任何上游**（各 adapter 忽略）。即：字段层面兼容，检索行为层面暂不生效。见「后续」章节。

---

## 2. 南向适配器

| Type | 服务 | 鉴权头 | 原生分 | need_content |
|---|---|---|---|---|
| `bocha` | 博查 Web Search | Bearer | 否（位置分） | 用 summary 回填 |
| `tavily` | Tavily Search | Bearer | 是（0~1） | 请求 raw_content |
| `brave` | Brave Search | X-Subscription-Token | 否 | 不支持（空） |
| `serper` | Serper (Google SERP) | X-API-KEY | 否 | 不支持（空） |
| `exa` | Exa Search | x-api-key | 是（0~1） | 请求 text |
| `metaso` | 秘塔搜索 | Bearer | 否 | 尝试内容字段 |
| `jina` | Jina s.jina.ai | Bearer（可匿名） | 否 | 使用返回正文 |

**新增一家 = 一个文件 + 一个 `init()` 注册 + 配置里加一条**，核心不改动。见 `internal/provider/registry.go`。

秘塔是「答案型」接口，本服务只取 `sources` 中的网页结果，`answer` / `mindmap` 一律丢弃，保持与其余 SERP 适配器同构。

---

## 3. 路由策略

配置 `strategy`：

- `single`：只用优先级最高的启用 provider，最省成本。
- `fallback`（默认）：按优先级依次尝试，第一个**成功判定**即返回（合法空结果也算成功）。
- `all`：并发调用全部 provider，按规范化 URL 去重保留最佳候选，确定性排序后取 Top N。

正确性约定：

- 零可用 provider / 全部上游失败 → 返回错误（503/502），**不伪装成 200 空结果**。
- 去重按高分优先而非到达顺序；同分按来源优先级、原始名次、URL 裁决，结果稳定。
- URL 归一化只剔除明确的跟踪参数（`utm_*`、`fbclid`、`gclid` 等），**保留业务参数**（如 `?id=100`）。
- 三种策略共享最终 `count` 截断与有效链接（HTTP(S)）过滤。
- 单次请求有总时间预算（`timeout_ms + 2s`），覆盖 fallback 多次切换与 all 全部并发。

---

## 4. 配置与运行

`config.json` 只放占位 key（`sk-change-me`），真实凭据一律走环境变量，不入库（见 `MEMORY.md` 约定）。

**关键设计**：启动前集中校验，占位 key / 非法策略 / 无启用 provider 一律拒绝启动。非回环监听地址若未设 `SEARCH_AUTH_KEY` 也拒绝启动。

```bash
# 本地（回环免鉴权，单 provider 联调）
cp .env.example .env   # 把 SEARCH_BOCHA_API_KEY 换成真实 key；SEARCH_AUTH_KEY 换成你自己的值
go run ./cmd/server -config config.json
# 或用 docker（容器内监听 0.0.0.0，见 config.docker.json；必须注入真实 SEARCH_AUTH_KEY）
docker compose up -d --build

# 调用
curl http://127.0.0.1:18080/v1/tools/search \
  -H 'Authorization: Bearer sk-search' \
  -H 'Content-Type: application/json' \
  -d '{"query":"test","count":5}'
```

### 搜索主页

入口 `GET /`。`internal/gateway/web/index.html` 单文件，`go:embed` 进二进制；没有构建步骤，也不引用任何外部脚本、样式、字体或图片。

- **搜索**：首页大搜索框 + 推荐卡片，结果页常驻毛玻璃吸顶搜索框（带清空按钮）；`?q=` 可直接分享；按 `/` 聚焦搜索框，在输入框内按 `Esc` 退出焦点。摘要里高亮查询词（中文按词切分）。
- **结果工具条**（纯前端处理当前结果，**不会重新调用上游**）：默认 / 相关度 / 最新三种排序（切换后记住偏好），「只看优质」（评分 ≥ 1.5）筛选、按站点筛选、紧凑 / 宽松视图切换；筛选后为空时提供「清除筛选条件」一键恢复；每张卡片可一键复制链接。
- **键盘浏览**：结果页按 `j` / `k` 在结果间向下 / 向上移动并高亮当前卡片，`Esc` 取消选中。
- **不重复计费**：同一查询在途时的重复提交（连按回车、连点按钮）只发一次请求；浏览器前进 / 后退复用内存里的结果，不重新调用上游；新查询会中止尚未返回的旧请求。
- **状态**：加载骨架屏、空结果、各类错误（401 / 429 / 502 / 503 / 超时 / 断网）各有文案；可重试的才给「重试」，401 给「设置 API Key」，补上密钥后自动重搜一次。
- **访问密钥**：服务端配置了 `SEARCH_AUTH_KEY` 时，点右上角「API Key」填写；只存在本浏览器的 localStorage，随请求以 `Authorization: Bearer` 发送。
- **主题与适配**：默认跟随系统深浅色，可手动切换并记住；375 / 768 / 1440 三档布局，触屏下按钮与输入框的点击区域不小于 44px；支持键盘操作与读屏，尊重「减少动态效果」设置。
- **安全**：结果正文来自第三方搜索源，前端逐字段转义、链接只放行 `http(s)`。此外网关按页面内联脚本 / 样式的内容哈希下发 `Content-Security-Policy`（不含 `unsafe-inline`）：即使转义出现疏漏，被注入的脚本、事件属性、`style` 属性也不会生效，页面也无法向其他域名发请求；并禁止被其他站点内嵌。
- **传输**：gzip 压缩（约 80 KB → 约 24 KB）+ `ETag` 条件请求，页面未变化时只回 `304`。

反代注意：**不要在入口层改写主页的 HTML**（`sub_filter`、内容注入、HTML 压缩 / 混淆等）。内容一变，脚本哈希就对不上，浏览器会拒绝执行，页面会显示「页面脚本没有运行」的提示。只做透传即可；子路径部署（如 `/search/`）可以直接用，页面内的请求都是相对路径。

新增搜索来源时，在 `index.html` 的 `PROVIDER_NAMES` 里补一项中文显示名（不补也能用，统计条会显示来源的原始名）。

生产部署要点：

- 容器端口只绑 `127.0.0.1`，公网入口走 nginx 反代，二级域名 `*.1task.cn`。
- 运维面不暴露公网（本服务目前无面板端点，仅 `/health`）。
- 启用 fallback / all 前，至少验证两家 provider 的 key 与契约。

---

## 5. 项目结构

```
cmd/server/main.go          启动、配置校验、优雅关闭、HTTP server 超时
internal/api/types.go       北向契约（DeepSeek 兼容的请求/响应/错误结构）
internal/gateway/handler.go HTTP 层：鉴权、校验、总预算、错误脱敏映射
internal/gateway/homepage.go 搜索主页的响应：内容安全策略（按内联代码哈希生成）、gzip、ETag
internal/gateway/web/       搜索主页 index.html（内嵌）与其纯函数的单元断言 index.test.mjs
internal/core/engine.go     路由策略、去重聚合、评分排序、URL 归一化
internal/provider/          南向适配器 + 注册表 + HTTP 骨架 + 错误分类 + 归一化工具
internal/config/config.go   配置加载与集中校验
```

---

## 6. 验证

```bash
go test ./...     # 全部通过
go vet ./...      # 无告警
go build ./...    # 通过
node internal/gateway/web/index.test.mjs   # 主页脚本的纯函数断言；本机有 Node 18+ 时 go test 会顺带执行
```

测试覆盖：北向字段形状、鉴权、错误体 `param/code` 为 null、零 provider→503、all 全失败→502、错误脱敏不泄露上游原文、去重保留高分、URL 业务参数保留、原生 0 分不被提升、结构异常识别、合法空结果、非法日期、配置校验；主页的安全响应头与内容安全策略（含「页面必须能在自己的策略下运行」的静态检查）、gzip 协商、条件请求。

主页的浏览器行为（键盘与焦点、历史、主题、三档响应式、各类错误状态、内容安全策略兜底、子路径反代）不在 `go test` 范围内：本次改版用无头 Chrome 与 WebKit（Safari 内核）对假上游 + 真实网关跑过 307 项断言并全部通过。之后改动主页交互时需要在浏览器里重新验证。

---

## 7. 架构评审与后续

架构经独立 Codex **两轮**只读评审（结论：方向正确、可作为 MVP 基础，但不宜直接接生产流量）。评审提出的**正确性缺陷已全部修复**：

- 第一轮：H1 默认免鉴权 · H2 故障误判为零命中 · H3 协议异常误判成功 · H4 上游错误透传 · H5 跨域重定向凭据外传 · M1~M8 · L1。
- 第二轮回归：全量无效条目阻断 fallback（H3 残留）· 公开示例 key 可通过鉴权（H1 残留）· 实例名大小写碰撞串用凭据（M8 残留）· 完全同分不确定（M3 残留）· 空主机名链接（M6 残留）· `ref/source` 业务参数误删（M2 残留）· Jina 匿名模式被破坏（N2）· 响应体读取超时误映射（N3）· 写超时与检索预算冲突（N4）· Docker 容器监听回环导致端口映射失效（N1，已用 `config.docker.json` 修复）。
- L2（同类型多实例区分）当前默认七家各不同，暂不影响。

**尚未实现的生产化能力（按优先级，供后续迭代）**：

1. **最小可观测性**：request_id、逐 provider 状态/耗时/错误分类、成功率/零命中率/延迟分位数指标。当前仅有 `X-Search-Providers` 响应头。
2. **限流与熔断**：北向按调用方限流、全局在途上限、单 provider 并发限制、401/429/5xx 短期隔离与恢复。
3. **行为级字段兼容**：`ori_question` / `localization` 映射到支持的上游（DeepSeek 官方用它改善意图与本地化）。
4. **契约回归**：补齐 Brave / Serper / Exa / 秘塔 / Jina 五家的独立 mock 响应测试（当前仅博查、Tavily 有）。
5. **短时缓存与请求合并**：SERP 重复请求较多，进程内合并可降成本。
6. **评分校准**：用真实样本校准位置分与 1.5 优质阈值的关系。

**规划中的新数据源（2026-12-19 登记，尚未实现；已按官方文档核对能力边界）**：

| 拟用 type | 服务 | 目标数据源（用户原始设想） | 官方契约要点 | 核对结论 / 风险 |
|---|---|---|---|---|
| `yuanbao` | 元宝搜索（腾讯云 `wsa`，Action=`SearchPro`，Version=`2025-05-08`） | 公众号 | API Key 模式：`POST https://api.wsa.cloud.tencent.com/SearchPro`，`Authorization: Bearer <key>`；或腾讯云 AK/SK 签名 `wsa.tencentcloudapi.com`。入参 `Query` / `Cnt`（10~50，步进 10）/ `Mode`（0/1/2，旗舰版）/ `Site` / `Freshness` / `NeedContent`。出参 `Pages` 是**字符串数组，每个元素需二次 JSON 反序列化**；字段 title / url / date（`YYYY/MM/DD HH:MM:SS`）/ passage / content / site / score（0~1）/ favicon / authority_level（0~5，旗舰版）。通用版 ¥4/千次，旗舰版 ¥26/千次。 | **官方 FAQ 明确：因内容版权原因，B 端 API 暂不支持微信公众号内容**（仅 C 端 so.qq.com / 元宝 App 可检索公众号）。"腾讯优质内容生态"指腾讯新闻、搜狗百科、企鹅号。**以公众号为目标时元宝搜索 API 无法达成**，需另寻第三方公众号数据服务。另 `ParseDate` 目前不识别斜杠日期格式，适配时需补。 |
| `doubao` | 豆包搜索（火山引擎，原名「联网搜索 / 融合信息搜索」，SearchInfinity） | 抖音 + 头条 | API Key 模式：`POST https://open.feedcoopapi.com/search_api/web_search`，`Authorization: Bearer <key>`，`Action=WebSearch&Version=2025-01-01`；或 IAM AK/SK `mercury.volcengineapi.com`。入参 `Query` / `SearchType` / `Filter{NeedContent, NeedUrl}` / `EnableWaiting`。返回含 `Content`、`PublishTime`（ISO8601 带时区）、`AuthInfoLevel`（1 非常权威~4 一般不权威）及各类卡片。 | **"抖音"信源实为抖音百科词条 + 头条图文，不含抖音视频**（抖音视频仅在「联网问答 Agent」Pro 版提供）；Ark 联网内容插件口径：`sources` 可选 `toutiao`（头条图文）/ `douyin`（抖音百科）/ `moji`（墨迹天气）。计费（联网内容插件口径）：联网资源 ¥4/千次（每月前 20K 免费），头条/抖音资源各 ¥6/千次。若目标是抖音视频内容，需评估「联网问答 Agent」或抖音开放平台，而非豆包搜索 API。 |

**公众号数据源替代选型（2026-12-19 核对公开页面）**：

| 候选 | 能否「关键词→公众号文章」 | 接入与费用 | 结论 |
|---|---|---|---|
| **极致了数据**（dajiala.com） | 能。`POST /fbmain/monitor/v3/web_search`「搜一搜 实时搜全部(公众号文章)(可排序)」或「文章类目」；另有 `article_detail`（0.03 元/次）、`post_history` 历史发文（0.14 元/次，每页 10 次发文）、`article_info`（0.03 元/次） | 注册拿 API Key，POST JSON，**0.5 元/次**，最低 5 元起充；文档需登录后看 | **首选**：自助开通、按次计费、接入成本最低。但单价是博查（0.036 元/次）的约 14 倍，**只宜作为独立开关/低优先级来源**，不适合默认全量 `all` 或高频轮询；字段细节需注册后拿文档与真实样本确认 |
| **西瓜数据**开放平台 | 能，但仅**近 24h / 7d / 30d / 60d** 窗口。`POST openapi.xiguaji.com/v3/ArticleSearch/GetArticleListByKeyWord`（`Keyword` / `DayRangeType` / `PageSize`≤500 / `MinArticleId`，`ScrollId` 5 分钟滚动）；返回 Title/Content/Url/ReadNumber/LikeNumber/PublishTime/BizName/WechatId/LogoUrl | 价格不公开，需商务开通；滚动窗口而非 Top-N | **企业级备选**：契约最干净、带阅读点赞；**不适合全量历史检索**，接入前需确认价格与开通门槛 |
| 清博（gsdata.cn） | 能（`/pubsent/full-search/index`，`keywords_include` / `media_type` / 时间范围等） | OAuth/HMAC 或 `app_key`/`app_secret`，点数/合同制，无公开价 | 舆情/政务导向，个人开发者自助程度低；仅企业大项目考虑 |
| 新榜 | 原公众号抓取 API（`api.newrank.cn/api/sync/weixin/...`）**已于 2026-11~12 月下线**（额度归零、充值 404）；现仅「定制 API」需企业商务 | — | **不再考虑** |
| 博查 / 秘塔（已在册） | 非公众号专用，只能靠通用网页索引碰运气命中 `mp.weixin.qq.com` | 博查 0.036 元/次、秘塔约 0.03 元/次 | 仅作补充线索，不作为公众号数据源 |
| 海外按次 API（EveryInfra / DataXAPI / FeedMCP 等） | 能（JSON、按次，$0.008~$0.03/次量级） | 新服务商，主体/合规/发票与数据来源待核 | 价格低，可作比价备选；**上线前必须用已知文章标题回查抽样验证命中率** |

合规提示：第三方数据本质是微信搜一搜/搜狗结果的镜像，采购前应确认数据来源可说明性并在合同中写明；**不要自建搜狗微信抓取**（反爬严格、易封 IP，且有合规风险）。微信官方不提供「关键词搜全网公众号文章」API。

接入时按既有约定：一个 adapter 一个文件 + `init()` 注册 + `config.json` 增条目 + `.env.example` 增 `SEARCH_<NAME>_API_KEY` 占位，核心不改动；主页来源显示名（`index.html` 的 `PROVIDER_NAMES`）同步补两项。

### 公众号文章源 `wechat_mp`：吸收极致了数据的接口/服务形式，driver 可平替（2026-12-19 定稿设计，未实现）

**定调**：`type` 表达数据域（`wechat_mp` = 关键词→公众号文章），**供应商放在 `driver` 字段**。首个 driver 接 `jizhile`（极致了数据），后续用 `yuanbao_c`（元宝 C 端搜索，逆向接口）**平替**；切换只改配置里的 `driver`，北向契约、路由/去重/排序、主页均不动。

**1）吸收的接口形式（jizhile driver，已核对 Apifox 共享文档与实测转述）**

- 入口 `POST {base_url}/fbmain/monitor/v3/web_search`，JSON body；**API Key 放 body 的 `key` 字段**（不是 header），并带 `"verifycode": ""`。
- 请求参数：`mode`（1=全部/2=搜账号，文章检索用 1）、`keyword`、`search_type`=1（文章）、`sort_type`=2（按热度，其他枚举以文档为准）、`publish_time_type`=2（最近 7 天等）、`currentPage`、`offset`、`cookies_buffer`（回填上一页返回的 `cookies`）。**翻页是有状态游标**（`cookies`/`cookies_buffer`/`continueFlag`），不是纯 offset。
- 返回：`data[0].subBoxes[].items[]` 嵌套；搜账号时字段在 `jumpInfo`（`nickName` / `userName` 原始 id / `bizuin` / `aliasName` wxid / `headHDImgUrl` / `externalInfo` 认证主体）；文章 items 含 title / url / 公众号名 / 发布时间 / 阅读 / 点赞 / 在看 / 分享。顶层另有 `category`（tab 列表）。
- 错误码：`0` 成功；`103`/`104` 请求频繁（2 秒后重试）；`105` 文章被删、`106` 违规/封号、`107` 公众号迁移 → 该条丢弃，不拖垮整次请求。
- 降噪原则同秘塔：只取文章条目，`category`、下拉词、账号卡片一律丢弃。

**2）吸收的服务形式（网关侧策略）**

- 控制台注册发 key、**按次计费**：`web_search` 0.5 元/次、最低 5 元起充；`article_detail` 0.03 元/次、`article_info` 0.03 元/次、`post_history` 0.14 元/次。
- 上游支持 5 路并发；新文章被搜一搜索引约 10~30 分钟；官方提示请求可能 >30 秒需加大客户端超时 ⇒ **与全局 `timeout_ms` 8000 冲突**，落地时需 provider 级 `timeout_ms`（建议 20000~30000）。
- 网关策略：`enabled` 默认 false、`priority` 放最低（8）、**不进默认 `all`**；`count` 只取一页（一次调用一页）；`need_content` 才追加 `article_detail`（多花 0.03 元/次取正文）。

**3）内部统一 driver 契约 `WeChatArticle` → `api.SearchResult` 映射**

```go
type WeChatArticle struct { // driver 输出，jizhile / yuanbao_c 都一样
    Title, URL, Summary, Content     string
    Nickname, Avatar, Author         string // 公众号名、头像、作者
    PostTime                         string // RFC3339
    Read, Like, Look, Share          int    // 互动数据（元宝C端可能缺，缺省 0）
    Biz, GhID                        string
}
```
映射：`site_name=Nickname`、`site_icon=Avatar`、`date=PostTime`、`snippet=Truncate(Summary,120)`、`summary=Summary/正文摘要`、`content=need_content 时正文`、`authority=-1`、`rerank_score` 默认 `RankScore` 位置分（互动数据齐备后可再校准）。

**4）元宝 C 端平替 driver（`yuanbao_c`）约定**

- 实现同一个 `wechatDriver` 接口（输入 keyword/count/时间范围 → 输出 `[]WeChatArticle`），C 端请求/解析细节独立成文件，不污染主逻辑。
- 平替注意：C 端需要登录态/cookie（可复用本机自建 `minter-service` 过验证码）；有频率风控，必须限速；无 SLA，失败即交给 fallback。HTTP 复用 `httpclient.go`。
- 切换方式：`config.json` 同一条目改 `"driver": "yuanbao_c"`（+ 对应凭据环境变量），其余不动。

**5）落地改造清单（未做）**：`config.ProviderConfig` 增 `driver`、`timeout_ms`（`config.go` + `config_test`）；新增 `internal/provider/wechat_mp.go`（`wechatDriver` 接口 + `jizhile` driver + 预留 `yuanbao_c`）；`config.json` 加条目（`"name":"wechat_mp"`, enabled=false, priority 8）；`.env.example` 加 `SEARCH_WECHAT_MP_API_KEY=sk-change-me`；主页 `index.html` 的 `PROVIDER_NAMES` 加 `wechat_mp: '公众号'`；`README` §2 表加一行。

**验收边界**：七家 adapter 已按公开协议实现并有 mock 测试，但**未对七家真实 API 逐一联调**（密钥与网络所限）。秘塔响应包装、Jina JSON 顶层结构、各家条数上限等，需正式契约样本验证后再启用。
