# BotGuard 架构与当前落地状态

日期：2027-01-01（随迭代同步更新至迁移 `0014`）。本文记录系统的架构约束、分层模块、数据模型与风控边界。

## 1. 核心架构约束

- 核心运行栈仅依赖 **go-zero、Redis 与 SQLite（默认内嵌）/ MySQL**；管理后台基于 Go SSR（`html/template` + PearAdmin 静态资源嵌入），单一静态二进制即可运行，唯一外部常驻依赖是 Redis。
- 采用单体分层 + 两个 HTTP 服务入口（`gateway` 与 `admin-web`）+ 运维命令行 `botguard-ctl`；单一源码仓库（monorepo），不引入微服务 RPC、etcd、Kafka 或独立分析数据库。
- 官方交付 **7 款 SDK**：浏览器组件（`@botguard/browser`）、Node.js / TypeScript（`@botguard/node`）、Python（`botguard`）、Java 17+（`io.botguard:botguard-sdk`）、PHP（`botguard/php-sdk`）、Laravel（`botguard/laravel`）和 Go（`packages/go`，含 `net/http`、`gin`、`go-zero` 中间件）。所有服务端 SDK 均为零第三方运行时依赖的轻量接入包，不构成服务端运行基础设施。

## 2. 沿用的 PearAdmin 后台模式

| 位置 | BotGuard 采用方式 |
|---|---|
| `cmd/admin-web/main.go` | main 只负责配置与依赖装配；业务逻辑、仓储、HTTP 分层 |
| `internal/adminweb/server.go` | 手写路由；每条业务路由声明权限；page / data / action 三类安全包装 |
| `internal/adminweb/auth_handlers.go` | `/pear-config`、`/menus` 返回 PearAdmin 所需的裸 JSON，菜单按角色过滤 |
| `internal/adminweb/templates/pages/shell.html` | 顶栏、侧栏、iframe 标签页；不恢复上一管理员的会话标签 |
| `internal/webui/render.go` | `html/template`、嵌入模板、先缓冲再写响应；多页面按布局 clone 防止模板块串页 |
| `internal/response/response.go` | 普通业务响应统一 envelope；layui 表格独立 `{code,msg,count,data}` |
| `internal/webui/session.go`、后台 action 包装 | Redis 会话；POST + CSRF + Origin + 权限；成功变更与审计同事务 |
| `internal/webui/static/NOTICE.md` | 本地静态资源随二进制嵌入；保留第三方许可与来源 |

代码注释使用英文，界面与错误文案使用中文。配置文件不存放真实密钥；日志不记录密钥、原始 token 或完整请求体。客户端真实 IP 与反向代理透传的 TLS 指纹头（`X-BG-TLS-Fingerprint`）、ASN 网络分类头（`X-BG-ASN-Class`）均只信任显式配置的 `TrustedProxies`。

## 3. 部署和模块

```text
浏览器 <botguard-widget> ── challenge / solve ──> gateway (go-zero)
       │                                              │
       └─ token + 业务请求 ─> 业务后端 SDK ─ verify ───┘
                                                      │
                             logic → service → repository
                                             ├─ Redis: 一次性状态、限流、统计与事件队列
                                             └─ SQLite（默认）/ MySQL: 应用、名单、告警渠道、事件、账户与审计
管理员 ──> admin-web (go-zero + html/template + PearAdmin) ──> 钉钉 / 飞书 / 企业微信 / Webhook 告警
```

