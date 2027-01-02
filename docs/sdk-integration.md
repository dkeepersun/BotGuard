# SDK、仓库与接入方案

## 决策：一个开发仓库，独立发布

协议、服务端与各语言 SDK 放在同一开发仓库（monorepo）中维护，共享 `api/fixtures/` 测试向量并在同一 CI 流水线中做跨语言契约校验；各 SDK 按各自生态规范独立语义化版本发布。

| 目录 | 职责 | 发布渠道 | 包名 / 模块路径 |
|---|---|---|---|
| `packages/browser` | `<botguard-widget>` Web Component、20 种交互题型渲染（含 1-Tap 直觉题与多帧精灵动画）与 L4 原地二轮追问（`step_up`）、Web Worker `sha256-target-v1` / `argon2id-target-v1` 求解、环境与运动学信号采集 | npm / gateway `/sdk/v1/` | `@botguard/browser` |
| `packages/node` | 零运行时依赖的 Node.js / TypeScript 服务端 verify 客户端，以及同时支持 Express / Connect 与 Web Standard `Request` 的 `createGuard` | npm | `@botguard/node` |
| `packages/python` | 零第三方依赖的 Python（`>= 3.10`，含 `py.typed`）服务端 verify 客户端与 Web 框架无关的 `Guard` | 源码安装（暂未发布到 PyPI） | `botguard` |
| `packages/java` | 零第三方运行时依赖的 Java 17+（标准库 `java.net.http.HttpClient` + `javax.crypto`）服务端 verify 客户端与 `BotGuardGuard` 策略守卫 | Maven / GitHub Releases | `io.botguard:botguard-sdk`（包 `io.botguard.sdk`） |
| `packages/go` | 标准库 Go（`>= 1.22`）服务端 verify 客户端、`net/http` `Guard` 中间件，以及 `gin`、`go-zero` 独立适配子模块 | Go Modules | `github.com/dkeepersun/BotGuard/packages/go`（及 `/gin`、`/gozero`） |
| `packages/php` | 无框架依赖的 PHP（`>= 8.1`，仅需 `ext-curl`）verify 核心客户端与传输抽象 | Composer / Packagist | `botguard/php-sdk` |
| `packages/laravel` | Laravel 服务容器、配置发布、Facade 与隐式表单校验规则适配包 | Composer / Packagist | `botguard/laravel` |

浏览器包（`@botguard/browser`）与 Node.js 服务端包（`@botguard/node`）严格分离：浏览器包绝不携带服务端 `secret_key` 或 HMAC 签名代码，避免前端打包误引入服务端密钥。

## 包布局和版本

- **Go**：根目录 Go module 仅服务端；`packages/go/go.mod`、`packages/go/gin/go.mod`、`packages/go/gozero/go.mod` 独立，核心包零第三方依赖、不 import 服务端 `internal`。Go 子模块标签采用 `packages/go/vX.Y.Z` 格式，CI 在独立工作目录与多 Go 版本下分别执行测试。
- **npm（Browser 与 Node.js）**：根 `package.json` 管理子包，`packages/browser` 输出原生 ESM、类型声明、Worker 资源与兼容旧构建工具的打包产物；`packages/node` 输出零依赖 ESM（`.mjs`）与 TypeScript 声明（`.d.ts`），仅使用 `node:crypto`、`node:net` 和内置 `fetch`（Node.js `>= 18`）。两包均通过 `files` 白名单控制发布内容，CI 执行 `npm publish --dry-run` 校验归档。
- **Python**：`packages/python/pyproject.toml` 采用标准 `src/botguard` 布局，仅使用 Python 标准库（`hmac`、`hashlib`、`json`、`urllib.request`、`ipaddress`、`email.utils`、`secrets`、`dataclasses`），零第三方运行时依赖。
- **Java**：`packages/java/pom.xml` 采用标准 Maven 工程布局（`<maven.compiler.release>17</maven.compiler.release>`，零运行时 `<dependencies>`），仅使用 JDK 17+ 标准库（`java.net.http.HttpClient`、`javax.crypto.Mac`、`java.security.MessageDigest` 与内置 RFC 8259 JSON 编解码器、纯词法 IPv4/IPv6 校验器），标签采用 `java-vX.Y.Z` 格式独立发布。
- **PHP 与 Laravel**：`packages/php` 支持 PHP `>= 8.1`；`packages/laravel` 独立 `composer.json` 依赖 `botguard/php-sdk`，本地通过 Composer `path` 仓库联调，正式分发通过 subtree split 同步到只读发布仓库接入 Packagist。
- **版本与兼容**：每个包独立 SemVer；API `/v1` 新增字段（如风险原因码、`origin`、可选 `client_ip`、可选 `intent_hash`）保持向后兼容，旧 SDK 忽略未知字段，新 SDK 对旧网关缺失字段按默认值安全降级。

