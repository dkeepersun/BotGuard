# 管理后台（admin-web）

状态：**已实现**。日期：2026-10-21。

管理后台是运营 BotGuard 的主入口，可以替代大部分 `botguard-ctl` 操作。`botguard-ctl` 保留给迁移、创建首个管理员、应急处理等脚本化场景。

## 1. 部署与安全基线

- 独立进程 `cmd/admin-web`，默认 8091 端口，建议只在内网或 VPN 内开放。界面用 Go 服务端渲染（`html/template`）加 PearAdmin（Layui），静态资源全部内嵌，不依赖任何 CDN。
- 配置项：数据库（默认 SQLite，可选 MySQL，见 README）、Redis、`BOTGUARD_SECRET_KEK`（加密新建的密钥对和 TOTP 密钥）、gateway 的公开地址（用于生成接入代码）、会话时长、可信代理、Cookie 是否只走 HTTPS。
- 认证：
  - 用户名 + 密码，密码用 PBKDF2-SHA256（60 万次迭代，16 字节随机盐）存储；
  - 可选 TOTP 二次验证（RFC 6238，30 秒步长，允许前后各 1 步，同一验证码不能重复使用）；
  - 登录失败按“IP”和“用户名”两个维度限流，5 分钟内超过 10 次就锁定，并写入审计。
- 会话：
  - 服务端会话存在 Redis，Cookie 只保存随机 ID 的明文；Cookie 设为 `HttpOnly`、`SameSite=Strict`，HTTPS 部署时加 `Secure`；
  - 会话记录带 HMAC 签名（密钥由 `BOTGUARD_SECRET_KEK` 派生），覆盖记录内容和它在 Redis 里的键：能写 Redis 的人伪造不了会话，也不能把别人的会话挪到自己的 Cookie 下。签名不对的记录按未登录处理。更换 KEK 会让所有人重新登录；没配置 KEK 时会话不签名，启动日志里有提醒；
  - 空闲 30 分钟、最长 8 小时过期；
  - 改密码、停用账号、修改角色时 `session_version` 加 1，该账号已有的会话全部失效。
- 写操作一律是 POST，并且必须同时满足：会话中的 CSRF token 匹配、`Origin` 与后台自身一致、具备相应权限。
- 安全响应头：CSP（只允许同源资源；Layui 需要内联样式，所以允许 `style-src 'unsafe-inline'`；内联脚本带每次请求生成的 nonce）、`X-Frame-Options: SAMEORIGIN`（PearAdmin 用同源 iframe 显示标签页）、`Referrer-Policy: same-origin`、`X-Content-Type-Options: nosniff`。

## 2. 角色与权限

内置三个角色，不提供自定义角色（以后需要时再加 `botguard_role` 系列表）：

| 角色 | 能做什么 |
|---|---|
| 超级管理员 `owner` | 全部操作，包括管理员账号、系统设置和版本更新 |
| 运维 `operator` | 应用、来源、action 策略、密钥对；查看统计、事件与审计 |
| 只读 `viewer` | 查看应用、统计、事件；看不到密钥对操作入口 |

每条路由在注册时声明所需权限；只在菜单上隐藏不算授权。

## 3. 功能

路由与权限一览（每条路由在注册时声明权限，见 `internal/adminweb/server.go`）：