- `gateway`：公开 `/v1/challenges`、`/v1/solutions`、`/v1/ui` 及托管前端脚本 `/sdk/v1/`；带服务端 HMAC 签名的 `/v1/verify`。公开接口与服务端核验接口分开限流和认证策略；默认所有 action 仅读数据库，只有显式开启持久化防双花账本（`durable_consume`）的 action 才会在 `/v1/verify` 核验通过时向 `botguard_consumed_token` 写入消费记录。
- `admin-web`：独立端口（默认仅绑定 `127.0.0.1:8091`，建议内网 / SSH 隧道 / VPN 访问）；提供管理员认证（含 TOTP 动态码）、应用与来源管理、验证策略（含 L4 安全等级 `security_level`、强制业务意图绑定、精确出口 IP 锁定与防双花账本开关）与 20 种题型预览、IP/CIDR 黑白名单与风险阈值、策略版本快照与一键回滚、背景图与外观文案、多语言接入代码、运行状况与多渠道告警、异步事件落库与过期数据清理、一键升级与审计日志。
- `botguard-ctl`：数据库前向迁移（带 checksum 与 MySQL `GET_LOCK` 互斥）、在线数据备份与恢复（`data backup` / `restore`）、应用 / 来源 / action（含 `-security-level`、`-reject-exact-ip`） / IP 名单 / 风险阈值配置、策略快照保存与回滚（`policy save` / `list` / `rollback`）、密钥对（`secret_id` + `secret_key`）生成 / 轮换 / 吊销、管理员账号与密码重置，以及发布包离线 Ed25519 验签（`verify-release`）。命令行变更以 `cli:<系统用户名>` 写入审计。
- `logic` 负责用例、多背景源 `PuzzlePool` 预生成池、L4 双轮异构追问、状态协调与后台巡检（事件入库、过期清理、健康告警）；`service` 包含风险打分、PoW（SHA-256 与 Argon2id）、20 种交互题型生成与校验、签名与 KEK 加解密、发布包签名校验（`releasesign`）等纯逻辑能力；`repository` 与 `store` 屏蔽 Redis 及 SQLite / MySQL 差异。
- Redis 是验证与限流状态的权威源；多副本 `gateway` 不在进程内保存 token 消费状态，Redis 故障默认拒绝放行（fail-closed）。数据库应用配置缓存设固定最大陈旧时间（`AppCache.TTLSeconds`），吊销密钥或封禁网段在缓存 TTL 内生效。

## 4. 目录结构与当前落地范围

```text
BotGuard/
├── go.mod / go.sum                 # 服务端主 Go module
├── cmd/
│   ├── gateway/main.go             # 验证网关：challenges / solutions / verify / ui / sdk / 探针
│   ├── admin-web/main.go           # 管理后台（详见 docs/admin.md）
│   └── botguard-ctl/               # 运维命令行（含 migrate、app/action/list/secret/admin、data、verify-release）
├── configs/                        # gateway.yaml 与 admin-web.yaml 默认配置模板（无真实凭据）
├── internal/
│   ├── config/ handler/ response/  # 配置校验、HTTP 路由与统一响应
│   ├── adminweb/ webui/            # PearAdmin SSR 后台处理器、模板与内嵌静态资源
│   ├── sdkassets/                  # 内嵌至 gateway /sdk/v1/ 的浏览器组件资源（与 packages/browser/src 同步）
│   ├── svc/ logic/                 # 服务装配、challenge/solve/verify、策略快照回滚、后台巡检与告警逻辑
│   ├── service/                    # risk、pow（sha256 + argon2id + limiter）、intent（bgi1）、20 种题型、alert、sealer、releasesign 等
│   ├── repository/ store/          # Redis 状态/滑动窗口限流/统计仓储，SQLite + MySQL 双驱动应用、持久化账本与后台仓储
│   ├── migration/                  # 嵌入式前向迁移执行器 + sql/{mysql,sqlite}/0001..0014
│   ├── ctl/                        # botguard-ctl 命令实现（含 policy save/list/rollback）
│   └── domain/ errx/               # 领域类型与契约错误码
├── tools/
│   ├── releasesign/                # 发布包 Ed25519 密钥生成与离线签名工具
│   └── vlmbench/                   # 本地 20 种交互题型多模态 VLM / 单帧与多帧经典视觉抗识别评测工具
├── api/
│   ├── contract-v1.md              # v1 接口与签名协议规范
│   └── fixtures/                   # 跨语言共享测试向量（HMAC、SHA-256 PoW、Argon2id PoW、bgi1 意图票据、verify 结果分类）
├── packages/
│   ├── browser/                    # @botguard/browser：<botguard-widget> + Worker SHA-256/Argon2id 求解 + 零 PII 环境探针
│   ├── node/                       # @botguard/node：零依赖 Node.js / TypeScript 服务端客户端 + Express / Fetch createGuard
│   ├── python/                     # botguard：零依赖 Python >= 3.10 标准库服务端客户端 + Guard
│   ├── java/                       # io.botguard:botguard-sdk：零依赖 Java 17+ 服务端客户端 + BotGuardGuard
│   ├── go/                         # 独立 Go module 服务端客户端 + net/http Guard，以及 gin/、gozero/ 子模块中间件
│   ├── php/                        # botguard/php-sdk：仅依赖 ext-curl 的 PHP 核验核心
│   └── laravel/                    # botguard/laravel：Laravel ServiceProvider / Facade / Validation Rule 适配包
├── examples/demo/                  # Docker 一键本地演示（20 种题型 + L4 堡垒 ~2.4 秒双轮 + PHP SDK + 攻防与抗 AI 场景）
├── scripts/ deploy/                # 一键安装、运维管理脚本（botguard.sh）、systemd / Docker / nfpm 打包与升级演练测试
└── docs/                           # 安装、部署、后台、题型目录、发布与架构文档
```

