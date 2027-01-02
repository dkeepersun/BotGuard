# BotGuard Laravel 适配包

在 Laravel 里用 BotGuard，写法对应 yihuipay 现在的 `yidun_captcha()->verify()`。支持 Laravel 9–13、PHP ≥ 8.1，依赖 `botguard/php-sdk`。

## 安装

```sh
composer require botguard/laravel
php artisan vendor:publish --tag=botguard-config   # 可选，生成 config/botguard.php
```

ServiceProvider 和 `BotGuard` Facade 会被 Laravel 自动发现。在 `.env` 中配置：

```dotenv
BOTGUARD_ENDPOINT=https://botguard.example.com          # 服务端调用 verify 的地址
BOTGUARD_PUBLIC_ENDPOINT=https://botguard.example.com   # 浏览器加载组件的地址（通常相同）
BOTGUARD_APP_KEY=app_xxx                                # botguard-ctl app create
BOTGUARD_SECRET_ID=sid_xxx                              # botguard-ctl secret create
BOTGUARD_SECRET_KEY=xxxxxxxx                            # 只放服务端，不要进视图或 JS
```

## 前端：Blade 组件

```blade
<form method="post" action="/login">
    @csrf
    <input name="username"> <input name="password" type="password">
    <x-botguard action="login" />
    <button>登录</button>
</form>
```

组件会从 gateway 加载脚本，用法类似易盾的 `load.min.js`，并在表单里放入隐藏字段 `botguard_token`。

如果想在点提交按钮时再弹出验证（类似易盾的 bind 模式），给出 `bind` 即可，默认就是弹窗：

```blade
<button id="login-btn">登录</button>
<x-botguard action="login" bind="#login-btn" />
```

`mode` 写了就以 `mode` 为准，没写时：有 `bind` 为 `popup`，否则为 `embed`。几种组合：

| 写法 | 效果 |
|---|---|
| `<x-botguard action="login" />` | 嵌入式组件 |
| `bind="#btn"` | 弹窗；点按钮先验证，通过后再提交表单 |
| `mode="embed" bind="#btn"` | 嵌入式组件；点按钮时若还没验证，先完成验证再提交 |
| `mode="popup"`（不写 bind） | 弹窗组件，由你自己的 JS 调用元素的 `verify()` 打开 |
| `mode="float"` | 触发式：鼠标移到组件上（触屏点一下）时，拼图浮在组件上方显示，不挤动页面；可以再加 `bind` |
| `mode="inline"` | 嵌入式：页面打开、组件可见时自动加载拼图，常驻在表单里 |

`mode` 只能是 `embed`、`float`、`inline` 或 `popup`，写错会在渲染时报错。`float` 和 `inline` 需要 gateway 托管的组件 0.5.0 及以上（服务端 v0.7.1 起）。

H5 页面或 App 内嵌页面，可以压缩高度、改主色：

```blade
<x-botguard action="login" size="compact" width="100%" image-height="120" accent="#ff6a00" />
```

其他属性（`class`、`id`、`data-*`、`auto` 等）会原样加到 `<botguard-widget>` 元素上；`bind` 模式下由脚本设置到生成的元素上。`endpoint`、`app-key`、`field-name` 只取自配置，不能通过属性覆盖。

## 后端：三种写法

```php
// 1. 表单验证规则：先校验普通字段，通过后再单独校验 botguard
$data = $request->validate([
    'username' => 'required',
    'password' => 'required',
]);
$request->validate(['botguard_token' => 'botguard:login']);
// 或 ['botguard_token' => [new \BotGuard\Laravel\Rules\BotGuardToken('login')]]

// 2. 布尔值，等同易盾的写法
if (!botguard()->passes($request->input('botguard_token'), 'login')) {
    return back()->withErrors(['botguard_token' => '验证失败']);
}

// 3. 完整结果，可区分各种情况，并读取风险信息
$result = \BotGuard::verify($request->input('botguard_token'), 'login');
if ($result->passed() && $result->riskLevel === 'high') {
    // 业务自行决定是否追加短信验证
}
```