| 路由 | 说明 | 权限 |
|---|---|---|
| `GET /login`、`POST /login`、`POST /logout` | 登录、退出 | 无 / 已登录 |
| `GET /`、`/console`、`/apps`、`/apps/:key`、`/apps/:key/backgrounds/:id`、`/stats`、`/signals`、`/events`、`/events/history`、`/preview`、`/api/preview`、`/system` | 查看页面与题型实时预览接口（`backgrounds/:id` 是上传的背景图） | view（所有角色） |
| `POST /apps/create`、`/apps/:key/update`、`/apps/:key/status`、`/apps/:key/origins/*`、`/apps/:key/actions/*` | 应用、来源、策略（含 `security_level`、`require_intent`、`reject_exact_ip_change`、`durable_consume`） | apps.manage |
| `POST /apps/:key/risk`、`/apps/:key/lists/add`、`/apps/:key/lists/remove`、`/apps/:key/policies/save`、`/apps/:key/policies/rollback` | 应用自定义风险阈值、IP/网段黑白名单、策略版本快照与一键回滚 | apps.manage |
| `POST /apps/:key/backgrounds/mode`、`/upload`、`/delete` | 背景来源、上传和删除背景图 | apps.manage |
| `POST /apps/:key/ui` | 外观与文案 | apps.manage |
| `POST /apps/:key/secrets/create`、`/rotate`、`/revoke` | 密钥对 | secrets.manage |
| `GET /audit` | 审计日志 | audit.view |
| `GET /admins`、`POST /admins/*` | 管理员 | admins.manage |
| `POST /system/update-check` | 立即检查新版本 | system.manage（仅超级管理员） |
| `POST /system/upgrade`、`GET /system/upgrade`、`GET /api/upgrade` | 一键升级：提交请求（需再次输入密码）、查看进度 | system.manage（仅超级管理员） |
| `GET /alerts`、`POST /alerts/save`、`/alerts/:id/status`、`/test`、`/delete` | 告警渠道与记录 | system.manage（仅超级管理员） |
| `GET /profile`、`POST /profile/*` | 个人设置 | 已登录 |

| 页面 | 内容 |
|---|---|
| 控制台 | 今日与近 24 小时的签发量、通过率、拦截量、verify 通过/拒绝；按题型、风险等级、原因码的分布；按小时的趋势图；各应用排行；gateway 与存储状态 |
| 应用管理 | 应用列表（搜索、状态）、新建、改名、启用/停用；详情页的标签：概览与接入代码、允许来源、action 策略（模式、L4 安全等级 `standard`/`strict`/`fortress`、全部 20 种交互题型多选、强制意图绑定、精确出口 IP 锁定、防双花账本、PoW 难度与预估耗时，以及 `< 0.7.0` 旧版组件流量提醒）、名单与风控（按应用覆盖风险阈值、IP/CIDR 黑白名单、策略版本快照与一键回滚）、密钥对（创建时弹窗只显示一次 secret_key、轮换、吊销）、背景图、外观与文案（见下文） |
| 数据统计 | 选择应用、时间范围（24 小时 / 7 天 / 30 天），看趋势与分布 |
| 风险信号 | 浏览器组件上报的各项信号的命中率、一台真实浏览器不该同时出现的“矛盾组合”、作答时发现的信号、输入方式，以及按应用的对比（见下文「风险信号」） |
| 事件 | 「实时」：最近的 solve 与 verify 事件（每个应用最近 2000 条，在 Redis 中），自动刷新；「检索」：数据库里保存的事件（默认 30 天），按时间、应用、阶段、结果或具体原因码、风险等级、风险原因、题型、action、客户端（IP 哈希）、request_id 查找（见下文「事件检索」）。两者都只有时间、action、题型、结果、原因码、风险等级、IP 摘要，没有 token 和请求内容 |
| 运行状况 | 各 gateway 每分钟上报的请求数、限流、503、降级、题库余量、协程数和内存（保留 24 小时）；近 60 分钟趋势；失联实例；异常记录。见 [deploy.md](deploy.md)「运行监控」 |
| 告警通知 | 添加、测试、停用告警渠道（钉钉、飞书、企业微信、通用 Webhook），选择每个渠道接收的内容；当前告警和最近 100 条记录。仅超级管理员，地址保存后不再显示。见 [deploy.md](deploy.md)「告警通知」 |
| 题型预览 | 直接调用服务端生成器（`/api/preview?kind=...`），现场生成全部 20 种交互题型（含无接缝三维旋转 `rotate`、宽切缝拼图 `jigsaw`、曲线轨道滑块 `slider_orbit`、穿插丝带追踪 `trace_end`、格式塔与拓扑选格 `gestalt`、3D 假影子立辨 `shadow_anomaly`、背景巨像跃出 `hybrid_pop`、波纹圆环跃出 `gabor_pop`、10 帧动态迷彩跃出 `motion`、12 帧百叶窗狭缝透视 `slit_scan`、三维空间推理 `spatial_3d` 等）的样例与答案标注；`/preview?bg=photo` 只用内置照片，`bg=procedural` 只用程序生成 |
| 审计日志 | 所有管理操作（含 `botguard-ctl`）：操作人、操作、对象、脱敏后的变更内容、IP、时间；可按人和操作筛选 |
| 管理员 | 新建、停用、重置密码、修改角色（仅超级管理员） |
| 个人设置 | 修改密码、绑定或解绑 TOTP |
| 系统状态 | 依赖检查、运行配置；版本更新：管理后台和各 gateway 的版本、最新正式版本（见下文「版本更新」） |