根 `go test ./...` 覆盖服务端主模块及 `tools/vlmbench`；`packages/go`（含 `gin`、`gozero`）、`packages/browser`、`packages/node`、`packages/python`、`packages/java`、`packages/php`、`packages/laravel` 在 `Makefile`（`make test-sdk`）与 CI 中各自独立测试，并共享 `api/fixtures/` 契约测试向量。

## 5. 数据库模型（SQLite / MySQL，迁移 `0001`–`0014`）

默认支持内嵌 SQLite（WAL 模式，服务启动时自动备份并执行前向迁移）与 MySQL（`utf8mb4`，时间统一 UTC，由 `botguard-ctl migrate up` 执掌迁移）。各业务表均已通过 `internal/migration/sql/{mysql,sqlite}` 落地：

- `0001`、`0002`：建立 `botguard_app`、`botguard_app_origin`、`botguard_app_action`、`botguard_app_secret`（`0002` 将早期 `site` 统一重命名为 `app` 并升级为 HMAC 密钥对模型）。
- `0003`、`0004`、`0006`、`0007`：扩展 `botguard_app_action` 的 `challenge_mode`、交互题型列表 `challenge_kinds` 与页面选题开关 `client_select`。
- `0005`：建立管理员表 `botguard_admin` 与审计日志表 `botguard_audit_log`。
- `0008`、`0009`：应用自定义背景图片表 `botguard_app_background` 与组件外观文案配置列 `ui_config`。
- `0010`：验证与核验事件表 `botguard_event`（由 `admin-web` 从 Redis 队列批量写入并按 `Cleanup.EventDays` 定期清理）。
- `0011`：多渠道告警表 `botguard_alert_channel`（支持钉钉、飞书、企业微信、通用 Webhook）。
- `0012`：按应用 IP/CIDR 黑白名单表 `botguard_list_entry`，以及 `botguard_app` 新增按应用风险分数阈值 `risk_medium`、`risk_high`。
- `0013`：`botguard_app_action` 新增强制业务意图绑定列 `require_intent` 与持久化防双花账本列 `durable_consume`；新增应用策略快照表 `botguard_policy_snapshot` 与已消费凭证持久化账本表 `botguard_consumed_token`。
- `0014`：`botguard_app_action` 新增 L4 安全等级列 `security_level`（`standard` / `strict` / `fortress`，默认 `'standard'`）与精确出口 IP 锁定列 `reject_exact_ip_change`（默认 `0`）。

