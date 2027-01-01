# @botguard/node

BotGuard 官方 Node.js / TypeScript 服务端核验 SDK：零运行时依赖（仅使用 `node:crypto`、`node:net` 与内置 `fetch`），实现 `BG1-HMAC-SHA256` 请求体签名、一次性 token 核验、Step-Up 二次验证判定，以及同时支持 Web Standard `Request`（Next.js、Remix、Hono、Cloudflare）和 Express / Connect 的路由守卫 `createGuard`。

要求 Node.js `>= 18.0.0`。前端组件见 [`@botguard/browser`](../browser/README.md)，协议细节见 [`api/contract-v1.md`](../../api/contract-v1.md)。

## 安装

```bash
npm install @botguard/node
```

## 快速开始

```js
import { Client, CallerError, UnknownResultError } from '@botguard/node';

const client = new Client(
  'https://captcha.example.com',
  process.env.BOTGUARD_SECRET_ID,
  process.env.BOTGUARD_SECRET_KEY,
  {
    appKey: 'app_xxxxxxxx',
    timeout: 3000,
    retries: 1,
  },
);

try {
  // action 必须由服务端接口写死，不要信任前端传来的 action。
  const result = await client.verifyToken(req.body.botguard_token, 'login', {
    clientIp: req.ip, // 可选：传入已解析过可信代理的真实访客 IP
  });

  if (!result.passed) {
    // 验证未通过（例如 TOKEN_EXPIRED、TOKEN_CONSUMED），提示用户重新验证
    return res.status(403).json({ reason: result.reason });
  }

  const stepUp = result.stepUp();
  if (stepUp !== null) {
    // STEP_UP_FALLBACK / STEP_UP_DEGRADED / STEP_UP_HIGH_RISK：
    // 凭证有效但获取成本较低或风险较高，要求短信验证码等二次验证后再放行
    return res.status(403).json({ code: 'BOTGUARD_STEP_UP', reason: stepUp });
  }

  // 验证通过，继续执行业务事务
} catch (err) {
  if (err instanceof CallerError) {
    // 密钥错误、时钟偏差、应用停用、参数格式错误：记录告警，不要提示“用户验证失败”
  } else if (err instanceof UnknownResultError) {
    // 429、5xx 或网络超时：服务端可能已消费 token，不能放行，可用同一 requestId 重试
  }
}
```

## 路由中间件 `createGuard`

`createGuard` 默认拦截三类需要二次验证（Step-Up）的通过结果，并支持来源白名单 `allowedOrigins` 与跨网段拦截 `rejectIpChange`。同一个守卫既可以作为 Express / Connect 中间件使用，也可以在 Next.js / Hono / Remix 中直接传入 Web Standard `Request` 调用（内部使用 `request.clone()`，不会消耗下游要读取的请求体）：

### Express / Connect

```js
import express from 'express';
import { Client, createGuard } from '@botguard/node';

const app = express();
app.use(express.urlencoded({ extended: false }));
app.use(express.json());

const client = new Client(
  process.env.BOTGUARD_ENDPOINT,
  process.env.BOTGUARD_SECRET_ID,
  process.env.BOTGUARD_SECRET_KEY,
  { appKey: process.env.BOTGUARD_APP_KEY },
);

const loginGuard = createGuard(client, 'login', {
  clientIpFrom: (req) => req.ip, // 仅在配置好 app.set('trust proxy', ...) 后使用
  allowedOrigins: ['https://shop.example.com', 'https://*.example.org'],
  rejectIpChange: false,
});

app.post('/login', loginGuard, (req, res) => {
  // 通过核验的结果挂载在 req.botguard 与 res.locals.botguard
  res.json({ ok: true, riskLevel: req.botguard.riskLevel });
});
```

### Next.js App Router / Hono / Remix（Web Standard `Request`）

```ts
import { Client, createGuard, rejectResponse } from '@botguard/node';

const client = new Client(
  process.env.BOTGUARD_ENDPOINT!,
  process.env.BOTGUARD_SECRET_ID!,
  process.env.BOTGUARD_SECRET_KEY!,
  { appKey: process.env.BOTGUARD_APP_KEY! },
);

const loginGuard = createGuard(client, 'login');

export async function POST(request: Request) {
  const result = await loginGuard(request);
  if (!result.passed) {
    const reply = rejectResponse(result);
    return Response.json(reply.body, { status: reply.status });
  }
  const body = await request.json(); // 请求体仍可正常读取
  return Response.json({ ok: true, user: body.username });
}
```

## 安全细节

- **不跟随 HTTP 重定向**：所有请求固定 `redirect: 'manual'`，`3xx` 直接按 `CallerError` 处理，防止请求头或负载被重定向泄漏。
- **响应大小上限**：响应流超过 `64 KiB` 立即取消读取并抛出 `ProtocolError`（不自动重试）。
- **幂等重试重签**：开启 `retries` 后，仅对网络故障或 `5xx` 自动重试（`429` 与 `ProtocolError` 不自动重试），每次重试使用新时间戳和新 nonce 重新签名，保持 `request_id` 与 JSON 字节完全一致。
- **密钥脱敏**：`secretKey` 保存在私有字段中，`util.inspect`、`JSON.stringify` 与 `toString` 均输出 `[REDACTED]`。
- **`client_ip` 兼容**：`clientIp` 为空、未传或 `null` 时从请求 JSON 中完全省略，与 `api/fixtures/hmac-signature-v1.json` 保持字节级兼容。
- **业务意图绑定（`bgi1` / `intent_hash`）**：支持 `client.signIntent(action, subject, { ttlSeconds })` 离线预签发 `bgi1` 意图凭证，以及 `verifyToken` / `verify` 的 `intent`（本地 `hashIntent` SHA-256 杂凑，原始 PII 不出业务服）与 `intentHash` 选项、`createGuard` 的 `resolveIntent` 回调；未传时完全省略 `intent_hash` 字段，意图不符时返回 `REASON_INTENT_MISMATCH`。

## 测试

```bash
node --test test/*.test.mjs
```
