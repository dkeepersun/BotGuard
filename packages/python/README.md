# botguard (Python SDK)

BotGuard 官方 Python 服务端核验 SDK：零第三方运行时依赖（仅使用 Python 标准库 `hmac`、`hashlib`、`json`、`urllib.request`、`ipaddress`、`email.utils`、`secrets`、`dataclasses`），实现 `BG1-HMAC-SHA256` 请求体签名、一次性 token 核验、Step-Up 二次验证判定，以及与 Web 框架无关的 `Guard` 守卫辅助类。

要求 Python `>= 3.10`（附带完整类型标注 `py.typed`）。前端组件见 [`@botguard/browser`](../browser/README.md)，协议细节见 [`api/contract-v1.md`](../../api/contract-v1.md)。

## 安装

暂未发布到 PyPI，请从本仓库的版本标签安装（需要本机有 `git`）：

```bash
pip install "botguard @ git+https://github.com/dkeepersun/BotGuard.git@v0.10.0#subdirectory=packages/python"
```

> 正式发布前不要直接运行 `pip install botguard`：PyPI 上的这个包名还不属于本项目，以后若出现同名包，可能是别人发布的。

## 快速开始

```python
import os
from botguard import CallerError, Client, UnknownResultError

client = Client(
    "https://captcha.example.com",
    os.environ["BOTGUARD_SECRET_ID"],
    os.environ["BOTGUARD_SECRET_KEY"],
    app_key="app_xxxxxxxx",
    timeout=3.0,
    retries=1,
)

try:
    # action 必须由服务端业务代码写死，切勿信任浏览器请求传入的 action。
    result = client.verify_token(
        request_form.get("botguard_token"),
        "login",
        client_ip=trusted_client_ip,  # 可选：传入经可信代理解析后的真实访客 IP
    )
except CallerError as err:
    # 密钥错误、时钟偏差、应用停用或参数格式错误：触发运维告警，不要当作用户验证失败
    raise
except UnknownResultError as err:
    # 429、5xx 或网络超时：服务端可能已消费 token，不能放行；可用同一 request_id 重试
    raise

if not result.passed:
    # 验证未通过（例如 TOKEN_EXPIRED、TOKEN_CONSUMED），提示用户重新验证
    ...
elif result.step_up() is not None:
    # STEP_UP_FALLBACK / STEP_UP_DEGRADED / STEP_UP_HIGH_RISK：
    # 要求短信验证码等二次验证后再放行
    ...
else:
    # 验证通过，继续执行业务事务
    ...
```

## 使用 `Guard` 统一策略校验（FastAPI / Flask / Django）

`Guard` 默认拦截三类需要二次验证（Step-Up）的通过结果，并支持来源白名单 `allowed_origins`、跨网段拦截 `reject_ip_change` 以及自动清洗 `host:port` / IPv6 地址格式：

```python
from botguard import Client, Guard, reject_response

client = Client(
    "https://captcha.example.com",
    secret_id,
    secret_key,
    app_key="app_xxxxxxxx",
)

login_guard = Guard(
    client,
    "login",
    allowed_origins=["https://shop.example.com", "https://*.example.org"],
    reject_ip_change=False,
)

# 直接校验 token + 访客 IP（适用于 FastAPI / Pydantic 模型）
result = login_guard.check(payload.botguard_token, client_ip=request.client.host)

# 或从请求对象 / 表单 / 请求头自动读取 botguard_token 或 X-BotGuard-Token（绝不读取 URL 查询参数）
result = login_guard.check_request(flask_or_django_request, client_ip=trusted_ip)
if not result.passed:
    status, body = reject_response(result)
```

## 安全细节

- **绝不跟随 HTTP 重定向**：内置自定义 `HTTPRedirectHandler` 拦截一切 `3xx` 响应并按 `CallerError` 处理，防止请求被重定向到不可信目标。
- **响应体大小上限**：最多读取 `64 KiB + 1` 字节，超限立即抛出 `ProtocolError`（不自动重试）。
- **幂等重试重签**：开启 `retries` 后，仅对网络故障或 `5xx` 自动重试（`429` 与 `ProtocolError` 不自动重试），每次重试重新生成时间戳与 nonce 签名，保持 `request_id` 与 JSON 字节不变。
- **密钥脱敏**：`repr(client)` 与 `str(client)` 中 `secret_key` 始终显示为 `'[REDACTED]'`。
- **`client_ip` 兼容**：`client_ip` 为 `None` 或 `""` 时从请求 JSON 中完全省略，与 `api/fixtures/hmac-signature-v1.json` 字节级一致。
- **业务意图绑定（`bgi1` / `intent_hash`）**：支持 `client.sign_intent(action, subject, ttl_seconds=300)` 离线预签发 `bgi1` 意图凭证，以及 `verify_token` / `verify` 的 `intent`（本地 `hash_intent` SHA-256 杂凑，原始 PII 不出业务服）与 `intent_hash` 关键字参数、`Guard(..., resolve_intent=...)` 回调；未传时完全省略 `intent_hash` 字段，意图不符时返回 `REASON_INTENT_MISMATCH`。

## 测试

```bash
PYTHONPATH=src python3 -B -m unittest discover -s tests
```