| 表 | 主要字段与约束 |
|---|---|
| `botguard_app` | `id`、`app_key` UNIQUE（公开，对应易盾 `captchaId`）、`name`、`status`、`active_policy_version`、`bg_mode`、`ui_config`、`risk_medium` / `risk_high`（`0` 表示继承 `gateway.yaml` 全局 `Risk.MediumThreshold` / `HighThreshold`）、时间戳 |
| `botguard_app_origin` | `id`、`app_id`、`origin`；`UNIQUE(app_id, origin)`；支持精确 `scheme://host[:port]`、子域名通配 `scheme://*.domain[:port]`、原生应用 `app://<package>` 或全部允许 `*` |
| `botguard_app_action` | `app_id`、`action`、`enabled`、`challenge_mode`（`invisible` / `interactive` / `adaptive`）、`security_level`（`standard` / `strict` / `fortress`）、`challenge_kinds`（20 种交互题型的逗号列表）、`client_select`、`require_intent`（签发是否强制要求 `bgi1` 业务意图票据）、`reject_exact_ip_change`（核验是否强制锁定精确出口 IP `/32` 或 `/64`）、`durable_consume`（核验是否启用 SQL 持久化防双花账本）、`pow_puzzles`、`pow_difficulty`；`UNIQUE(app_id, action)` |
| `botguard_app_secret` | `id`、`app_id`、`secret_id` UNIQUE、`secret_ciphertext`（AES-256-GCM，附加数据为 `secret_id`）、`kek_id`、`status`、`expires_at`、`rotated_from`；`secret_key` 仅创建时展示一次 |
| `botguard_app_background` | `id`、`app_id`、`content_type`、`width`、`height`、`image_blob`；应用专属题目背景图 |
| `botguard_list_entry` | `id`、`app_id`、规范化 IPv4/IPv6 `cidr`、`effect`（`block` 封禁直接返回 403 `IP_FORBIDDEN`，或 `allow` 白名单免除交互升级但仍签发无感 PoW 并标记 `IP_ALLOWLISTED`；重叠网段 `block` 始终优先于 `allow`）、`remark`、可选 `expires_at`；`UNIQUE(app_id, cidr)` |
| `botguard_policy_snapshot` | `id`、`app_id`、`policy_version`、`note`、`actor`、`snapshot_json`（完整记录该版本的风险阈值、背景模式、外观配置、允许来源、全部 action 策略及 IP/CIDR 名单）、`created_at`；每个应用保留最近 50 份快照，支持单事务自动备份当前状态并一键回滚 |
| `botguard_consumed_token` | `app_id`、`token_hash`、`request_id`、`request_digest`、`outcome`、`consumed_at`、`expires_at`；`UNIQUE(app_id, token_hash)` + `UNIQUE(app_id, request_id)` + `INDEX(expires_at)`，为开启 `durable_consume` 的高价值操作提供跨 Redis 主从切换的防双花与幂等重放保证 |
| `botguard_event` | `id`、`app_id`、`event_type`（`solve` / `verify`）、`action`、`result`、`kind`、`risk_level`、`reasons`、`ip_tag`（带盐摘要，不落明文 IP）、`request_id`、`created_at` |
| `botguard_alert_channel` | `id`、`channel_key` UNIQUE、`name`、`kind`（`dingtalk` / `feishu` / `wecom` / `webhook`）、`host`、`signed`、`config_ciphertext`（`SecretKEK` 加密地址与签名密钥）、`config_kek_id`、`muted_rules`、`enabled`、`version` |
| `botguard_admin` | `id`、`username` UNIQUE、`name`、`role`（`owner` / `admin` / `viewer`）、`password_hash`、`must_change_password`、`status`、`session_version`、`totp_secret_ciphertext`、`totp_kek_id` |
| `botguard_audit_log` | `actor`、`operation`、`target`、脱敏变更摘要、`client_ip`、`request_id`、`created_at`；管理变更与审计同事务落库 |

系统按单平台多应用隔离设计，所有应用查询均绑定 `app_id`；事件与审计日志在 `admin-web.yaml` 的 `Cleanup` 中分别配置保留天数（默认事件 30 天、审计 180 天）。

## 6. Redis 数据、认证加密与发布验签

