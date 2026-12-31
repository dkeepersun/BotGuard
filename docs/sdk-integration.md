# SDK、仓库与接入方案

## 决策：一个开发仓库，独立发布

不需要一开始建多个独立开发项目。协议、服务与 SDK 的变更放在一个 PR 中，统一 fixtures 和兼容测试；发布版本独立。拆仓只有在团队权限、独立交付节奏或对外开源边界确有需要时再做。

| 包 | 职责 | 发布渠道 | 提议名字（未注册） |
|---|---|---|---|
| browser | Web Component、挑战请求、Worker 求解、token 回调、reset/destroy | npm | `@botguard/browser` |
| go | 服务端 HTTP verify、context/超时、四类类型化结果 | Go Modules | `github.com/dkeepersun/BotGuard/packages/go` |
| php | 无 Laravel 依赖的 verify 核心；PSR-18/17 传输抽象 | Composer | `botguard/php-sdk` |
| laravel | 配置、服务容器、Facade、Rule/中间件适配 PHP 核心 | Composer | `botguard/laravel` |

浏览器包不能携带服务端 secret。npm 是 JavaScript 生态分发方式，不能代替 Go Modules 或 Composer。若将来需要 Node.js 服务端 SDK，可新增 `packages/node`，与浏览器 package 分开，避免 secret/API 误用；当前不增加。

## 包布局和版本

- 根目录 Go module 仅服务端；`packages/go/go.mod` 独立，无 go-zero/Redis/MySQL 依赖，只用标准库 HTTP。共享 DTO 通过契约生成/fixtures 对齐，不 import 服务端 internal。
- Go 子模块标签用 `packages/go/v0.1.0`，v2 需要符合 Go major module path 规则。CI 分别测试根和子 module，不依赖本地 replace 隐藏发布错误。
- npm 用根 private workspace + 子包 `package.json`，TypeScript 输出 ESM、声明文件、Worker 资源和可选独立浏览器构建；`files` 明确白名单，包测试检查密钥/服务端代码未打包。
- PHP core 建议 PHP >=8.2 为初始候选；Laravel 支持矩阵在实施时按用户项目锁定并用 CI 验证，不未经测试宣称兼容所有版本。
- Laravel adapter 单独 composer.json，依赖已发布 core 范围；本地使用 Composer `path` repositories 联调。
- Composer 正式分发采用自动 subtree split 到只读发布镜像 `botguard-php-sdk` 和 `botguard-laravel`，使 composer.json 位于镜像仓库根目录；接入 Packagist 或私有 Composer 仓库。开发只改 monorepo，镜像禁手工修改。
- 另一选择是受控 Composer dist 仓库，归档根包含 composer.json；对当前规模，镜像更直观。不把 monorepo 子目录 URL 当成 Packagist 原生子包注册方案。
- 每个包独立 SemVer；API `/v1` 加字段保持向后兼容，删除/改语义走新版本。记录每个包兼容的服务端范围，发布前测试当前和上一个兼容服务版本。

