# BotGuard Go SDK

业务服务器用它调用 BotGuard 的 `/v1/verify` 核验浏览器提交的 token，作用相当于易盾的 NECaptchaVerifier。要求 Go ≥ 1.22，核心包只用标准库。

| 模块 | 用途 | 安装 |
|---|---|---|
| `github.com/dkeepersun/BotGuard/packages/go` | 核心：`Client.Verify`、net/http 中间件 | `go get github.com/dkeepersun/BotGuard/packages/go` |
| `github.com/dkeepersun/BotGuard/packages/go/gin` | gin 中间件 | `go get github.com/dkeepersun/BotGuard/packages/go/gin` |
| `github.com/dkeepersun/BotGuard/packages/go/gozero` | go-zero 中间件 | `go get github.com/dkeepersun/BotGuard/packages/go/gozero` |

适配包是独立的模块，不用 gin / go-zero 的项目不会引入它们的依赖。包名分别是 `botguard`、`botguardgin`、`botguardgozero`（导入路径最后一段是 `go`，建议导入时写上别名）。

## 直接调用

```go
import botguard "github.com/dkeepersun/BotGuard/packages/go"

// secret_id / secret_key 来自 botguard-ctl secret create，只放在服务端配置里
client, err := botguard.New("https://botguard.example.com", secretID, secretKey,
	botguard.WithAppKey("app_xxx"), botguard.WithTimeout(3*time.Second))

// 先做普通字段校验，再核验；action 由当前接口写死，不能取自浏览器
res, err := client.VerifyToken(ctx, r.PostFormValue("botguard_token"), "login")
switch {
case err != nil:
	// *botguard.CallerError：密钥、时钟、应用配置、endpoint 写错等，告警，不要让用户重试
	// *botguard.UnknownError：429/5xx/网络错误/响应不符合契约，服务端可能已消费 token，不要放行
	return err
case !res.Passed:
	// 拒绝：token 无效、过期、已用过、不属于本应用或本 action。提示用户重新验证（res.Reason 是原因码）
	return errCaptchaFailed
case res.StepUp() != "":
	// 通过，但这类 token 机器人也容易拿到：必须再验一次（例如短信验证码），验过才放行。见下文「额外验证」
	return errNeedSMSCode
}
// 通过：继续执行登录 / 注册等业务
```

需要在结果未知时重试，请自己固定 request_id（由**服务端生成**并和当前用户绑定的值，例如已入库的订单号），用 `Verify`；若要同时检测跨网段提交（打码中继），可传入业务服务端解析好的访客 IP（`ClientIP`，或用一行式的 `VerifyTokenWithIP`）：

```go
res, err := client.Verify(ctx, botguard.VerifyRequest{
	AppKey: "app_xxx", Token: token, Action: "login", RequestID: orderID,
	ClientIP: clientIP, // 可选：为空时完全省略该字段
})
```

**request_id 不能直接用浏览器传来的值**（例如 `Idempotency-Key` 请求头）。同一个 token 配同一个 request_id 重复核验，10 分钟内都返回第一次的“通过”，这是给重试用的；如果 request_id 由客户端决定，攻击者固定它就能用一个 token 反复通过。业务是否已经执行过，要以自己的幂等记录为准。

区分两类错误用 `errors.As`，或者 `botguard.IsCallerError(err)` / `botguard.IsUnknown(err)`：

```go
var unknown *botguard.UnknownError
if errors.As(err, &unknown) && unknown.RetryAfter > 0 {
	w.Header().Set("Retry-After", strconv.Itoa(int(unknown.RetryAfter.Seconds())))
}
```

## 中间件

### net/http（chi、echo 等同样适用）

```go
guard := botguard.NewGuard(client, "login")
mux.Handle("POST /login", guard.Middleware(loginHandler))

func loginHandler(w http.ResponseWriter, r *http.Request) {
	res, _ := botguard.ResultFrom(r.Context()) // 能执行到这里说明已通过
	if res.RiskLevel == "high" { /* 可以追加短信验证 */ }
}
```

### gin

```go
import botguardgin "github.com/dkeepersun/BotGuard/packages/go/gin"

r.POST("/login", botguardgin.Protect(botguard.NewGuard(client, "login")), func(c *gin.Context) {
	res, _ := botguardgin.Result(c)
})
```