### 风险信号

用来回答“有没有人在伪造组件的上报”（[sdk-hardening.md](sdk-hardening.md) §6 第 2 步）。数字来自 Redis 的按小时计数，和统计报表一样可以按应用、24 小时 / 7 天 / 30 天查看：

- **环境信号、交互信号**：签发时组件上报的每一项（`webdriver`、`cdp`、`native_tampered`、点击前无移动等）命中了多少次，占带信号的签发多少。真实用户里通常只有零星命中。
- **矛盾组合**：单个信号都能骗过，组合起来就对不上：

  | 代码 | 组合 | 通常意味着 |
  |---|---|---|
  | `CDP_NO_WEBDRIVER` | 调试协议在控制页面，`webdriver` 却为 false | 隐身插件抹掉了 webdriver 标记；开着开发者工具的真人也会出现 |
  | `TAMPERED_NO_WEBDRIVER` | 原生函数被改写，`webdriver` 却为 false | 伪造 webdriver 的常见做法 |
  | `WORKER_NO_WEBDRIVER` | Worker 环境与主线程矛盾，`webdriver` 却为 false | 反检测脚本只篡改了主线程 `window.navigator`，漏掉了 `WorkerNavigator` |
  | `CANVAS_NO_WEBDRIVER` | Canvas 像素读回被注入噪声或改写，`webdriver` 却为 false | 指纹防关联浏览器或隐私噪声插件 |
  | `CLEAN_NO_MOVE` | 环境信号全部正常，鼠标点击前却没有移动 | 复制了真实浏览器的环境信号，再用脚本点击 |
  | `CLEAN_UNTRUSTED` | 环境信号全部正常，事件却由脚本派发 | 在真实浏览器里注入脚本模拟点击 |
  | `CLEAN_UA_MISMATCH` | 环境信号全部正常，页面上报的 UA 与请求头不一致 | 只改了 `navigator.userAgent` 或请求头中的一边 |
  | `CLEAN_NO_INTERACTION` | 环境信号全部正常，却没有任何交互记录 | 手工拼出的信号报告 |

  矛盾组合只用于统计，不加风险分：组合里的单个信号本来就各自计分。
- **作答时发现的信号**：通过或进入二轮追问的提交里，作答阶段新增的原因（拖动轨迹过于平滑 `TRAJECTORY_SMOOTH`、点击轨迹异常 `CLICK_PATH_SUSPICIOUS`、多模态 Agent 推理停顿 `AGENT_REASONING_PAUSE`、触屏按压驻留异常 `DWELL_SUSPICIOUS`、签发与提交会话不符 `SESSION_MISMATCH`、作答过快 `SOLVE_TOO_FAST`、跨网段 `IP_CHANGED` 或同网段换精确出口 `EXACT_IP_CHANGED` 等）占多少。轨迹平滑只对拖动类题型（`slider`、`slider_orbit`、`rotate`、`jigsaw`）判断，分母也只算这几种题型；`CLICK_PATH_SUSPICIOUS` 对点选与选格题的指针轨迹做 Fitts 定律与多段轨迹共线性检查。
- **按应用**：各应用的环境信号命中率、几个关键信号的占比和矛盾组合，矛盾组合多的在前。

矛盾组合持续上升、又集中在少数客户端（到「事件 → 检索」按风险原因和 IP 哈希查）时，再考虑 sdk-hardening.md §6 第 3 步。矛盾组合、输入方式和作答新增原因从 v0.8.0 开始统计，查询范围包含升级前的时段时占比会偏低。

### 事件检索

每次 verify、以及每道题真正判过对错的那次 solve 会记一条事件（过期、重复提交、限流、来源或格式不对的 solve 只计入统计，v0.8.1 起）。事件除了进 Redis 的最近列表，还会进一个按应用的 Redis 队列（`bg:{appID}:eventq`）。管理后台每 `EventLog.IntervalSeconds` 秒（默认 2）把队列里的事件批量写进数据库的 `botguard_event` 表（迁移 0010），「事件 → 检索」查的就是这张表：