以上发布规则依据官方资料：[Go 多模块源码管理](https://go.dev/doc/modules/managing-source)、[npm workspaces](https://docs.npmjs.com/cli/v8/using-npm/workspaces/)、[npm publish](https://docs.npmjs.com/cli/commands/npm-publish/)、[Composer repositories](https://getcomposer.org/doc/05-repositories.md)。

## 首批接入约定

浏览器组件、PHP SDK 和 Laravel 适配包已实现，并于 2026-10-22 发布 0.1.0（MIT，发布流程见 `docs/release.md`）。可运行示例见 `examples/demo`。Go SDK（含 gin、go-zero 适配）已实现，见 `packages/go/README.md`，尚未打标签发布。

浏览器（`packages/browser`，已实现）：业务页引入 `<botguard-widget>` 并配置 endpoint/app-key/action；题型由服务端决定（无感 / 滑块 / 文字点选 / 图形点选 / 无障碍备用），组件自动处理，业务页不需要改；组件拿到 token 后交给业务表单的 `botguard_token` 字段。token 到期、业务拒绝、页面 reset 后清理；有效期以 solve 响应的相对时长 `expires_in` 为准（旧 gateway 退回 `expires_at`），不受客户端时钟偏差影响。Worker 不能冻结主线程；超时可取消，每轮验证只停止自己的 Worker 和定时器。`verify()` 必定有结果（成功、出错，或以 `CANCELLED` / `TOO_MANY_FAILURES` reject），并发调用共享同一个 Promise。`bindTo` 绑定表单内按钮时在表单 `submit` 事件拦截（覆盖回车和其他提交按钮），只提交一次。模块可在 SSR 环境 import。不能只隐藏提交按钮作为防护。

服务端 SDK 统一结果分类（判定规则以 `api/contract-v1.md` 的“verify 结果语义”为准，各语言共用同一组 fixtures）：

| 分类 | 判定 | 调用方处理 |
|---|---|---|
| Passed | HTTP 200 且 `success: true`，且响应中的 app_key/action 与请求一致 | 继续本地业务幂等事务 |
| Rejected | HTTP 200 且 `success: false`；携带 reason，未知 reason 也归入此类 | 不执行副作用，提示终端用户重新验证 |
| CallerError | 400/401/403/409；携带 code | 不执行副作用、不重试，记录并告警（代码或配置问题） |
| Unknown | 429、5xx、网络错误、超时，以及响应畸形：非 JSON、缺 `success`、`success: true` 但 app_key/action 与请求不符 | 不执行副作用；服务端可能已消费 token，只能用原 request_id 重试或提示稍后再试 |

- 只有 Passed 允许继续业务。SDK 不把 Rejected 表示成异常，也不把 CallerError/Unknown 表示成普通拒绝，避免业务把配置故障当成“用户没过验证”静默吞掉。
- 响应畸形属于 Unknown 的一个子类型（ProtocolError），SDK 应单独记录以便排查，但重试语义与 Unknown 相同。
- 429 的 `Retry-After` 透传给调用方。
- 通过结果携带 `challenge_kind`、`risk_level`、`risk_reasons`（可能缺失，按空处理）。它们不改变“通过”这一结论；fallback、容量降级和高风险三类，业务方必须追加验证（如短信），判断规则见 `api/contract-v1.md` 的“需要再验一次”。`risk_reasons` 还包含抗 AI/自动化检测码（`WORKER_MISMATCH`、`CLIENT_HINTS_MISMATCH`、`TLS_UA_MISMATCH`、`UNSEALED_SIGNALS`）以及跨网段原因码（`IP_CHANGED`、`VERIFY_IP_CHANGED`）。
- 可选 `client_ip`：核验请求可附带业务服务器解析出的访客 IP（`client_ip`），网关比对其网段（IPv4 `/24`、IPv6 `/48`）与解题网段，不一致时在 `risk_reasons` 中加入 `VERIFY_IP_CHANGED`。未提供或为空时 SDK 完全省略该字段以保持签名与旧网关兼容；非空但格式非法时在本地按 `CallerError`（`INVALID_REQUEST`）拦截。由于手机用户可能切换 Wi-Fi/蜂窝网，跨网段默认不改变三类 `StepUp()` 行为，各 SDK 提供显式判断与拦截选项。

Go（`packages/go`，已实现，见其 README）：`client.Verify(ctx, VerifyRequest{AppKey, Token, Action, RequestID, ClientIP})`（以及便捷方法 `VerifyToken` / `VerifyTokenWithIP`）返回 `(*Result, error)`：Passed 与 Rejected 通过 `Result` 返回，`error == nil`；CallerError 与 Unknown 分别为 `*CallerError`、`*UnknownError`，可用 `errors.As` 区分，ProtocolError 是 `UnknownError.Protocol == true`。`res.IPChanged()` 判断通过结果是否含 `VERIFY_IP_CHANGED` 或 `IP_CHANGED`。创建 client 时注入 endpoint、secret_id/secret_key、超时；每次请求（含重试）都重新签名；固定超时上限（默认 3 秒，下限 50 ms）、不跟随重定向、响应体上限 64 KiB。本地校验与 PHP SDK 相同。默认不自动重试；`WithRetries(n)` 只对网络错误和 5xx 用原 request_id 重新签名重试。只依赖标准库，要求 Go ≥ 1.22。另有 net/http 中间件 `NewGuard(client, action).Middleware`（支持 `WithClientIP` 提取并规范化访客 IP、无法解析时安全省略，以及 `RejectIPChange` 拦截跨网段通过结果），以及独立模块的 gin（`packages/go/gin`，提供 `botguardgin.ClientIP()` 转发 `c.ClientIP()`）和 go-zero（`packages/go/gozero`）适配，默认拒绝为 403、配置错误为 500、未知为 503，后两者写 error 日志。

PHP（`packages/php`，已实现，见其 README）：`Client::verify(VerifyRequest): VerifyResult`（以及 `Client::verifyToken($token, $action, $requestId, $clientIp)`），按 BG1-HMAC-SHA256 签名，传输可注入，可选按原 request_id 重新签名重试（只重试网络错误和 5xx）。Passed 与 Rejected 通过 `VerifyResult` 返回（`$result->ipChanged()` 检查 `VERIFY_IP_CHANGED` / `IP_CHANGED`）；CallerError 与 Unknown 抛出不同的异常类型（ProtocolError 为 Unknown 异常的子类，SDK 不自动重试）。发请求前按网关规则本地校验：token 不是 `[A-Za-z0-9._-]`、1–256 字节的字符串时直接返回 Rejected（`TOKEN_INVALID`），不发请求；app_key/action/request_id 或非空 client_ip 格式不对抛 CallerError（`INVALID_REQUEST`）。除 429 外的 3xx/4xx 一律为 CallerError；响应体超过 64 KiB 为 ProtocolError 并保留状态码；`Retry-After` 支持秒数和 HTTP-date。超时为空、0 或负数时取默认值，并有 50 ms 下限，不会出现不限时。secret_key 由业务服务器配置注入，不进入 Blade/JavaScript/HTML；参数标记 `#[\SensitiveParameter]`，`Client` 的调试输出不含 secret_key。

Laravel（`packages/laravel`，已实现，见其 README）：ServiceProvider 注入 PHP client，发布配置，支持 config cache；只在配置读取 env。支持 `send_client_ip`（开启且 `$request->ip()` 为合法 IP 时自动随 verify 发送 `client_ip`）和 `reject_ip_change`（开启时 `passes()` 与验证规则将 `$result->ipChanged()` 判为未通过并记录 info 日志）。默认推荐 controller/service 显式验证，便于控制消费时机。Validation Rule（`botguard:action` 与 `BotGuardToken`）是隐式规则，字段缺失、为空或 null 时同样判为失败；规则一执行就消耗 token，而 Laravel 在其他字段失败后仍会继续校验其余字段，所以应先校验普通字段、通过后再单独校验 botguard，或在同一校验器中把它放最后并使用 `stopOnFirstFailure()`。同一请求内同一 token 与 action 最多核验一次。`request_id` 与业务幂等键由服务端建立稳定映射。`passes()` 与 Validation Rule 是“失败即关闭”的布尔接口：Rejected 为验证失败；CallerError（含未配置 `NOT_CONFIGURED`）与 Unknown 同样返回 false，但会写 error 日志，便于与“用户没通过”区分。需要区分各类结果（例如对 Unknown 返回 503）时用 `verify()`，它对 CallerError 与 Unknown 抛出异常。未配置不影响应用启动和页面渲染。

安装命令（0.1.0 已发布）：
```sh
npm install @botguard/browser
composer require botguard/php-sdk
# Laravel 项目安装适配包，会一并装上 php-sdk：
composer require botguard/laravel
```
Go SDK 已实现，尚未发布；发布后的安装命令：
```sh
go get github.com/dkeepersun/BotGuard/packages/go
go get github.com/dkeepersun/BotGuard/packages/go/gin     # gin 项目
go get github.com/dkeepersun/BotGuard/packages/go/gozero  # go-zero 项目
```

## 发布流水线计划

1. 服务端和 SDK 共用签名用例 `api/fixtures/hmac-signature-v1.json`、PoW 用例 `api/fixtures/pow-sha256-target-v1.json`，以及 Passed / Rejected（含未知 reason）/ CallerError / Unknown（含畸形响应）四类 fixtures；CI 不启动或访问用户现有业务库。
2. 执行根 Go 测试、Go SDK 独立测试、browser build/test、PHP 单测、Laravel 兼容矩阵。
3. npm pack 检查归档；Go 从干净消费者 module 安装 tag；Composer 从镜像 tag 或 dist 归档安装；示例项目冒烟。
4. 生成 changelog 与兼容表，再发布所选包。发布账户、仓库创建、推送和 npm/Packagist 发布需后续明确执行指令，本次未操作。