`botguardgin.OnReject`、`botguardgin.OnError` 可以换成自己的响应格式，例如 `c.JSON(400, ...)`。回调返回后 `Protect` 一定会中止后续处理器，回调里不需要、也不能靠自己调用 `c.Abort`；回调什么都没写时，返回默认的 403 / 500 / 503。

### go-zero

```go
import botguardgozero "github.com/dkeepersun/BotGuard/packages/go/gozero"

login := botguardgozero.Middleware(botguard.NewGuard(client, "login"))
server.AddRoutes(rest.WithMiddlewares([]rest.Middleware{login}, rest.Route{
	Method: http.MethodPost, Path: "/login", Handler: loginHandler,
}))
```

项目里用 `httpx.SetErrorHandlerCtx` 统一了错误格式时，加上 `botguardgozero.UseErrorHandler()`：拒绝以 `*botguardgozero.RejectedError` 交给 `httpx.ErrorCtx`，配置错误和未知结果以 `*botguard.CallerError` / `*botguard.UnknownError` 交给它。不用适配包也可以：`guard.HandlerFunc` 的类型就是 `rest.Middleware`。

### 中间件的默认行为

| 情况 | 响应 |
|---|---|
| 通过 | 放行，结果放进 request context（`botguard.ResultFrom`） |
| 拒绝 | 403 `{"code":"BOTGUARD_REJECTED","reason":"TOKEN_EXPIRED","message":"人机验证未通过，请重新验证"}` |
| 通过，但需要额外验证（见下文） | 403 `{"code":"BOTGUARD_STEP_UP","reason":"STEP_UP_FALLBACK","message":"需要进一步验证"}` |
| `CallerError` | 记录 error 日志，500 `{"code":"BOTGUARD_MISCONFIGURED",...}` |
| `UnknownError` | 记录 error 日志，503 `{"code":"BOTGUARD_UNAVAILABLE",...}`，有 Retry-After 时透传 |

- token 默认先读请求体里的表单字段 `botguard_token`，没有再读请求头 `X-BotGuard-Token`（用 fetch 提交时方便）。**不读 URL 查询参数**，以免 token 进入访问日志。JSON 请求体用 `botguard.WithTokenFrom` 自己取。
- 字段名不同用 `botguard.WithTokenField("captcha")`；request_id 默认每个请求新生成，要在重试时拿到同一结果，用 `botguard.WithRequestID` 返回服务端生成的值，不能返回客户端传来的值（原因见上文）。
- 一个请求的 token 只核验一次。中间件会消耗 token，所以放在普通字段校验、登录态检查之后，业务副作用之前。
- 日志默认写到 `slog.Default()`，可以用 `botguard.WithLogger` 换掉；`botguard.OnReject` / `botguard.OnError` 可以替换 net/http 中间件的响应。

### 额外验证（step-up）

有三类 token 网关判为通过，但拿到的成本对机器人很低。中间件（net/http、gin、go-zero）**默认把它们当作未通过**，原因码分别是：

| 原因码 | 情况 | 为什么 |
|---|---|---|
| `STEP_UP_FALLBACK` | 用户选了无障碍备用路径（`challenge_kind` 为 `fallback`） | 只有工作量证明，原生代码几十毫秒就能算完 |
| `STEP_UP_DEGRADED` | 网关图片题容量不足，降级为工作量证明（`risk_reasons` 含 `CAPACITY_DEGRADED`） | 同上；攻击者可以故意刷满配额触发降级 |
| `STEP_UP_HIGH_RISK` | 风险等级为 `high` | 解出了最难的题，但信号显示很可能是自动化 |

响应码是 `BOTGUARD_STEP_UP`，页面可以据此改为让用户做短信验证等额外检查，而不是再弹一次验证码。确实要放行时逐类打开：

```go
guard := botguard.NewGuard(client, "login",
	botguard.AllowFallback(),  // 例如业务自己会对这类请求追加短信验证
	botguard.AllowDegraded(),  // 宁可放宽也不想在配额被刷满时影响用户
	botguard.AllowHighRisk(),
)
```