### 额外验证（step-up）

有三类 token 网关判为通过，但拿到的成本对机器人很低。`passes()` 和两种验证规则**默认把它们当作未通过**：

| 原因码 | 情况 | 放行开关（.env） |
|---|---|---|
| `STEP_UP_FALLBACK` | 用户选了无障碍备用路径，只有工作量证明 | `BOTGUARD_ACCEPT_FALLBACK=true` |
| `STEP_UP_DEGRADED` | 网关图片题容量不足，降级为工作量证明（攻击者可以故意刷满配额触发） | `BOTGUARD_ACCEPT_DEGRADED=true` |
| `STEP_UP_HIGH_RISK` | 风险等级为高，解出了最难的题但很可能是自动化 | `BOTGUARD_ACCEPT_HIGH_RISK=true` |

被拦下时，`botguard()->lastStepUp()` 返回原因码，可以改为让用户做短信验证等额外检查，而不是再弹一次验证码；`BotGuardToken` 规则的错误信息会变成「需要进一步验证」。`verify()` 不做这项判断，原样返回网关的结果，`\BotGuard\Laravel\BotGuard::stepUp($result)` 可以自己判断。

```php
if (!botguard()->passes($request->input('botguard_token'), 'login')) {
    if (botguard()->lastStepUp() !== null) {
        return redirect()->route('login.sms');   // 通过了验证码，但还要再验证一次
    }
    return back()->withErrors(['botguard_token' => '验证失败']);
}
```

### 限定来源

应用在 gateway 里的允许来源用了通配（`https://*.example.com`）或 `*` 时，别的站点拿到的 token 也会通过。在 `.env` 里列出自己的页面来源，`passes()` 和验证规则只放行从这些来源拿到的 token：

```dotenv
BOTGUARD_ORIGINS=https://shop.example.com,https://*.example.com
```

通配只匹配子域名，不含 `example.com` 本身，规则与 gateway 的允许来源一致。名单外的来源、以及旧版 gateway 不返回来源的 token 都按未通过处理（记 info 日志）；名单里有格式错误的项时拒绝所有 token 并记 error 日志。`BotGuard::originAllowed($patterns, $result->origin)` 可以在 `verify()` 之后自己判断。需要 `botguard/laravel` 0.3.0 及以上。

### 跨网段中继检测

在正确配置好 Laravel 的 `TrustProxies` 中间件后，可以把 `$request->ip()` 随 `/v1/verify` 发给网关，检测打码平台或代理跨网段（IPv4 `/24`、IPv6 `/48`）中继：

```dotenv
BOTGUARD_SEND_CLIENT_IP=true      # 若 $request->ip() 为合法 IP 则作为 client_ip 发送，否则安全省略
BOTGUARD_REJECT_IP_CHANGE=true    # passes() 与验证规则将网络/精确出口变化（VERIFY_IP_CHANGED / EXACT_IP_CHANGED / IP_CHANGED）按未通过处理并记 info 日志
```

两项默认均为 `false`（手机用户在 Wi-Fi 与蜂窝网络之间切换时网段也会变化）。`verify($token, 'login', $requestId, $clientIp)` 仍原样返回网关结果，可通过 `$result->ipChanged()` 自行判断。

### 业务意图预签发绑定（`bgi1`）

对发短信、转账、关键下单等操作，可以先由服务端签发 `bgi1` 意图凭证传给 `<x-botguard>`，核验时绑定同一业务主体（本地计算 SHA-256 `intent_hash`，原始手机号/账号不会离开业务服务器；意图不一致时网关拒绝并返回 `Reason::INTENT_MISMATCH`）：

```blade
{{-- 直接传 subject 由组件调用 BotGuard::signIntent 自动预签发，或传已签好的 :intent="$ticket" --}}
<x-botguard action="login" :subject="$prefilledEmail" />
```