- **无状态 challenge 签发**：算法、难度、应用、action、Origin、期限以及用 HKDF 派生密钥 AES-256-GCM 封装的题目答案与签发上下文（`sealedState`）全部写入 HMAC 签名的 challenge 字符串（默认有效期 120 秒）。`/v1/challenges` 签发时不写 per-challenge Redis 记录，避免未认证洪水打满 Redis 内存。
- `bg:pow:used:<challenge_id>`：solve 时 `SET NX EX` 标记单次提交机会（无论答案对错，每道 challenge 只能提交一次）。
- `bg:{appID}:token:<sha256(token)>`：求解通过后的随机 token 摘要，绑定 `app` / `action` / `origin` / 可选 `intent_hash` / 解题网段（`prefix`：IPv4 `/24`、IPv6 `/48`）与精确出口桶摘要（`bucket`：IPv4 `/32`、IPv6 `/64`）及风险结果。原始 token 不落日志。
- `bg:{appID}:verify:<requestID>`：核验请求摘要（含 `client_ip` 网段与精确出口桶、`intent_hash`）与幂等消费结果缓存（默认 TTL 10 分钟），仅在服务端签名认证通过后读取。
- `bg:{appID}:grind:<ipBucket>`：按应用与客户端 IP 桶统计固定窗口内连续签发交互题但未核销作答的弃答计数，超过 `GrindingEscalateThreshold`（默认 8）触发 `CHALLENGE_GRINDING`（+50 分）锁定最高难度题，超过 `GrindingBlockThreshold`（默认 20）直接 `429` 限流并计入被刷指标。
- **持久化防双花核验账本（关闭 Redis 异步主从切换双花窗口）**：Redis Sentinel / Cluster 采用异步主从复制，若主节点在执行完消费 Lua 脚本并向业务后端返回 `PASS` 后、尚未同步到从节点即宕机切换，新提升的主节点上该 token 仍处于未消费状态，存在极短切换窗口内的重放风险。当高价值 action 开启 `durable_consume` 时，`gateway` 在 `/v1/verify` 先后与关系型数据库的 `botguard_consumed_token` 对账并落盘：先按 `(app_id, request_id)` 恢复幂等结果（即使 Redis 全量丢数据仍能按原 `request_id` 幂等返回 `PASS` 并检测 409 摘要冲突），再按 `(app_id, token_hash)` 拦截已被其他 `request_id` 消费的凭证（强制返回 `TOKEN_CONSUMED`），并在 `PASS` 时利用数据库事务/唯一索引裁决跨网关副本并发竞争，由 `admin-web` 每小时巡检与 `botguard-ctl data purge` 清理已过期账本行。
- **预签发业务意图绑定（`bgi1`）与策略快照一键回滚**：
  - 业务后端可用应用密钥离线签发 `bgi1.<secret_id>.<exp>.<intent_hash>.<mac>`（`intent_hash = hex(sha256(utf8(subject)))`，原始业务标识不出业务服务器）。gateway 在签发 challenge 时校验票据并将 `intent_hash` 封入 `sealedState`，在 solve 时写入 token，在 `/v1/verify` 时与业务后端传入的 `intent_hash` 做双向一致性校验（不匹配返回 `200 INTENT_MISMATCH`），阻止跨账号/跨订单挪用已通过的真人验证 token。
  - 管理后台「名单与风控」页与 `botguard-ctl policy save|list|rollback` 支持将应用的完整策略（风险阈值、背景模式、UI 配置、允许来源、全部 action 含 `security_level`/`require_intent`/`reject_exact_ip_change`/`durable_consume` 及 IP 名单）保存为带备注的版本快照（每应用保留最近 50 份）。执行回滚时，系统在单个 SQL 事务内先自动保存一份 `回滚前自动快照`，再原子恢复目标快照、递增 `active_policy_version` 并记录审计日志，误改风控规则时可秒级无损止血。
- `bg:rate:{dimension:subject}:<bucket>` 与 `<bucket-1>`：按 IP、网段（IPv4 `/24`、IPv6 `/48`）、应用、`bgi1` `intent_hash` 与 `secret_id` 的双 key Lua 滑动窗口限流（`ceil(prev * rem / sec) + cur`，两 key 共享 `{dimension:subject}` hash tag 保持 Redis Cluster 单槽原子性，消除整分边界 `2×` 突发毛刺，且已超限拒绝的请求不膨胀当前桶计数），配合精确到解封秒数的本进程 `rateShadow` 减少重复访问 Redis。
- `bg:{appID}:stat:h:<小时>`、`bg:{appID}:events`、`bg:{appID}:eventq`：按小时统计计数、实时事件流与待落库事件有界队列。
- `bg:admin:session:<hash>`：管理后台会话、会话版本号、CSRF 令牌与空闲/绝对过期时间。

