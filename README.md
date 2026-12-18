# search-aggregator

搜索聚合 API。北向**完全兼容 DeepSeek 官方 Search API**，南向把多家搜索服务归一化到统一契约。首期只做**链接检索（SERP）**，不做答案生成与正文 Reader。

任何 DeepSeek search 客户端只需把 base_url 指向本服务，即可无改造接入。

内置搜索主页：服务启动后访问 `GET /` 即可使用——搜索框、来源标记、分数与去重后的聚合结果，直接调用 `/v1/tools/search`。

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
```

测试覆盖：北向字段形状、鉴权、错误体 `param/code` 为 null、零 provider→503、all 全失败→502、错误脱敏不泄露上游原文、去重保留高分、URL 业务参数保留、原生 0 分不被提升、结构异常识别、合法空结果、非法日期、配置校验。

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

**验收边界**：七家 adapter 已按公开协议实现并有 mock 测试，但**未对七家真实 API 逐一联调**（密钥与网络所限）。秘塔响应包装、Jina JSON 顶层结构、各家条数上限等，需正式契约样本验证后再启用。