以上发布规则依据官方资料：[Go 多模块源码管理](https://go.dev/doc/modules/managing-source)、[npm workspaces](https://docs.npmjs.com/cli/v8/using-npm/workspaces/)、[npm publish](https://docs.npmjs.com/cli/commands/npm-publish/)、[Composer repositories](https://getcomposer.org/doc/05-repositories.md)、[Python Packaging User Guide](https://packaging.python.org/)。

## 接入约定与各 SDK 实现

7 款官方 SDK 均已实现并接入 CI 契约测试，完整可运行演示见 [`examples/demo`](../examples/demo/README.md)，管理后台「应用管理 → 接入代码」也会为每个应用直接生成填好 `endpoint` 与 `app_key` 的前端及各后端语言示例。

### 浏览器组件（`packages/browser`）

业务页引入 `<botguard-widget>`（通过 npm 或直接引用 gateway 托管的 `/sdk/v1/botguard.js`）并配置 `endpoint`、`app-key`、`action`；题型由服务端策略、安全等级（`standard` / `strict` / `fortress`）与实时风险决定（无感，或 20 种交互题型：滑块、无接缝三维旋转对齐、宽切缝推理拼图、曲线轨道滑块、文字点选、语序点选、图标点选、穿插丝带追踪、镜像辨别、图形点选、时钟读数、六宫格计数、2D 空间推理、格式塔与拓扑选格、3D 假影子立辨、高低频背景巨像跃出、V1 波纹圆环跃出、10 帧动态迷彩跃出、12 帧百叶窗狭缝透视、三维空间推理，以及无障碍备用），`0.7.0+` 组件按响应载荷形态自动分发渲染、支持 L4 `step_up: true` 原地无缝双轮异构追问，并在 Web Worker（或严格 CSP 主线程宏任务分片回退）中并行求解 `sha256-target-v1` 或高风险内存困难的 `argon2id-target-v1`，业务页代码无需随题型修改。从 gateway `/sdk/v1/` 加载时，组件还会用每小时轮换密钥自动生成 60 秒时间窗 + `challenge_id` 绑定的 `v2` 信号封套（`signals_sealed`）。验证通过后组件写入表单的 `botguard_token` 字段；有效期以相对时长 `expires_in` 为准（旧网关回退 `expires_at`），超时可取消，模块可在 SSR / Node / JSDOM 环境安全 import 且不会误触发浏览器环境异常信号。

### 服务端 SDK 统一结果分类

所有服务端 SDK（Go、Java、Node.js、Python、PHP、Laravel）均严格遵循 [`api/contract-v1.md`](../api/contract-v1.md) 的四类核验结果语义，并共用同一套跨语言契约用例 `api/fixtures/verify-outcomes-v1.json` 与业务意图票据向量 `api/fixtures/intent-ticket-v1.json`：

| 分类 | 判定 | 调用方处理 |
|---|---|---|
| Passed | HTTP 200 且 `success: true`，且响应中的 `app_key` / `action` 与请求一致 | 检查 `stepUp()`（及按需检查 `ipChanged()`），通过后继续本地业务幂等事务 |
| Rejected | HTTP 200 且 `success: false`（或本地判定 token 缺失/格式非法）；携带 `reason`，未知 `reason` 也归入此类 | 不执行副作用，提示终端用户重新验证 |
| CallerError | 除 429 外的 3xx/4xx（含 400/401/403/409 及不跟随的 3xx 重定向），或本地检测到 `app_key` / `action` / `request_id` / 非空 `client_ip` 格式错误 | 不执行副作用、不自动重试，记录错误并触发运维告警（代码或配置问题） |
| Unknown | 429、5xx、网络错误、超时，以及响应畸形（ProtocolError：超过 64 KiB、非 JSON、缺 `success`、缺 `reason`、或 `success: true` 但 `app_key` / `action` / `verified_at` 不符） | 不执行副作用；服务端可能已消费 token，只能用**原 `request_id`** 重新签名重试（429 与 ProtocolError 不自动重试）或提示稍后再试 |

- **Step-Up 二次验证**：通过结果携带 `challenge_kind`、`risk_level`、`risk_reasons`、`origin`。当 `challenge_kind === "fallback"`（`STEP_UP_FALLBACK`）、`risk_reasons` 含 `CAPACITY_DEGRADED`（`STEP_UP_DEGRADED`）或 `risk_level === "high"`（`STEP_UP_HIGH_RISK`）时，虽然 `passed` 为真，业务方必须追加短信验证码等二次验证（各语言 `Guard` 中间件默认直接拦截这三类）。
- **抗 AI 与网络特征原因码**：`risk_reasons` 可包含 `WORKER_MISMATCH`（Worker 与主线程环境不一致）、`CLIENT_HINTS_MISMATCH`（`Sec-CH-UA*` / `Sec-Fetch-Mode` 与 `User-Agent` 矛盾）、`TLS_UA_MISMATCH`（可信反向代理透传的 `X-BG-TLS-Fingerprint` 与浏览器 UA 矛盾）、`IDC_NETWORK`（可信反向代理 `X-BG-ASN-Class` 标记为机房/云服务器网络）、`UNSEALED_SIGNALS`（开启 `Risk.UnsealedSignalsScore` 时收到未封装明文信号）、`CHALLENGE_GRINDING`（连续弃答挑题）、`SESSION_MISMATCH`（签发与提交会话环境不一致或剥离信号封套）、`INTENT_HIGH_RATE` / `INTENT_RECENT_FAILURES`（单 `bgi1` 意图跨代理高频或连续失败）、`AGENT_REASONING_PAUSE`（多模态 Agent 推理死寂期后突发连击）、`DWELL_SUSPICIOUS`（触屏/点击按压驻留时长异常）、`CLICK_PATH_SUSPICIOUS`（点选/网格指针路径违反 Fitts 定律）、`CRITICAL_RISK`（极高危 L4 审计标记，`risk_level` 仍保持 `"high"` 三值兼容）、`IP_ALLOWLISTED`（命中应用 IP 白名单），以及网络变化原因码 `IP_CHANGED`（签发到解题换网段）、`EXACT_IP_CHANGED`（同 `/24` 或 `/48` 网段内切换了精确出口 IPv4 `/32` 或 IPv6 `/64`）与 `VERIFY_IP_CHANGED`（解题到业务核验跨网段）。
- **可选 `client_ip` 与精确出口 IP 锁定（`reject_exact_ip_change`）**：核验请求可附带业务服务器经可信代理解析出的真实访客 IP（`client_ip`）。未开启 `reject_exact_ip_change` 时，跨 `/24`（`/48`）变化在 `PASS` 的 `risk_reasons` 中追加 `VERIFY_IP_CHANGED`，同 `/24`（`/48`）内精确出口桶（`/32` 或 `/64`）变化追加 `EXACT_IP_CHANGED`（全部 6 款服务端 SDK 的 `IPChanged()` / `ipChanged()` / `isIpChanged()` 及 `RejectIPChange` 守卫均统一识别 `IP_CHANGED`、`EXACT_IP_CHANGED` 与 `VERIFY_IP_CHANGED`）；开启 `reject_exact_ip_change` 的高敏 action 则采用 fail-closed 原则，核验漏传 `client_ip` 或签发/解题/核验任一环节精确出口变化均直接返回 `200 Rejected`（`reason = "VERIFY_IP_CHANGED"`，不消耗原 token）。`client_ip` 未传或为空字符串时各 SDK 完全省略该 JSON 字段，保持与旧网关及 `api/fixtures/hmac-signature-v1.json` 字节级兼容；非空但格式非法（如带端口或非合法 IP 字面量）时在本地直接报 `CallerError`（`INVALID_REQUEST`）。

### 业务意图绑定（Intent Binding，`bgi1`）端到端接入

对转账、改密、指定手机号发短信或高价值下单等操作，可用 `signIntent` 将验证结果绑定到具体业务主体（如订单号或收款账号），防止攻击者将其他表单拿到的 token 移花接木：

1. **后端离线预签发 `bgi1` 票据**（原始 `subject` 仅做 SHA-256 摘要，PII 不发给浏览器或 gateway）：
   ```java
   // Java 17+ 示例（Go: client.SignIntent / Node: client.signIntent / Python: client.sign_intent / PHP: $client->signIntent）
   String intentTicket = client.signIntent("transfer", "order:20260001:to:62220000");
   ```
2. **前端组件携带 `intent` 发起挑战**：
   ```html
   <botguard-widget endpoint="https://captcha.example.com" app-key="app_xxx" action="transfer"
                    intent="bgi1.sec_xxx.1790000300.6b86b2...mac"></botguard-widget>
   ```
   经典脚本模式也可通过 `initBotGuard({ endpoint, appKey, action, intent })` 或组件实例 `widget.setIntent(ticket)` 动态更新。action 在后台开启「强制业务意图绑定」（`require_intent`）后，未携带有效 `bgi1` 票据的签发请求会被直接拒绝（`403 INTENT_REQUIRED` / `400 INTENT_INVALID`）。
3. **后端带 `intent` 核验 token**（双向绑定，篡改或漏传均返回 `Rejected`、`reason = "INTENT_MISMATCH"`；未传时各 SDK 自动省略 `"intent_hash"` JSON 字段以保持旧版兼容）：
   ```java
   VerifyResult res = client.verify(
       VerifyRequest.builder(token, "transfer")
           .clientIp(visitorIp)
           .intent("order:20260001:to:62220000") // 本地计算 SHA-256 后填入 intent_hash
           .build());
   if (!res.isPassed()) {
       // 含 INTENT_MISMATCH、TOKEN_EXPIRED、TOKEN_CONSUMED 等拒绝原因
   } else if (res.stepUp() != null) {
       // 追加二次认证
   }
   ```

### 各服务端语言要点

- **Node.js / TypeScript（`packages/node`，见其 [README](../packages/node/README.md)）**：`client.verify(req)`、`client.verifyToken(token, action, { requestId, clientIp, intent, intentHash })` 与离线签发 `client.signIntent(action, subject, { ttlSeconds })`（及 `hashIntent`），返回 `VerifyResult`（Passed / Rejected，含 `REASON_INTENT_MISMATCH`），对配置错误和未知结果分别抛出 `CallerError` 与 `UnknownResultError`（畸形响应或超 64 KiB 流抛出子类 `ProtocolError`）。固定 `redirect: 'manual'` 绝不跟随重定向；`secretKey` 保存在私有字段中，`util.inspect` / `JSON.stringify` 自动脱敏为 `[REDACTED]`。内置 `createGuard(client, action, { clientIpFrom, allowedOrigins, rejectIpChange, resolveIntent })` 同时适配 Express / Connect 中间件与 Next.js / Hono / Remix 的 Web Standard `Request`（使用 `request.clone()` 不消耗下游请求体）。
- **Python（`packages/python`，见其 [README](../packages/python/README.md)）**：`client.verify(req)`、`client.verify_token(token, action, request_id=..., client_ip=..., intent=..., intent_hash=...)` 与 `client.sign_intent(action, subject, ttl_seconds=300)`（及 `hash_intent`），返回不可变 `VerifyResult`（含 `step_up()` 与 `ip_changed()`），异常分层为 `CallerError`、`UnknownResultError` 及子类 `ProtocolError`。内置自定义 `HTTPRedirectHandler` 拦截一切 `3xx` 重定向，响应读取上限 `64 KiB`，`repr(client)` 自动隐藏 `secret_key`。`Guard(client, action, allowed_origins=..., reject_ip_change=..., resolve_intent=...)` 提供 `check()` 与 `check_request()`（仅从表单或 `X-BotGuard-Token` 请求头取值，绝不读取 URL 查询参数），适配 FastAPI、Flask 与 Django。
- **Java 17+（`packages/java`，见其 [README](../packages/java/README.md)）**：包 `io.botguard.sdk`，通过 `BotGuardClient.builder(endpoint, secretId, secretKey).appKey("app_xxx").build()` 构建线程安全客户端，提供 `verifyToken(token, action)`、`verify(VerifyRequest)`、`signIntent(action, subject)` / `signIntent(action, subject, Duration)` 与 `BotGuardClient.hashIntent(subject)`。返回 `VerifyResult`（`isPassed()`、`reason()`、`stepUp()`、`isIpChanged()`），对本地参数或 4xx 调用错误抛出 `BotGuardCallerException`，对 429 / 5xx / 网络超时 / 畸形响应抛出 `BotGuardUnavailableException`（502/503/504 重试时自动保持同一 `request_id` 与原始请求体并重新生成时间戳、nonce 与签名）。纯词法校验 `clientIp`（绝不触发 `InetAddress` DNS 解析），内置 `BotGuardGuard` 方便接入 Spring Boot `OncePerRequestFilter` 与 Jakarta Servlet。
- **Go（`packages/go`，见其 [README](../packages/go/README.md)）**：`client.Verify(ctx, VerifyRequest{AppKey, Token, Action, RequestID, ClientIP, Intent, IntentHash})`（及 `VerifyToken`、`VerifyTokenWithIP`、`client.SignIntent(action, subject, ttl)`、`HashIntent`）返回 `(*Result, error)`，CallerError 与 Unknown 分别为 `*CallerError`、`*UnknownError`（`Protocol == true` 表示协议畸形），`res.IPChanged()` 检查跨网段标记。仅依赖标准库，要求 Go `>= 1.22`。提供 `net/http` 中间件 `NewGuard(client, action)`（支持 `WithClientIP`、`WithAllowedOrigins`、`RejectIPChange`、`WithIntentExtractor`），以及独立模块的 `packages/go/gin` 和 `packages/go/gozero` 适配。
- **PHP（`packages/php`，见其 [README](../packages/php/README.md)）**：`Client::verify(VerifyRequest): VerifyResult`、`Client::verifyToken($token, $action, ...)` 与 `$client->signIntent($action, $subject, $ttlSeconds)` / `Client::hashIntent($subject)`，提供 `$result->stepUp()` 与 `$result->ipChanged()`，支持 `Reason::INTENT_MISMATCH`，异常分为 `CallerErrorException`、`UnknownResultException` 与子类 `ProtocolException`。构造参数标记 `#[\SensitiveParameter]` 且 `__debugInfo()` 脱敏 `secretKey`；响应体限 64 KiB，`Retry-After` 支持秒数与 HTTP-date。
- **Laravel（`packages/laravel`，见其 [README](../packages/laravel/README.md)）**：ServiceProvider 注入 PHP Client，支持 `BotGuard::signIntent(...)`、`config:cache`、`send_client_ip`（自动附带合法 `$request->ip()`）、`reject_ip_change`（开启时 `passes()` 与 `botguard:action` / `BotGuardToken` 验证规则自动拦截跨网段通过结果并记录日志）以及按表单字段绑定业务意图核验。同一请求内同一 `(token, action)` 结果自动去重缓存。

### 安装命令

```sh
# 前端浏览器组件
npm install @botguard/browser

# Node.js / TypeScript 后端
npm install @botguard/node

# Python 后端（暂未发布到 PyPI，从源码标签安装；不要直接 pip install botguard）
pip install "botguard @ git+https://github.com/dkeepersun/BotGuard.git@v0.10.0#subdirectory=packages/python"

# PHP / Laravel 后端
composer require botguard/php-sdk
composer require botguard/laravel

# Go 后端（按需安装框架适配子模块）
go get github.com/dkeepersun/BotGuard/packages/go
go get github.com/dkeepersun/BotGuard/packages/go/gin
go get github.com/dkeepersun/BotGuard/packages/go/gozero

# Java 17+ 后端（Maven pom.xml 依赖坐标：io.botguard:botguard-sdk:0.2.0）
mvn -f packages/java/pom.xml install
```

## 持续集成与发布校验

1. 服务端和全部 SDK 共用 `api/fixtures/hmac-signature-v1.json`、`api/fixtures/pow-sha256-target-v1.json`、`api/fixtures/pow-argon2id-target-v1.json`、`api/fixtures/intent-ticket-v1.json` 与 36 用例 `api/fixtures/verify-outcomes-v1.json`，确保请求签名、双算法 PoW、`bgi1` 业务意图绑定及四类核验结果（含 `INTENT_MISMATCH`、`VERIFY_IP_CHANGED` 拒绝、`EXACT_IP_CHANGED`、L4 `CRITICAL_RISK` Step-Up、跨网段、来源校验、畸形响应、重定向拦截与本地参数校验）在所有语言行为完全一致。
2. `make test-sdk` 与 GitHub Actions CI 覆盖根服务测试、Go SDK 多版本测试、Java 17/21 矩阵测试、Browser 组件（含 `sdkassets` 字节级同步检查）、Node.js SDK、Python SDK、PHP 多版本矩阵与 Laravel 测试。
3. 发布工作流分别管理服务端发布包（含 Ed25519 `checksums.txt.sig` 签名、deb/rpm 软件源与 Docker 镜像）、npm（`@botguard/browser`、`@botguard/node`）、PyPI（`botguard`）、Java JAR（`java-v*` 标签，携带 `--latest=false` 独立发布）与 Composer / Go 标签发布，详见 [`docs/release.md`](release.md)。