`OnReject` 拿到的 `*Result` 保留了网关返回的题型、风险等级和原因码。直接调用 `client.Verify` 时不做这项判断，可以用 `res.StepUp()` 自己判断。

### 限定来源

应用在 gateway 里的允许来源用了通配（`https://*.example.com`）或 `*` 时，别的站点拿到的 token 也会通过。用 `WithAllowedOrigins` 列出自己的页面来源：

```go
guard := botguard.NewGuard(client, "login",
	botguard.WithAllowedOrigins("https://shop.example.com", "https://*.example.com"))
```

通配只匹配子域名，不含 `example.com` 本身，规则与 gateway 的允许来源一致。名单外的来源、以及旧版 gateway 不返回 `origin` 的 token，按 `ORIGIN_NOT_ALLOWED` 拒绝（403 `BOTGUARD_REJECTED`）。格式不是 `scheme://host[:port]` 或 `scheme://*.host[:port]` 时 `NewGuard` 直接 panic。gin、go-zero 适配同样生效。需要核心包 v0.3.0 及以上。
- `NewGuard` 在 app_key 缺失或 action 格式不对时直接 panic：这是启动时就该发现的配置错误。

### 跨网段中继检测（`WithClientIP` / `RejectIPChange`）

把业务服务器（在校验过可信代理之后）解析出的访客 IP 传给网关，网关会核对它与解题时的网段（IPv4 `/24`、IPv6 `/48`），不一致时在 `RiskReasons` 中标记 `VERIFY_IP_CHANGED`（签发与解题网段不一致为 `IP_CHANGED`）：

```go
guard := botguard.NewGuard(client, "login",
	botguard.WithClientIP(func(r *http.Request) string { return r.RemoteAddr }),
	botguard.RejectIPChange(), // 可选：将跨网段的通过结果按 VERIFY_IP_CHANGED 拦截（403 BOTGUARD_REJECTED）
)
```

- `WithClientIP` 会自动剥离 `host:port`（如 `r.RemoteAddr`）中的端口；返回空字符串或无法解析的内容时安全省略 `client_ip`，不会因脏请求头触发 `CallerError` 500。**切勿直接返回未经可信代理过滤的 `X-Forwarded-For`**。
- gin 适配包提供 `botguardgin.ClientIP()`，直接把按 `Engine.SetTrustedProxies` 解析出的 `c.ClientIP()` 传给 `Guard`：`botguardgin.Protect(guard, botguardgin.ClientIP())`。
- 移动用户可能在 Wi-Fi 与蜂窝网络之间切换，所以跨网段**默认不加入 `StepUp()`**；不开启 `RejectIPChange()` 时，处理器里也可以通过 `res.IPChanged()` 自行判断。

### 业务意图预签发绑定（`SignIntent` / `WithIntentExtractor`）

对转账、发短信、关键下单等接口，服务端可以在渲染页面或准备业务动作前，离线预签发一张 `bgi1` 意图凭证交给前端 `<botguard-widget intent="...">`，并在 `/v1/verify` 时校验同一个业务主体（账号、手机号、订单金额摘要），防止“解 A 题提 B 单”的跨主体代答中继。原始敏感信息在本地经 `HashIntent`（SHA-256）杂凑后仅发送 `intent_hash`，不会离开业务服务器：

```go
// 1. 离线预签发 bgi1 凭证（默认推荐 botguard.DefaultIntentTTL = 5*time.Minute，范围 1s–24h）
ticket, err := client.SignIntent("transfer", "order:20260001:amount:9900", botguard.DefaultIntentTTL)

// 2. 直接核验（也可传预计算好的 VerifyRequest.IntentHash；两者为空时完全省略 intent_hash 字段）
res, err := client.VerifyTokenWithIntent(ctx, token, "transfer", "order:20260001:amount:9900")
// 若凭证绑定的意图与核验意图不一致，网关返回 Passed=false, Reason=botguard.ReasonIntentMismatch ("INTENT_MISMATCH")

// 3. 中间件自动提取业务主体（net/http、botguardgin.WithIntentExtractor、botguardgozero.WithIntentExtractor 均支持）
guard := botguard.NewGuard(client, "login",
	botguard.WithIntentExtractor(func(r *http.Request) string {
		if u := r.PostFormValue("username"); u != "" {
			return "user:" + u
		}
		return ""
	}),
)
```

