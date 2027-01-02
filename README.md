# BotGuard

[![ci](https://github.com/dkeepersun/BotGuard/actions/workflows/ci.yml/badge.svg)](https://github.com/dkeepersun/BotGuard/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/dkeepersun/BotGuard)](https://github.com/dkeepersun/BotGuard/releases)
[![license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

BotGuard 是一个可以自己部署的人机验证服务，用来防止机器人批量注册、撞库登录、刷接口。接入方式与网易易盾类似：前端放一个验证组件，后端调用接口核验结果。

- **20 种交互验证、莫拉维克 1-Tap 直觉题与 L4 堡垒 ~2.4 秒双轮异构防护**：支持无感验证，以及滑块拼图、无接缝三维旋转对齐、物理切缝推理拼图、**曲线轨道滑块（`slider_orbit`）**、文字/语序/图标/图形点选、**穿插丝带追踪（`trace_end`）**、时钟读数、六宫格计数、镜像辨别、空间推理、**格式塔与拓扑选格（`gestalt`）**、5 款莫拉维克悖论 System-1 一击直觉题（**3D 假影子立辨 `shadow_anomaly`**、**高低频背景巨像跃出 `hybrid_pop`**、**V1 同向波纹圆环跃出 `gabor_pop`**、**动态迷彩跃出 `motion`**、**百叶窗狭缝透视 `slit_scan`**，真人 ~1.2 秒点一下即过）以及 **三维空间推理（`spatial_3d`）** 等 **20 种交互题型**；支持 `standard | strict | fortress` 三档安全等级、原地双轮异构动态追问（`step_up: true`，堡垒双轮真人点两下约 2.4 秒丝滑过关）、多模态 Agent 推理停顿检测（`AGENT_REASONING_PAUSE`）以及高风险内存困难 **Argon2id PoW**（`argon2id-target-v1`）
- **多源分片预热题库**：内置风景照片与程序生成的图案混用，每题随机裁切、扭曲、调色；每个应用可上传私有背景图并由多背景源分片 `PuzzlePool`（含 LRU 微环与版本即时失效）高速供给
- **语言与外观**：简体中文、繁体中文、英文，浅色和深色主题，主色、圆角和文案可在页面或管理后台设置
- **安全的接入协议与按应用风控**：一次性 token、HMAC 签名核验、离线预签发 **业务意图绑定（`bgi1`）及按意图维度风控限流**、反挑题频控（`CHALLENGE_GRINDING`）、防跨会话拆解与 60s 时间窗 `challenge_id` 信号封装绑定、高价值操作跨 Redis 故障切换的 **SQL 持久化防双花账本**、密钥加密存储，支持多个应用与密钥轮换；支持按应用独立配置风险分数阈值、带过期时间的 **IP/CIDR 黑白名单**，以及异地打码换网段检测与 **精确出口 IP（`/32`、`/64`）锁定**（`VERIFY_IP_CHANGED`）
- **管理后台与多渠道告警**：应用与策略管理、**策略版本快照与一键回滚**、统计报表、实时事件、审计日志、动态码登录；支持钉钉、飞书、企业微信和通用 Webhook **多渠道故障与被刷告警**（默认防内网 SSRF）
- **开箱即用与签名升级**：内置 SQLite 数据库（也可切换 MySQL），唯一外部依赖是 Redis；一条命令完成安装，支持在线备份恢复、后台一键升级与绑定版本标签的 **Ed25519 发布包签名校验**
- **7 款官方 SDK**：`@botguard/browser` 浏览器组件、`@botguard/node` Node.js / TypeScript、`botguard` Python、`io.botguard:botguard-sdk` Java 17+、`botguard/php-sdk` PHP、`botguard/laravel` Laravel、Go（含 `net/http`、`gin`、`go-zero` 中间件）

## 快速开始

在 Linux 服务器或 Mac（x86_64 / arm64）上执行同一条命令：

```bash
curl -fsSL https://raw.githubusercontent.com/dkeepersun/BotGuard/main/scripts/install.sh | sh
```

脚本会自动安装 Redis、下载程序、生成配置和密钥、注册开机自启的服务，并创建管理员账号（初始密码只显示一次）。

| | Linux 服务器 | Mac（本机开发测试） |
|---|---|---|
| 运行方式 | systemd 服务，开机启动 | launchd 服务，登录后启动；不需要 sudo |
| gateway（验证接口） | `http://服务器IP:8090` | `http://127.0.0.1:8090` |
| 管理后台 | `http://127.0.0.1:8091`，只在本机监听；先执行 `ssh -L 8091:127.0.0.1:8091 用户@服务器`，再用浏览器打开 | `http://127.0.0.1:8091` |

想看一个带演示网站的完整环境？用 Docker 执行 `examples/demo/start.sh`，见 [examples/demo](examples/demo/README.md)。

## 安装方式

| 方式 | 命令 | 适合 |
|---|---|---|
| 一键脚本 | `curl -fsSL …/install.sh \| sh` | 大多数服务器，自动选择下面的一种方式 |
| apt / dnf 软件源 | `sudo apt install botguard` | 希望和系统软件一起升级 |
| 发布包 | `install.sh --method binary` | 任意 Linux 和 macOS（macOS 的默认方式） |
| Docker | `install.sh --method docker` | 已在使用 Docker 的环境 |
| 源码 | `install.sh --method source` | 开发和测试 |

软件源配置、安装选项、无人值守安装和卸载，见 **[安装文档](docs/install.md)**。

## 使用

**1. 创建应用。** 登录管理后台，进入「应用管理 → 新建应用」，添加网站域名，创建密钥对。「接入代码」页会给出填好参数的前后端代码。

**2. 在网页中加入验证组件。** 验证通过后，表单会带上 `botguard_token` 字段：

```html
<script type="module" src="https://captcha.example.com/sdk/v1/botguard.js"></script>
<form method="post" action="/login">
  <!-- 用户名、密码等字段 -->
  <botguard-widget endpoint="https://captcha.example.com" app-key="app_xxx" action="login"></botguard-widget>
</form>
```

**3. 在后端核验。** 以 PHP 为例：

```php
$client = new BotGuard\Client('https://captcha.example.com', $secretId, $secretKey, ['app_key' => 'app_xxx']);
$result = $client->verifyToken($_POST['botguard_token'] ?? null, 'login');
if (!$result->passed()) {
    // 验证未通过，拒绝请求
} elseif ($result->stepUp() !== null) {
    // 通过，但必须再验一次（例如短信验证码），验过才放行
}
```

对于转账、改密、发券等高价值操作，后端还可以先用 `signIntent('transfer', 'order:20260001')` 离线生成 `bgi1` 业务意图票据传给前端 `<botguard-widget intent="bgi1....">`，核验时传入同一 `intent` 完成双向绑定（详见 [SDK 接入说明](docs/sdk-integration.md) 与 [API 文档](api/contract-v1.md)）。

| SDK | 包名 / 模块 | 安装 | 文档 |
|---|---|---|---|
| 浏览器组件 | `@botguard/browser` | `npm install @botguard/browser`，或直接引用 gateway 上的脚本 | [packages/browser](packages/browser/README.md) |
| Node.js / TypeScript | `@botguard/node` | `npm install @botguard/node` | [packages/node](packages/node/README.md) |
| Python | `botguard` | 暂未发布到 PyPI，从源码安装：`pip install "botguard @ git+https://github.com/dkeepersun/BotGuard.git@v0.10.0#subdirectory=packages/python"` | [packages/python](packages/python/README.md) |
| Java 17+ | `io.botguard:botguard-sdk`（`io.botguard.sdk`） | Maven 依赖 `io.botguard:botguard-sdk:0.2.0` | [packages/java](packages/java/README.md) |
| PHP | `botguard/php-sdk` | `composer require botguard/php-sdk` | [packages/php](packages/php/README.md) |
| Laravel | `botguard/laravel` | `composer require botguard/laravel` | [packages/laravel](packages/laravel/README.md) |
| Go（`net/http`、`gin`、`go-zero`） | `github.com/dkeepersun/BotGuard/packages/go` | `go get github.com/dkeepersun/BotGuard/packages/go`（以及 `/gin`、`/gozero`） | [packages/go](packages/go/README.md) |

其他语言可以按 [API 文档](api/contract-v1.md) 直接调用 `/v1/verify`。

## 运维

安装后可以使用 `botguard` 命令管理服务：

```bash
botguard status                   # 查看状态
sudo botguard restart             # 重启
botguard logs gateway -f          # 查看日志
sudo botguard upgrade             # 升级到最新版（deb/rpm 安装请用 apt / dnf）
sudo botguard ctl help            # 命令行管理应用、密钥和管理员
```

配置文件在 `/etc/botguard/`，数据在 `/var/lib/botguard/`。生产环境建议在 gateway 前面加 HTTPS 反向代理。配置说明、升级、备份和 nginx 示例，见 **[部署与运维](docs/deploy.md)**。

## 文档

| 文档 | 内容 |
|---|---|
| [安装](docs/install.md) | 各种安装方式、选项、卸载、常见问题 |
| [部署与运维](docs/deploy.md) | 目录结构、修改配置、升级、备份、nginx |
| [管理后台](docs/admin.md) | 角色、功能和使用说明 |
| [验证题型](docs/challenge-types.md) | 题型、验证模式与风险策略 |
| [API](api/contract-v1.md) | 接口与签名协议 |
| [开发指南](docs/development.md) | 本地运行、数据库、测试 |
| [发布流程](docs/release.md) | 发布服务端、软件源、镜像和 SDK |
| [组件加固评估](docs/sdk-hardening.md) | 浏览器组件混淆的实测成本、能挡住什么、建议 |

## 许可证

[MIT](LICENSE)。内置的背景照片来自 Wikimedia Commons，均为 CC0（公有领域），来源列表见 [photos.json](internal/service/imagegen/photos/photos.json)。