- gateway 自己不写数据库：它可能只有只读的数据库账号，数据库变慢也不会拖慢验证请求。多个管理后台可以同时运行，从队列取事件是原子的，每条只会被写一次。
- 每个应用的队列最多 `EventQueueLimit` 条（`gateway.yaml`，默认 20000，设为 0 不排队）。管理后台停了太久或流量超出时，最旧的事件被丢弃并计数，检索页顶部会提示近 24 小时丢了多少条。统计报表的计数不受影响。
- 写库失败（例如 MySQL 还没执行 `botguard-ctl migrate up`）时，这批事件放回队列，下次再写。
- 结果按时间倒序，每页 50 条，用“更早的事件”翻页；不统计总数，免得在大表上全表扫描。默认查最近 24 小时，点 IP 哈希可以查这个客户端在保留期内的全部事件。
- 保留天数由 `Cleanup.EventDays` 控制（默认 30），见下文「数据清理」。按每天 10 万次验证估算，每天约 20 万行、40 MB 左右。

### 名单与风控

应用详情页的「名单与风控」标签（`/apps/:key?tab=policy`）提供应用级风险阈值覆盖和 IP/网段黑白名单，约 10 秒内随应用缓存同步到所有 gateway 实例：

| 设置 | 说明 |
|---|---|
| 风险阈值（`risk_medium` / `risk_high`） | 留空或填 `0` 使用网关全局 `Risk.MediumThreshold`（默认 30）与 `Risk.HighThreshold`（默认 70）；自定义时须同时填写并满足 `1 ≤ risk_medium < risk_high ≤ 101` |
| IP / 网段名单 | 支持单个 IPv4/IPv6 地址（自动规范化为 `/32` 或 `/128`）或 CIDR 网段（如 `198.51.100.0/24`、`2001:db8::/48`）、可选有效期（小时）与备注；每个应用最多 200 条生效中的规则 |

- **优先级与语义**：重叠网段同时匹配时，**封禁（`block`）始终优先于放行（`allow`）**。`block` 在签发和提交时直接拒绝（403 `IP_FORBIDDEN`）；`allow` 免除交互题与风险升级（固定无感基础 PoW、`risk_level: low`），仍签发真实的一次性 token 供业务服务端 `/v1/verify` 核验，并在 `risk_reasons` 带上 `IP_ALLOWLISTED`。
- **审计与命令行**：所有变更与审计同事务写入（`app.risk`、`list.add`、`list.remove`，审计筛选分组「黑白名单」）。命令行对应 `botguard-ctl app risk -app <key> [-medium N -high M]` 与 `botguard-ctl list add|remove|show`。

### 背景图

应用详情页的「背景图」标签决定所有题型的背景从哪里来，约 10 秒内对新签发的验证生效：

| 设置 | 说明 |
|---|---|
| 出题背景 | 混合（默认，照片与程序生成的图案各占一半）、只用照片、只用程序生成 |
| 使用内置照片 | 默认勾选。内置 57 张 CC0（公有领域）风景照，来源见 `internal/service/imagegen/photos/photos.json` |
| 自定义照片 | 每个应用最多 50 张，JPEG、PNG 或 WebP，至少 640×400，单张不超过 10 MB，一次可以选多张。上传后按 16:10 居中裁切、缩放到 720×450 并重新压缩，EXIF 等元数据不保留；同一张图不能重复上传 |

没有任何照片可用（只用照片但取消了内置照片，又没有上传）时一律用程序生成。

**安全提示**：内置照片随源码公开，攻击者可以拿到全部原图，把题目图片和原图比对来定位缺口和文字。每张照片出题时都会随机裁切、扭曲、调色并叠加纹理，能增加比对的难度，但不能消除（实测见 [challenge-catalog.md](challenge-catalog.md) §8）。安全要求高的应用请上传自己的照片并取消勾选内置照片，照片不要公开在网站上。

上传的照片存在数据库里（`botguard_app_background`），gateway 按应用缓存在内存中，上传或删除后自动重新加载。`PuzzlePool` 预生成题库同时覆盖内置三种背景模式（混合、只用照片、只用程序生成）并为近期活跃的自定义背景应用维护有界微型环形池，池空时回退现场生成（约 3–6 ms）。上传、删除和修改设置都记入审计日志（操作分组「背景图」）。

### 外观与文案