## 本地校验

发请求前 SDK 先在本地检查格式（与网关规则一致），不合格的不发网络请求：

| 字段 | 规则 | 不合格时 |
|---|---|---|
| token | 只含 `[A-Za-z0-9._-]`，1–256 字节 | 返回拒绝，`Reason` 为 `TOKEN_INVALID`（与网关一致） |
| action | `[a-z0-9_]`，1–32 字符 | `*CallerError`，`Code` 为 `INVALID_REQUEST`，`Status` 为 0 |
| app_key | `[A-Za-z0-9_-]`，8–64 字符 | 同上 |
| request_id | `[A-Za-z0-9_-]`，1–64 字符 | 同上 |
| client_ip（可选） | 为空（不发送），或不含端口的合法 IPv4 / IPv6 地址（≤ 64 字符） | 同上 |
| intent / intent_hash（可选，二选一） | `Intent` 为 1–512 字节合法 UTF-8（不裁剪空白）；`IntentHash` 为 64 位小写十六进制 SHA-256；同时传入非空值或超长时本地拦截 | 同上 |

## 错误分类与重试

| 情况 | 结果 | 自动重试（`WithRetries`） |
|---|---|---|
| 200 且符合契约 | `*Result`（`Passed` 为 true 或 false） | — |
| 除 429 外的 3xx、4xx（含 404/405/413/415、重定向） | `*CallerError`，保留 `Status` 和响应体里的 `Code` | 否 |
| 429 | `*UnknownError`，`RetryAfter` 取自 Retry-After | 否 |
| 5xx、网络错误、超时 | `*UnknownError` | 是 |
| 响应体超过 64 KiB、200 但格式不符、通过结果的 app_key/action 与请求不符、其他意外状态码 | `*UnknownError`，`Protocol` 为 true | 否 |

- 重试每次都重新签名（新时间戳、新 nonce），request_id 和请求体保持不变，所以拿到的是幂等结果，不会重复消费 token。默认不重试。
- 不跟随重定向：3xx 说明 endpoint 配错了。
- 超时默认 3 秒，`WithTimeout` 为 0 或负数时取默认值，小于 50 ms 按 50 ms 算；`ctx` 上的截止时间同样生效。`WithHTTPClient` 可以换传输层（代理、TLS），超时和不跟随重定向依然保留。
- `Retry-After` 支持秒数和 HTTP-date 两种写法。

## 风险信息

通过时，`Result` 还带有这个 token 是怎么拿到的：

```go
res.ChallengeKind // invisible / slider / click_text / click_shape / fallback ...（旧版 gateway 为空）
res.RiskLevel     // low / medium / high
res.RiskReasons   // 例如 [NO_SIGNALS WORKER_MISMATCH CLIENT_HINTS_MISMATCH TLS_UA_MISMATCH UNSEALED_SIGNALS VERIFY_IP_CHANGED]
res.Origin        // 签发 token 的页面来源，如 https://shop.example.com；应用允许来源用了通配或 * 时，在这里核对自己的域名（旧版 gateway 为空）
res.IPChanged()   // Passed 且 RiskReasons 含 VERIFY_IP_CHANGED、EXACT_IP_CHANGED 或 IP_CHANGED 时为 true
```

这些字段不改变“通过”这一结论，只供业务方二次决策，例如高风险时追加短信验证。

## 密钥保护

`Client` 实现了 `String()` / `GoString()`，用 `%v`、`%+v`、`%#v` 打印时 secret_key 显示为 `[REDACTED]`。

## 开发与测试

```sh
cd packages/go
go test ./... ./gin/... ./gozero/...
```

`go.work` 把三个模块放在同一个工作区：适配包 `require` 的是核心包已发布的版本，工作区里的 `replace` 让它们在发布前用本目录的代码。用户 `go get` 时不会读到 `go.work`。签名用例 `testdata/hmac-signature-v1.json` 是 `api/fixtures` 的副本（模块压缩包不含模块目录以外的文件），测试会检查两者一致。

发布见 `docs/release.md`「Go SDK」。