**业务后端签名与 KEK 保护**：每个应用拥有公开的 `app_key` 和一组或多组密钥对（`secret_id` + `secret_key`）。调用 `/v1/verify` 时 `secret_key` 不出网，请求携带 `X-BG-Secret-Id`、时间戳、nonce 与覆盖原始请求体字节的 `BG1-HMAC-SHA256` 签名；gateway 先对单 IP 验签失败限流，再校验 ±300 秒时间窗与签名，验签通过后记录 `bg:nonce:<secret_id>:<nonce>` 防重放。应用密钥、TOTP 密钥与告警渠道凭据均由环境变量注入的 `BOTGUARD_SECRET_KEK`（轮换期兼容 `BOTGUARD_SECRET_KEK_PREVIOUS`）以 AES-256-GCM 加密存库。

**告警 Webhook 防 SSRF**：管理后台向通用 Webhook 发送告警时不跟随重定向，且在建连前校验解析出的目标 IP；默认（`Alert.AllowPrivateWebhook: false`）拒绝回环、私网（RFC1918 / IPv6 ULA）与 CGNAT 地址，防止后台配置被用于探测内网；接收端确需部署在内网时可显式开启 `Alert.AllowPrivateWebhook: true`，而链路本地与云元数据地址（`169.254.0.0/16`、`fe80::/10`）始终硬性封禁。

**发布包 Ed25519 签名校验**：发布流程用离线私钥（`tools/releasesign`）对目标版本标签与 `checksums.txt` 生成 `checksums.txt.sig`。运维脚本 `botguard upgrade` 在配置了发布公钥（`/etc/botguard/release-pubkey`、环境变量 `BOTGUARD_RELEASE_PUBKEY` 或脚本内置 `DEFAULT_RELEASE_PUBKEY`，支持逗号/换行分隔多公钥轮换）时，会在校验 SHA-256 和解压前调用 `botguard-ctl verify-release` 核验绑定目标版本号的 Ed25519 签名，阻止篡改归档或把旧版本签名重放到新版本标签；设置 `BOTGUARD_REQUIRE_SIGNATURE=1` 可强制要求签名存在且通过校验。

Lua 脚本统一使用 `EVAL` 而非 `EVALSHA`，避免 Redis 重启后 `NOSCRIPT` 触发 go-zero 熔断器；Redis < 7.2 需设 `DisableIdentity: true`。

## 7. 风控、内存困难 PoW 与防护边界

风控全部采用可解释、可审计的确定性规则：

- **名单与阈值**：按应用匹配 `botguard_list_entry`（封禁网段直接 403 `IP_FORBIDDEN`；白名单网段免除交互升级但仍走无感 PoW + 后端 `/v1/verify`，并在 `risk_reasons` 中标记 `IP_ALLOWLISTED`）。每个应用可单独覆盖 `risk_medium` / `risk_high` 分数阈值。
- **双算法多子题 PoW**（算法与参数由服务端写入签名 challenge，客户端无法降级）：
  - `sha256-target-v1`：默认算法（k 道独立子题 + 256 位数值阈值 target，Web Worker 并行求解，把单题耗时的长尾 p99 压平），服务端校验近似零成本。
  - `argon2id-target-v1`（`Challenge.Argon2id`）：纯标准库实现的 RFC 9106 内存困难工作量证明。开启后**仅对高风险请求（`high`）与进入被刷模式（`APP_UNDER_ATTACK`）的应用签发**（白名单 IP 保持 `sha256-target-v1`），迫使每个哈希尝试分配并读写指定内存块（如 4 MiB × 2 轮），大幅压缩 GPU / 原生代码的批量算力优势。由于服务端校验同样需要内存和 CPU，solve 严格按“先限流 → 验 challenge 签名与过期 → `SET NX` 消耗单次提交机会 → 非阻塞全局并发与内存准入控制（`pow.VerifierLimiter`：`MaxConcurrent`、`MaxMemoryMB`）→ Argon2id 校验”执行；校验槽位或内存达到上限时立即返回 `503 SERVICE_UNAVAILABLE` 而不排队阻塞，彻底阻断伪造 solve 的放大攻击。