应用详情页的「外观与文案」标签设置该应用组件的默认外观，组件加载时从 gateway 读取（`GET /v1/ui`，约 1 分钟内生效），不需要改业务页面的代码：

| 设置 | 说明 |
|---|---|
| 语言 | 简体中文（默认）、繁體中文、English、跟随浏览器。题目提示也跟着变；英文不出文字点选和语序点选 |
| 主题 | 浅色（默认）、深色、跟随系统 |
| 主色、圆角 | 按钮、滑块等的颜色（#rrggbb）；入口框和面板的圆角（0–24 像素） |
| 文案 | 入口标题、入口副标题、加载中、通过后、滑块标题、滑块轨道提示、点选标题，每条最多 60 个字符，不能含 `<` `>`；只在上面设置的语言下显示（默认或跟随浏览器时按简体中文），其他语言的页面仍用组件自带的文案 |

页面代码里自己设置的选项（`lang`、`theme`、`accent`、`radius`、`texts`）优先于这里。组件 0.4.0 起支持；gateway 托管的 `/sdk/v1/` 脚本随服务端升级，npm 安装的组件要升级到 0.4.0。修改记入审计日志（操作分组「外观与文案」）。

### 版本更新

管理后台每 `Update.IntervalHours` 小时（默认 6）查一次 GitHub 上的最新正式版本（`api.github.com/repos/dkeepersun/BotGuard/releases/latest`，不含预发布），只取版本号和发布页地址，不发送这台服务器的任何信息。

- 有更新的版本时，超级管理员在控制台看到提示，「系统状态 → 版本更新」显示新版本、发布时间、更新说明链接和各安装方式的升级命令；超级管理员可以点「立即检查」（一分钟内只查一次）。运维和只读角色只能在系统状态页看到版本信息。
- gateway 每分钟上报运行状况时带上自己的版本，系统状态和运行状况页列出各实例的版本；有实例与管理后台版本不同时，控制台提示超级管理员。v0.5.0 及更早的 gateway 不上报版本，显示为“未上报”。管理后台启动后还没有上报过的实例显示为“等待上报”，不算版本不一致：升级会同时重启 gateway 和管理后台，gateway 每分钟才上报一次，在它第一次上报之前，读到的还是重启前那个进程的版本。一两分钟后恢复正常比较。
- 源码编译的开发构建没有正式版本号，不和发布版本比较。
- 服务器不能或不应访问 GitHub 时，在 `admin-web.yaml` 里设 `Update.Check: false`；`Update.URL` 可以改为同一 API 的镜像地址。
- 升级方法见 [deploy.md](deploy.md)「升级」；deb/rpm 和发布包安装可以一键升级（下一节）。

### 一键升级

deb/rpm 包和发布包安装的 Linux 服务器（systemd），「系统状态 → 版本更新」有「升级到 vX.Y.Z」按钮，超级管理员再次输入密码后提交。之后自动完成：下载并校验、备份、替换程序、迁移数据库、重启 gateway 和管理后台、确认两个服务都就绪，进度页实时显示状态和日志；整个过程通常一分钟以内，期间验证服务短暂不可用。每次提交记一条审计日志（操作「一键升级」）。

管理后台本身不升级：它以 `botguard` 用户运行，没有替换程序和重启服务的权限。分工如下：

1. 管理后台把请求（只有版本号和操作人）写到 `/var/lib/botguard/update-request`；
2. `botguard-update.path` 发现文件后，以 root 启动 `botguard-update.service`，执行 `botguard self-update`；
3. `self-update` 以 `botguard` 用户的身份读取并删除请求，只接受 GitHub 上的最新正式版本、而且比当前版本新的版本号（上次没做完的升级可以再次提交同一版本），管理后台被攻破也不能指定旧版本、预发布或其他内容；
4. deb/rpm 安装用 `dnf` / `apt-get` 升级（包管理器校验 GPG 签名，包的安装后脚本负责备份、迁移和重启）；发布包安装用 `botguard upgrade`（校验 `checksums.txt`）；
5. 状态和日志写在 `/var/lib/botguard-update/`（root 所有，`botguard` 组只读），管理后台据此显示进度。服务重启后，进度页自动恢复并显示新版本。

说明：

