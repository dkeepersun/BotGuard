# io.botguard:botguard-sdk (Java 17+ SDK)

BotGuard 官方 Java 服务端核验与业务意图预签发 SDK：**零第三方运行时依赖**（仅使用 JDK 17 标准库 `java.net.http.HttpClient`、`javax.crypto.Mac`、`java.security.MessageDigest`、`java.security.SecureRandom`、`java.time`），完整实现：

- `BG1-HMAC-SHA256` 请求体签名与幂等重试自动重签
- 一次性验证码凭证（`POST /v1/verify`）核验与 Step-Up 二次验证分级判定
- `bgi1` 离线业务意图绑定凭证预签发（`signIntent` / `hashIntent`，原始业务标识仅在业务服务端本地做 SHA-256 摘要，PII 不出域）
- 纯词法级 IPv4 / IPv6 字面量校验（绝不触发 `InetAddress` DNS 解析阻塞）
- 与 Web 框架解耦的统一策略守卫 `BotGuardGuard`（可直接接入普通 Java 应用、Spring Boot 3+ `OncePerRequestFilter` 与 Jakarta Servlet `Filter`）

要求 **Java >= 17**。前端组件见 [`@botguard/browser`](../browser/README.md)，线协议契约见 [`api/contract-v1.md`](../../api/contract-v1.md)。

## 安装

### Maven

```xml
<dependency>
  <groupId>io.botguard</groupId>
  <artifactId>botguard-sdk</artifactId>
  <version>0.2.0</version>
</dependency>
```

### Gradle (Kotlin DSL)

```kotlin
implementation("io.botguard:botguard-sdk:0.2.0")
```

## 快速开始（Plain Java）

```java
import io.botguard.sdk.BotGuardCallerException;
import io.botguard.sdk.BotGuardClient;
import io.botguard.sdk.BotGuardUnavailableException;
import io.botguard.sdk.VerifyRequest;
import io.botguard.sdk.VerifyResult;
import java.time.Duration;

BotGuardClient client = BotGuardClient.builder(
        "https://captcha.example.com",
        System.getenv("BOTGUARD_SECRET_ID"),
        System.getenv("BOTGUARD_SECRET_KEY")) // 密钥仅存放在业务服务端，切勿暴露给浏览器
    .appKey("app_xxxxxxxx")
    .timeout(Duration.ofSeconds(3))
    .maxRetries(1)
    .build();

try {
    // action 必须由业务后端接口写死，切勿信任前端请求传入的 action。
    VerifyResult result = client.verify(
        VerifyRequest.builder(submittedToken, "login")
            .clientIp(trustedClientIp) // 可选：仅传入经可信反向代理解析后的真实访客 IP
            .requestId(businessOperationId) // 可选：省略或为空时自动生成 UUID v4
            .build()
    );

    if (!result.isPassed()) {
        // 验证未通过（如 TOKEN_EXPIRED、TOKEN_CONSUMED、INTENT_MISMATCH），提示用户重新完成验证
        return;
    }

    String stepUp = result.stepUp();
    if (stepUp != null) {
        // STEP_UP_FALLBACK / STEP_UP_DEGRADED / STEP_UP_HIGH_RISK：
        // 凭证有效但获取成本较低或环境风险偏高，要求短信验证码等二次验证后再放行
        return;
    }

    // 验证通过，继续执行业务副作用
} catch (BotGuardCallerException callerErr) {
    // 密钥配置错误、服务器时钟偏差超 ±300 秒、应用停用或调用参数格式错误（不自动重试）：
    // 记录运维告警，切勿提示“用户验证失败”
} catch (BotGuardUnavailableException unavailableErr) {
    // 429 限流、5xx 网关故障或网络超时：网关可能已消费该 token，严禁放行；
    // 可按 unavailableErr.retryAfterSeconds() 使用相同 requestId 重试，或提示稍后再试
}
```

如果只需要最简一行核验（自动使用 `BotGuardClient` 上配置的默认 `appKey` 并生成随机 UUID v4 `request_id`）：

```java
VerifyResult res = client.verifyToken(submittedToken, "login");
```

## 业务意图预签发绑定（`bgi1` Intent Ticket）

