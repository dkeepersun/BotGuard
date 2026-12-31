# SDK、仓库与接入方案

## 决策：一个开发仓库，独立发布

协议、服务端与各语言 SDK 放在同一开发仓库（monorepo）中维护，共享 `api/fixtures/` 测试向量并在同一 CI 流水线中做跨语言契约校验；各 SDK 按各自生态规范独立语义化版本发布。

| 目录 | 职责 | 发布渠道 | 包名 / 模块路径 |
|---|---|---|---|
| `packages/browser` | `<botguard-widget>` Web Component、11 种交互题型渲染、Web Worker `sha256-target-v1` / `argon2id-target-v1` 求解、环境与交互信号采集 | npm / gateway `/sdk/v1/` | `@botguard/browser` |
| `packages/node` | 零运行时依赖的 Node.js / TypeScript 服务端 verify 客户端，以及同时支持 Express / Connect 与 Web Standard `Request` 的 `createGuard` | npm | `@botguard/node` |
| `packages/python` | 零第三方依赖的 Python（`>= 3.10`，含 `py.typed`）服务端 verify 客户端与 Web 框架无关的 `Guard` | PyPI | `botguard` |
| `packages/go` | 标准库 Go（`>= 1.22`）服务端 verify 客户端、`net/http` `Guard` 中间件，以及 `gin`、`go-zero` 独立适配子模块 | Go Modules | `github.com/dkeepersun/BotGuard/packages/go`（及 `/gin`、`/gozero`） |
| `packages/php` | 无框架依赖的 PHP（`>= 8.1`，仅需 `ext-curl`）verify 核心客户端与传输抽象 | Composer / Packagist | `botguard/php-sdk` |
| `packages/laravel` | Laravel 服务容器、配置发布、Facade 与隐式表单校验规则适配包 | Composer / Packagist | `botguard/laravel` |

浏览器包（`@botguard/browser`）与 Node.js 服务端包（`@botguard/node`）严格分离：浏览器包绝不携带服务端 `secret_key` 或 HMAC 签名代码，避免前端打包误引入服务端密钥。

## 包布局和版本

- **Go**：根目录 Go module 仅服务端；`packages/go/go.mod`、`packages/go/gin/go.mod`、`packages/go/gozero/go.mod` 独立，核心包零第三方依赖、不 import 服务端 `internal`。Go 子模块标签采用 `packages/go/vX.Y.Z` 格式，CI 在独立工作目录与多 Go 版本下分别执行测试。
- **npm（Browser 与 Node.js）**：根 `package.json` 管理子包，`packages/browser` 输出原生 ESM、类型声明、Worker 资源与兼容旧构建工具的打包产物；`packages/node` 输出零依赖 ESM（`.mjs`）与 TypeScript 声明（`.d.ts`），仅使用 `node:crypto`、`node:net` 和内置 `fetch`（Node.js `>= 18`）。两包均通过 `files` 白名单控制发布内容，CI 执行 `npm publish --dry-run` 校验归档。
- **Python**：`packages/python/pyproject.toml` 采用标准 `src/botguard` 布局，仅使用 Python 标准库（`hmac`、`hashlib`、`json`、`urllib.request`、`ipaddress`、`email.utils`、`secrets`、`dataclasses`），零第三方运行时依赖。
- **PHP 与 Laravel**：`packages/php` 支持 PHP `>= 8.1`；`packages/laravel` 独立 `composer.json` 依赖 `botguard/php-sdk`，本地通过 Composer `path` 仓库联调，正式分发通过 subtree split 同步到只读发布仓库接入 Packagist。
- **版本与兼容**：每个包独立 SemVer；API `/v1` 新增字段（如风险原因码、`origin`、可选 `client_ip`）保持向后兼容，旧 SDK 忽略未知字段，新 SDK 对旧网关缺失字段按默认值安全降级。