- 这两个单元由 `botguard install-systemd` 安装（deb/rpm 包安装和升级时会自动执行）；源码、Docker 和 macOS 安装没有一键升级，页面上显示升级命令。不想提供按钮时，在 `admin-web.yaml` 设 `Update.OneClick: false`。
- 按钮只升级管理后台所在的这台服务器；其他运行 gateway 的服务器，在各自服务器上执行升级命令。
- 升级失败时进度页显示原因和日志末尾，`/var/lib/botguard-update/update.log` 是完整日志。备份或迁移失败时不重启，旧版本继续服务；处理后再次提交，或在服务器上执行 `sudo botguard finish-upgrade`。退回旧版本见 [deploy.md](deploy.md)「退回旧版本」。
- 提交后 2 分钟没有被处理，说明服务器上的 `botguard-update.path` 没有运行，页面会提示。可以用 `sudo systemctl status botguard-update.path` 查看，或重新执行 `sudo botguard install-systemd --user botguard` 恢复。

## 4. 统计数据从哪来

gateway 在签发、solve、verify 时更新 Redis 计数，写入失败不影响主流程，只记日志：

- `bg:{appID}:stat:h:<yyyymmddHH>`：按小时的 hash，字段如 `issue:slider`、`solve_ok:rotate`、`solve_fail:ANSWER_INVALID`、`verify_pass`、`verify_reject:TOKEN_EXPIRED`、`risk:high`、`reason:WEBDRIVER`；风险信号页用到的 `combo:<代码>`、`combo_any`（至少一种组合的签发）、`signals_flagged`、`pointer:<输入方式>`、`activation:auto`、`solve_reason:<代码>`、`solve_ok_drag`；以及队列丢弃数 `events_dropped`。保留 32 天。
- `bg:{appID}:events`：最近事件列表（LPUSH + LTRIM 2000），每条是脱敏后的 JSON：IP 只存加盐哈希的前 12 位，不存 token、签名或请求体。
- `bg:{appID}:eventq`：等待写入数据库的事件，内容同上，最多 `EventQueueLimit` 条，7 天没有新事件就过期（见上文「事件检索」）。

统计是近似值：Redis 写入失败时会少计。不用于计费。

## 5. 审计

`botguard_audit_log` 由迁移 0005 建立。仓储层的写操作在同一个事务里写入审计记录：业务变更提交了，审计一定在；业务变更失败，就不会留下审计。审计记录的操作人：后台操作为 `admin:<用户名>`，命令行操作为 `cli:<系统用户名>`。变更内容会脱敏，`secret_key`、密码、TOTP 密钥永远不写进审计。

审计日志默认保留 180 天，由后台的定期清理删除，见下一节。

## 6. 数据清理

管理后台启动后立即清理一次，之后每 `Cleanup.IntervalMinutes` 分钟（默认 60）一次：

| 数据 | 默认保留 | 配置项 |
|---|---|---|
| 审计日志 | 180 天 | `Cleanup.AuditLogDays` |
| 宽限期已结束或已吊销的密钥对 | 30 天 | `Cleanup.RetiredSecretDays` |
| solve 与 verify 事件 | 30 天 | `Cleanup.EventDays` |
| 已过期的 IP/网段名单规则 | 过期后 7 天 | 随任意启用清理项自动执行 |
| 已过期的防双花核验账本记录（`botguard_consumed_token`） | 超过 `expires_at` 即清理 | 随任意启用清理项自动执行 |

- 天数为 0 表示永久保留；`Cleanup.Enabled: false` 关闭清理。
- 每次最多删除 1000 行，分批进行，不会长时间锁住 SQLite。删除后执行 `PRAGMA incremental_vacuum` 归还空间，并截断 WAL 文件。
- 清理不写审计；有删除时在日志中记一行数量。「系统状态」页显示当前使用的数据库和清理策略。
- 不运行后台的部署，可以用 `botguard-ctl data purge [-audit-days 180] [-secret-days 30] [-event-days 30]` 配合 cron 定时执行。

## 7. 首次使用

SQLite（默认）不需要迁移，第一次运行任一程序时自动建表；MySQL 先执行 `bin/botguard-ctl migrate up`。

```sh
bin/botguard-ctl admin create -username admin -role owner   # 生成随机初始密码，只显示一次
make admin                                                  # http://127.0.0.1:8091
```

忘记密码：`botguard-ctl admin reset-password -username admin`。这个命令会重新生成密码，并让该账号所有已登录的会话失效。