- **20 种交互题型、莫拉维克 1-Tap 直觉题、多背景源预生成池与 L4 双轮异构追问**：
  - **题型矩阵（20 款，按三大异构感知族组织）**：
    1. **运动学拖拽族**：`slider`（±7px 容差、双假缺口羽化滑块）、`rotate`（±10° 容差、相机水平居中无接缝三维重力地标旋转转正）、`jigsaw`（6px 物理切缝 + 温和块级曝光推理拼图）、`slider_orbit`（±9.5px 容差、65°~110° 中低角速度二次贝塞尔曲线轨道 + 严格保留同朝向假缺口防轮廓匹配）；
    2. **静态直觉与空间认知族**：`shadow_anomaly`（3D 全局假影子一击立辨，`targets=1`）、`hybrid_pop`（高低频解耦背景巨像跃出，`targets=1`）、`gabor_pop`（V1 同向波纹闭合圆环跃出，`targets=1`）、`click_text`（2~3 字点选）、`click_order`（成语半填空锚点语序点选）、`click_icon`（2~3 图标柔和描边点选）、`trace_end`（4 丝带大角度穿插 + 高亮起点双外圈追踪）、`mirror`（日常非对称剪影 ±45° 镜像辨别）、`click_shape`（1~4 点感数区图形点选）、`clock`（全数字/四刻正立表盘读数）、`grid_count`（2×3 六宫格 ≤4 图形计数）、`spatial`（6~7 图形拉大间距空间邻接推理）、`gestalt`（2×3 放大 1.3× 格式塔错觉与三维绳圈拓扑选格）、`spatial_3d`（≤12 字精简题干纯 Go 光线投射三维空间推理，中风险自动避开、锁定于高风险与堡垒档）；
    3. **动态时空族**：`motion`（192×120×10 帧 @ 18fps 刚性散斑迷彩图标一击跃出，`3.7~4.2px/帧`，单目标纯跃出与多矢量剪切背景双子模式，`targets=1`）、`slit_scan`（224×140×12 帧 @ 20fps 全画布百叶窗狭缝动态透视，~73% 遮挡 + 同色系柔和木纹色带，`targets=1`）。
    `PuzzlePool` 后台预生成池同时覆盖内置三模式（`mixed` / `photo` / `procedural`）与活跃自定义背景图应用的微型环形池，降低洪峰下的 `CAPACITY_DEGRADED` 降级率。
  - **L4 安全等级（`security_level`）**：`standard`（默认单轮自适应）、`strict`（第 1 轮命中 GUI Agent 推理停顿 `AGENT_REASONING_PAUSE`、挑题 `CHALLENGE_GRINDING`、轨迹平滑 `TRAJECTORY_SMOOTH`、Fitts 异常 `CLICK_PATH_SUSPICIOUS`、按压异常 `DWELL_SUSPICIOUS`、跨会话拆解 `SESSION_MISMATCH` 或高风险时，在 `/v1/solutions` 返回 `{"step_up": true, "challenge": ...}` 原地无缝追问第 2 轮异构题型）、`fortress`（禁用无感与 `fallback`、收紧触屏容差，第 1 轮从配置的运动学拖拽族 + 静态直觉高防族中随机抽题（不含 `slider_orbit`，除非去掉它就凑不出两个感知族），第 2 轮强制跨感知族切换至动态时空族 `motion/slit_scan` 或异构高防题，实现真人点两下 `~2.4 秒` 丝滑过关、AI 双轮联合突破率 `< 0.5%`）。`risk_level` 保持 `"low" | "medium" | "high"` 三值契约不变，极高危在 `risk_reasons` 中附加 `CRITICAL_RISK`。