对于转账、改密、领券、下单等高敏操作，业务后端可在渲染页面或初始化接口时离线签发绑定具体业务主体（如订单号、目标账号）的 `bgi1` 意图票据传给前端组件，并在 `/v1/verify` 时核对同一业务主体，彻底阻止跨账户/跨订单的“代答中继”：

```java
// 1. 服务端渲染或预检接口：离线签发 bgi1 票据（默认有效期 300 秒，范围 1..86400 秒）
String intentSubject = "transfer:to=acct_98765:amount=500.00";
String intentTicket = client.signIntent("transfer", intentSubject, Duration.ofMinutes(5));
// 将 intentTicket 下发给前端 initBotGuard({ ..., action: 'transfer', intent: intentTicket })

// 2. 提交业务请求时：传入原始 intentSubject（SDK 在本地计算 SHA-256 intent_hash，明文不出域）
VerifyResult res = client.verify(
    VerifyRequest.builder(submittedToken, "transfer")
        .clientIp(trustedClientIp)
        .intent(intentSubject)
        .build()
);
if (!res.isPassed()) {
    // 若前端篡改或替换了其他业务主体的 token，res.reason() 返回 Reasons.INTENT_MISMATCH
}
```

## Spring Boot 3+ 集成（`OncePerRequestFilter`）

`BotGuardGuard` 默认拦截三类需要二次验证（Step-Up）的通过结果，并支持来源白名单 `allowedOrigins`（精确来源、`scheme://*.domain[:port]` 多级子域名通配、`*`）、跨网段切换拦截 `rejectIpChange`，以及自动剥离 `host:port` / `[IPv6]:port` 的安全访客地址归一化：

```java
package com.example.security;

import io.botguard.sdk.BotGuardClient;
import io.botguard.sdk.BotGuardGuard;
import io.botguard.sdk.GuardDecision;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.List;
import org.springframework.web.filter.OncePerRequestFilter;

public final class BotGuardLoginFilter extends OncePerRequestFilter {

    public static final String VERIFY_RESULT_ATTR = "botguard.verifyResult";

    private final BotGuardGuard loginGuard;

    public BotGuardLoginFilter(BotGuardClient client) {
        this.loginGuard = BotGuardGuard.builder(client, "login")
                .allowedOrigins(List.of("https://shop.example.com", "https://*.shop.example.com"))
                .rejectIpChange(false)
                .build();
    }

    @Override
    protected boolean shouldNotFilter(HttpServletRequest request) {
        return !("POST".equalsIgnoreCase(request.getMethod())
                && "/api/login".equals(request.getServletPath()));
    }

    @Override
    protected void doFilterInternal(
            HttpServletRequest request,
            HttpServletResponse response,
            FilterChain filterChain) throws ServletException, IOException {
        // 仅从 POST 表单或 X-BotGuard-Token 请求头读取凭证，绝不读取 URL Query 参数
        String token = request.getParameter(BotGuardGuard.DEFAULT_TOKEN_FIELD);
        if (token == null || token.isEmpty()) {
            token = request.getHeader(BotGuardGuard.TOKEN_HEADER);
        }

        // 若接口开启了 bgi1 意图绑定，可作为第 3 个参数传入：
        // loginGuard.check(token, request.getRemoteAddr(), request.getParameter("username"))
        GuardDecision decision = loginGuard.check(token, request.getRemoteAddr());
        if (!decision.isAllowed()) {
            if (decision.retryAfterSeconds() != null) {
                response.setHeader("Retry-After", decision.retryAfterSeconds().toString());
            }
            response.setStatus(decision.status());
            response.setCharacterEncoding(StandardCharsets.UTF_8.name());
            response.setContentType("application/json; charset=utf-8");
            response.getWriter().write(decision.toJsonBody());
            return;
        }

        request.setAttribute(VERIFY_RESULT_ATTR, decision.verifyResult());
        filterChain.doFilter(request, response);
    }
}
```

## Jakarta Servlet 集成（`jakarta.servlet.Filter`）

在标准 Tomcat / Jetty / Undertow 等 Jakarta Servlet 容器中可直接实现 `jakarta.servlet.http.HttpFilter`：