```php
// 1. 手动预签发 bgi1 凭证（例如接口下发给前端单页应用）
$ticket = \BotGuard::signIntent('sms_send', $phone, ttlSeconds: 300);

// 2. 验证规则绑定表单字段（支持点号路径，如 user.email）：
$request->validate([
    'username' => 'required|string|max:128',
    'botguard_token' => 'botguard:login,username',
]);

// 或使用规则对象拼装复合业务主体：
$request->validate([
    'botguard_token' => [(new \BotGuard\Laravel\Rules\BotGuardToken('transfer'))->withIntent("order:{$orderId}:{$amount}")],
]);

// 3. 直接调用 passes() / verify()
$ok = botguard()->passes($request->input('botguard_token'), 'transfer', "order:{$orderId}:{$amount}");
```

### token 什么时候被消耗

规则一执行就会消耗 token。Laravel 在某个字段校验失败后，**仍会继续校验其余字段**（`bail` 只对同一个字段内的多条规则生效），所以把 `botguard` 规则写在数组最后并不能避免消耗：用户名写错时 token 照样被用掉，用户改完再提交只会得到“验证未通过”。两种做法：

- 推荐：像上面那样分两步，普通字段全部通过后再单独 `validate` botguard。
- 或者在同一个校验器里把 botguard 放在最后，并开启“首个失败即停止”：

```php
Validator::make($request->all(), [
    'username' => 'required',
    'password' => 'required',
    'botguard_token' => 'botguard:login',   // 必须放最后
])->stopOnFirstFailure()->validate();

// FormRequest 中：protected $stopOnFirstFailure = true;
```

### 规则说明

- `botguard` 规则和 `BotGuardToken` 都是隐式规则：字段缺失、为空字符串或 null 时同样执行并判为失败，不写 `required`、写了 `nullable` 也不会被跳过（显式写 `sometimes` 时，字段缺失则按 Laravel 语义跳过，请勿对验证码字段使用）。
- `botguard` 规则需要一个 action 参数，可选第二个待绑定表单字段名（如 `botguard:login` 或 `botguard:login,username`）：`botguard`、`botguard:`、`botguard:login,`、`botguard:a,b,c` 都会抛 `InvalidArgumentException`。`new BotGuardToken('')` 同样抛出。
- action 必须由后端写死，不能取自浏览器提交的值；格式为 `[a-z0-9_]`、1–32 个字符，格式不对时不会发请求，`verify()` 抛 `CallerErrorException`（`INVALID_REQUEST`），`passes()` 和规则返回 false 并写错误日志。

**说明**：

- `passes()`、`verify()` 接收浏览器提交的任意值：null、数组、非字符串、非法 UTF-8、超长或含非法字符的 token 一律在本地判为拒绝（reason `TOKEN_INVALID`，与网关一致），不发请求，也不会抛 `TypeError` / `JsonException` 导致 500。
- `passes()` 和验证规则遇到配置错误、服务不可用时也返回 false（不放行），但会写一条 error 日志，以免被误当成“用户没通过”。
- 未配置 `BOTGUARD_APP_KEY` / `BOTGUARD_SECRET_ID` / `BOTGUARD_SECRET_KEY` 时，应用照常启动、页面照常渲染；`passes()` 和规则返回 false 并写 error 日志，`verify()` 抛 `CallerErrorException`（`errorCode` 为 `NOT_CONFIGURED`）。
- 同一个请求里，同一个 token 和 action 只会核验一次，所以验证规则被执行两次也不会把 token 消耗掉。
- `BOTGUARD_TIMEOUT`（默认 3 秒）和 `BOTGUARD_CONNECT_TIMEOUT`（默认 1 秒）为空、0、负数或非数字时使用默认值，小于 0.05 秒按 0.05 秒算，不会出现“不限时”把 PHP-FPM 进程挂住的情况。
- 规则、`botguard()` helper 和 Facade 每次都从当前容器取服务，Octane 下不会拿到启动时的旧容器。