以上发布规则依据官方资料：[Go 多模块源码管理](https://go.dev/doc/modules/managing-source)、[npm workspaces](https://docs.npmjs.com/cli/v8/using-npm/workspaces/)、[npm publish](https://docs.npmjs.com/cli/commands/npm-publish/)、[Composer repositories](https://getcomposer.org/doc/05-repositories.md)、[Python Packaging User Guide](https://packaging.python.org/)。

## 接入约定与各 SDK 实现

6 款官方 SDK 均已实现并接入 CI 契约测试，完整可运行演示见 [`examples/demo`](../examples/demo/README.md)，管理后台「应用管理 → 接入代码」也会为每个应用直接生成填好 `endpoint` 与 `app_key` 的前端及各后端语言示例。

### 浏览器组件（`packages/browser`）

业务页引入 `<botguard-widget>`（通过 npm 或直接引用 gateway 托管的 `/sdk/v1/botguard.js`）并配置 `endpoint`、`app-key`、`action`；题型由服务端策略与实时风险决定（无感、滑块、旋转对齐、推理拼图、文字点选、语序点选、图标点选、镜像辨别、图形点选、时钟读数、九宫格计数、空间推理，或无障碍备用），组件自动渲染并在 Web Worker 中并行求解 `sha256-target-v1` 或高风险内存困难的 `argon2id-target-v1`，业务页代码无需随题型修改。从 gateway `/sdk/v1/` 加载时，组件还会用每小时轮换密钥自动封装信号（`signals_sealed`）。验证通过后组件写入表单的 `botguard_token` 字段；有效期以相对时长 `expires_in` 为准（旧网关回退 `expires_at`），超时可取消，模块可在 SSR / Node / JSDOM 环境安全 import 且不会误触发浏览器环境异常信号。

### 服务端 SDK 统一结果分类

所有服务端 SDK（Go、Node.js、Python、PHP、Laravel）均严格遵循 [`api/contract-v1.md`](../api/contract-v1.md) 的四类核验结果语义，并共用同一套跨语言契约用例 `api/fixtures/verify-outcomes-v1.json`：

| 分类 | 判定 | 调用方处理 |
|---|---|---|
| Passed | HTTP 200 且 `success: true`，且响应中的 `app_key` / `action` 与请求一致 | 检查 `stepUp()`（及按需检查 `ipChanged()`），通过后继续本地业务幂等事务 |
| Rejected | HTTP 200 且 `success: false`（或本地判定 token 缺失/格式非法）；携带 `reason`，未知 `reason` 也归入此类 | 不执行副作用，提示终端用户重新验证 |
| CallerError | 除 429 外的 3xx/4xx（含 400/401/403/409 及不跟随的 3xx 重定向），或本地检测到 `app_key` / `action` / `request_id` / 非空 `client_ip` 格式错误 | 不执行副作用、不自动重试，记录错误并触发运维告警（代码或配置问题） |
| Unknown | 429、5xx、网络错误、超时，以及响应畸形（ProtocolError：超过 64 KiB、非 JSON、缺 `success`、缺 `reason`、或 `success: true` 但 `app_key` / `action` / `verified_at` 不符） | 不执行副作用；服务端可能已消费 token，只能用**原 `request_id`** 重新签名重试（429 与 ProtocolError 不自动重试）或提示稍后再试 |

- **Step-Up 二次验证**：通过结果携带 `challenge_kind`、`risk_level`、`risk_reasons`、`origin`。当 `challenge_kind === "fallback"`（`STEP_UP_FALLBACK`）、`risk_reasons` 含 `CAPACITY_DEGRADED`（`STEP_UP_DEGRADED`）或 `risk_level === "high"`（`STEP_UP_HIGH_RISK`）时，虽然 `passed` 为真，业务方必须追加短信验证码等二次验证（各语言 `Guard` 中间件默认直接拦截这三类）。
- **抗 AI 与网络特征原因码**：`risk_reasons` 可包含 `WORKER_MISMATCH`（Worker 与主线程环境不一致）、`CLIENT_HINTS_MISMATCH`（`Sec-CH-UA*` / `Sec-Fetch-Mode` 与 `User-Agent` 矛盾）、`TLS_UA_MISMATCH`（可信反向代理透传的 `X-BG-TLS-Fingerprint` 与浏览器 UA 矛盾）、`UNSEALED_SIGNALS`（开启 `Risk.UnsealedSignalsScore` 时收到未封装明文信号）、`CLICK_PATH_SUSPICIOUS`（点选/网格指针路径异常）、`IP_ALLOWLISTED`（命中应用 IP 白名单），以及跨网段原因码 `IP_CHANGED`（签发到解题换网段）与 `VERIFY_IP_CHANGED`（解题到业务核验换网段）。
- **可选 `client_ip`**：核验请求可附带业务服务器经可信代理解析出的真实访客 IP（`client_ip`），gateway 比对其网段（IPv4 `/24`、IPv6 `/48`）与解题网段，不一致时在 `risk_reasons` 中加入 `VERIFY_IP_CHANGED`。`client_ip` 未传或为空字符串时各 SDK 完全省略该 JSON 字段，保持与旧网关及 `api/fixtures/hmac-signature-v1.json` 字节级兼容；非空但格式非法（如带端口或非合法 IP 字面量）时在本地直接报 `CallerError`（`INVALID_REQUEST`）。各语言 `Guard` 均在提取访客 IP 时清洗或跳过无法解析的地址，并提供显式开关拦截跨网段代答。

### 各服务端语言要点

- **Node.js / TypeScript（`packages/node`，见其 [README](../packages/node/README.md)）**：`client.verify(req)` 与 `client.verifyToken(token, action, { requestId, clientIp })` 返回 `VerifyResult`（Passed / Rejected），对配置错误和未知结果分别抛出 `CallerError` 与 `UnknownResultError`（畸形响应或超 64 KiB 流抛出子类 `ProtocolError`）。固定 `redirect: 'manual'` 绝不跟随重定向；`secretKey` 保存在私有字段中，`util.inspect` / `JSON.stringify` 自动脱敏为 `[REDACTED]`。内置 `createGuard(client, action, { clientIpFrom, allowedOrigins, rejectIpChange })` 同时适配 Express / Connect 中间件与 Next.js / Hono / Remix 的 Web Standard `Request`（使用 `request.clone()` 不消耗下游请求体）。
- **Python（`packages/python`，见其 [README](../packages/python/README.md)）**：`client.verify(req)` 与 `client.verify_token(token, action, request_id=..., client_ip=...)` 返回不可变 `VerifyResult`（含 `step_up()` 与 `ip_changed()`），异常分层为 `CallerError`、`UnknownResultError` 及子类 `ProtocolError`。内置自定义 `HTTPRedirectHandler` 拦截一切 `3xx` 重定向，响应读取上限 `64 KiB`，`repr(client)` 自动隐藏 `secret_key`。`Guard(client, action, allowed_origins=..., reject_ip_change=...)` 提供 `check()` 与 `check_request()`（仅从表单或 `X-BotGuard-Token` 请求头取值，绝不读取 URL 查询参数），适配 FastAPI、Flask 与 Django。
- **Go（`packages/go`，见其 [README](../packages/go/README.md)）**：`client.Verify(ctx, VerifyRequest{AppKey, Token, Action, RequestID, ClientIP})`（及 `VerifyToken` / `VerifyTokenWithIP`）返回 `(*Result, error)`，CallerError 与 Unknown 分别为 `*CallerError`、`*UnknownError`（`Protocol == true` 表示协议畸形），`res.IPChanged()` 检查跨网段标记。仅依赖标准库，要求 Go `>= 1.22`。提供 `net/http` 中间件 `NewGuard(client, action)`（支持 `WithClientIP`、`WithAllowedOrigins`、`RejectIPChange`），以及独立模块的 `packages/go/gin`（`botguardgin.ClientIP()`）和 `packages/go/gozero` 适配。
- **PHP（`packages/php`，见其 [README](../packages/php/README.md)）**：`Client::verify(VerifyRequest): VerifyResult` 与 `Client::verifyToken($token, $action, $requestId, $clientIp)`，提供 `$result->stepUp()` 与 `$result->ipChanged()`，异常分为 `CallerErrorException`、`UnknownResultException` 与子类 `ProtocolException`。构造参数标记 `#[\SensitiveParameter]` 且 `__debugInfo()` 脱敏 `secretKey`；响应体限 64 KiB，`Retry-After` 支持秒数与 HTTP-date。
- **Laravel（`packages/laravel`，见其 [README](../packages/laravel/README.md)）**：ServiceProvider 注入 PHP Client，支持 `config:cache`、`send_client_ip`（自动附带合法 `$request->ip()`）与 `reject_ip_change`（开启时 `passes()` 与 `botguard:action` / `BotGuardToken` 验证规则自动拦截跨网段通过结果并记录日志）。同一请求内同一 `(token, action)` 结果自动去重缓存。

### 安装命令

```sh
# 前端浏览器组件
npm install @botguard/browser

# Node.js / TypeScript 后端
npm install @botguard/node

# Python 后端
pip install botguard

# PHP / Laravel 后端
composer require botguard/php-sdk
composer require botguard/laravel

# Go 后端（按需安装框架适配子模块）
go get github.com/dkeepersun/BotGuard/packages/go
go get github.com/dkeepersun/BotGuard/packages/go/gin
go get github.com/dkeepersun/BotGuard/packages/go/gozero
```

## 持续集成与发布校验

1. 服务端和全部 SDK 共用 `api/fixtures/hmac-signature-v1.json`、`api/fixtures/pow-sha256-target-v1.json`、`api/fixtures/pow-argon2id-target-v1.json` 与 `api/fixtures/verify-outcomes-v1.json`，确保签名、双算法 PoW 和四类核验结果（含 Step-Up、跨网段、来源校验、畸形响应、重定向拦截与本地参数校验）在所有语言行为完全一致。
2. `make test-sdk` 与 GitHub Actions CI 覆盖根服务测试、Go SDK 多版本测试、Browser 组件（含 `sdkassets` 字节级同步检查）、Node.js SDK、Python SDK、PHP 多版本矩阵与 Laravel 测试。
3. 发布工作流分别管理服务端发布包（含 Ed25519 `checksums.txt.sig` 签名、deb/rpm 软件源与 Docker 镜像）、npm（`@botguard/browser`、`@botguard/node`）、PyPI（`botguard`）与 Composer / Go 标签发布，详见 [`docs/release.md`](release.md)。