```java
package com.example.web;

import io.botguard.sdk.BotGuardClient;
import io.botguard.sdk.BotGuardGuard;
import io.botguard.sdk.GuardDecision;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpFilter;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.io.IOException;
import java.nio.charset.StandardCharsets;

public final class BotGuardServletFilter extends HttpFilter {

    private transient BotGuardGuard guard;

    @Override
    public void init() {
        BotGuardClient client = BotGuardClient.builder(
                System.getenv("BOTGUARD_ENDPOINT"),
                System.getenv("BOTGUARD_SECRET_ID"),
                System.getenv("BOTGUARD_SECRET_KEY"))
            .appKey(System.getenv("BOTGUARD_APP_KEY"))
            .build();
        this.guard = BotGuardGuard.builder(client, "register")
                .allowFallback(false)
                .allowDegraded(false)
                .allowHighRisk(false)
                .build();
    }

    @Override
    protected void doFilter(
            HttpServletRequest req,
            HttpServletResponse res,
            FilterChain chain) throws IOException, ServletException {
        if (!"POST".equalsIgnoreCase(req.getMethod())) {
            chain.doFilter(req, res);
            return;
        }
        String token = req.getParameter(BotGuardGuard.DEFAULT_TOKEN_FIELD);
        if (token == null || token.isEmpty()) {
            token = req.getHeader(BotGuardGuard.TOKEN_HEADER);
        }

        GuardDecision decision = guard.check(token, req.getRemoteAddr());
        if (!decision.isAllowed()) {
            if (decision.retryAfterSeconds() != null) {
                res.setHeader("Retry-After", decision.retryAfterSeconds().toString());
            }
            res.setStatus(decision.status());
            res.setCharacterEncoding(StandardCharsets.UTF_8.name());
            res.setContentType("application/json; charset=utf-8");
            res.getWriter().write(decision.toJsonBody());
            return;
        }
        chain.doFilter(req, res);
    }
}
```

## 离线单元测试（自定义 `Transport`）

业务代码做单元测试时无需启动真实网络端口，可直接注入函数式接口 `Transport`、`Clock` 与 `nonceSupplier`：

```java
BotGuardClient mockClient = BotGuardClient.builder("https://captcha.example.com", "sid_test1", "secret")
    .appKey("app_test1234")
    .transport(req -> TransportResponse.of(
        200,
        "{\"code\":\"OK\",\"data\":{\"success\":true,\"app_key\":\"app_test1234\","
            + "\"action\":\"login\",\"verified_at\":1790000030}}"))
    .build();
```

## 安全与契约细节

- **不跟随 HTTP 重定向**：默认 `HttpClient` 强制 `HttpClient.Redirect.NEVER`，`3xx` 直接按 `BotGuardCallerException` 处理，防止签名头或负载被重定向泄漏。
- **响应流大小硬上限**：最多读取 `64 KiB + 1` 字节，超限立即关闭流并抛出不可重试的协议级 `BotGuardUnavailableException`（`isProtocol() == true`）。
- **幂等重试自动重签**：`maxRetries`（默认 `1`，范围 `0..3`）仅在 `5xx` 或网络/超时异常时触发重试，`4xx`、`429` 及畸形 `200` 协议错误绝不重试；每次重试保持相同的 `request_id` 与 JSON 字节，同时生成全新的 `X-BG-Timestamp`、`X-BG-Nonce` 与 `X-BG-Signature`。
- **零 DNS 泄漏的词法 IP 校验**：`clientIp` 采用纯词法级 IPv4/IPv6 校验器，拒绝域名、端口、方括号、CIDR 与 `%zone`，绝不调用 `InetAddress.getByName`。
- **向后兼容序列化**：当 `clientIp` 或 `intent`/`intentHash` 未设置时，对应字段从请求 JSON 中完全省略，与 `api/fixtures/hmac-signature-v1.json` 保持字节级兼容。
- **密钥脱敏**：`client.toString()` 始终将 `secretKey` 输出为 `[REDACTED]`。

## 本地测试与构建

无需安装 Maven 即可通过内置 POSIX 脚本编译（`javac -Xlint:all -Werror --release 17`）并运行跨语言契约测试：

```bash
BOTGUARD_REQUIRE_JAVA=1 ./packages/java/test.sh
```

使用 Maven 打包 JAR 与 `-sources.jar`：

```bash
mvn -B -f packages/java/pom.xml package
```