- **客户端与服务端交叉抗 AI / 反伪装信号**：
  - 浏览器零 PII 环境与运动学探针：除 `WEBDRIVER`、`HEADLESS_UA`、`SOFTWARE_GL`、`CDP`、`NATIVE_TAMPERED` 外，组件在 DedicatedWorker 中交叉比对 `WorkerNavigator` 与主线程环境（命中 `WORKER_MISMATCH`），采集触屏/点击按压驻留时长 `dwell_ms`（识别 `< 6ms` 或机器零方差注入 `DWELL_SUSPICIOUS`）与面板展开至首次移动延迟 `first_move_ms`（识别多模态 Agent 1.8–15s 截图推理死寂期后突发连击 `AGENT_REASONING_PAUSE`），并校验拖动粗糙度（`TRAJECTORY_SMOOTH`）与鼠标/触屏 Fitts 定律路径特征（`CLICK_PATH_SUSPICIOUS`）。
  - 动态信号封装 v2（`Risk.UnsealedSignalsScore`）：从 gateway `/sdk/v1/signals.js` 加载组件时，信号使用按小时 HKDF 派生密钥封装为 `v2` 封套——`/v1/challenges` 携带 60 秒无状态客户端时间戳窗口防抓包重放，`/v1/solutions` 额外将 `challenge_id` 纳入 HMAC AAD 防跨挑战移植，并在 `sealedState` 中校验 `UA / TLS / Client-Hints / 封装连续性`（跨会话拆解打码命中 `SESSION_MISMATCH`，缺失信号强制补计 `NO_SIGNALS`）。
  - 服务端不可伪造观测信号：IP / 网段 / `bgi1` 意图近期失败与高频请求（`IP_RECENT_FAILURES`、`PREFIX_RECENT_FAILURES`、`IP_HIGH_RATE`、`INTENT_HIGH_RATE`、`INTENT_RECENT_FAILURES`）、连续弃答挑题（`CHALLENGE_GRINDING`）、请求头 `Sec-CH-UA*` / `Sec-Fetch-Mode` 与 `User-Agent` 矛盾（`CLIENT_HINTS_MISMATCH`）、可信反向代理传入的 `X-BG-TLS-Fingerprint`（`TLS_UA_MISMATCH`）与 `X-BG-ASN-Class` 机房网络标记（`idc` / `hosting` / `datacenter` / `cloud` 命中 `IDC_NETWORK` +25 分）、签发到提交跨网段（`IP_CHANGED`）或同网段换精确出口（`EXACT_IP_CHANGED`）以及解题过快（`SOLVE_TOO_FAST`）。
  - 业务核验换网段与精确出口 IP 锁定（`VERIFY_IP_CHANGED` / `EXACT_IP_CHANGED` / `reject_exact_ip_change`）：业务后端调用 `/v1/verify` 附带真实访客 `client_ip` 时，未开启 `reject_exact_ip_change` 的普通 action 在跨 `/24`（`/48`）时于 `risk_reasons` 追加 `VERIFY_IP_CHANGED`，在同 `/24`（`/48`）内精确出口桶（IPv4 `/32`、IPv6 `/64`）变化时追加 `EXACT_IP_CHANGED`（各语言 SDK `IPChanged()` 与 `RejectIPChange` 均统一识别）；开启 `reject_exact_ip_change` 的高敏 action 则采用 fail-closed 策略，无论核验漏传 `client_ip` 还是签发/解题/核验任一环节精确出口变化，均在消费前直接返回 `200 Rejected: VERIFY_IP_CHANGED`（不消耗原 token）。

**防护边界**：任何验证码与 PoW 的作用都是抬高自动化攻击成本、把廉价脚本挡在门外，不能单独作为“真人身份证明”。Origin / CORS 仅约束浏览器，非浏览器脚本可伪造 Origin；高风险与无障碍备用凭证返回通过时，业务后端必须按 Step-Up 规则追加短信/二次认证，敏感业务副作用仍须由业务数据库唯一键保证最终幂等。
