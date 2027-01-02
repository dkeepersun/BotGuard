# 部署与运维

安装方法见 [install.md](install.md)。本文说明 Linux 服务器上安装后的目录、配置修改、日常运维、升级和反向代理，以及不用安装脚本的手动部署。macOS 本机安装的目录和区别见 [install.md 的 macOS 一节](install.md#macos)，管理命令相同。

## 目录与文件

除 Docker 外，各种安装方式的目录结构相同：

| 位置 | 内容 |
| --- | --- |
| `/opt/botguard/` | 程序：`bin/`（gateway、admin-web、botguard-ctl）、`scripts/botguard.sh`、配置样例 `configs/` |
| `/usr/local/bin/botguard`（deb/rpm 包为 `/usr/bin/botguard`） | 指向 `scripts/botguard.sh` 的链接，下文的 `botguard` 命令 |
| `/etc/botguard/gateway.yaml`、`admin-web.yaml` | 服务配置 |
| `/etc/botguard/botguard.env` | 密钥和数据库连接，权限 0600，格式见 `deploy/botguard.env.example` |
| `/etc/botguard/release-pubkey`（可选） | `botguard upgrade` 校验发布包 `checksums.txt.sig` 用的 Ed25519 公钥（`id:base64`，支持逗号或换行分隔多把公钥轮换；也可写在 `botguard.env` 的 `BOTGUARD_RELEASE_PUBKEY`） |
| `/var/lib/botguard/botguard.db` | SQLite 数据库，只有 `botguard` 用户可读写 |
| `/etc/systemd/system/botguard-gateway.service`、`botguard-admin-web.service` | systemd 服务，由 `deploy/systemd/botguard.service.tmpl` 生成 |
| `/etc/systemd/system/botguard-update.path`、`botguard-update.service` | 管理后台一键升级（deb/rpm 和发布包安装），见 [admin.md](admin.md)「一键升级」 |
| `/var/lib/botguard/update-request` | 管理后台提交的升级请求，处理后即删除 |
| `/var/lib/botguard-update/` | 一键升级的状态 `status.json` 和最近一次的日志 `update.log`，root 所有，`botguard` 组只读 |
| `/var/backups/botguard/` | 备份，每份一个目录，只有 root 能读，见「备份与恢复」 |
| journald | 日志：`botguard logs gateway` 或 `journalctl -u botguard-gateway` |

两个服务都以 `botguard` 系统用户运行。`botguard ctl` 也会切换到这个用户执行，因此用 root 运行命令不会产生服务读写不了的文件。

`botguard` 查找配置的顺序：环境变量 `BOTGUARD_CONF_DIR` / `BOTGUARD_ENV_FILE`，然后是 `/etc/botguard/`，最后是程序目录下的 `configs/` 和 `.env`（本机开发用）。`botguard help` 会显示当前使用的是哪一份。

## 修改配置

修改 `/etc/botguard/` 下的文件后执行 `sudo botguard restart` 生效。常见修改：

| 需求 | 做法 |
|---|---|
| 更换公开地址或监听地址 | `sudo botguard init --public-endpoint https://captcha.example.com --listen 127.0.0.1` |
| gateway 前面有 nginx | `botguard.env` 的 `BOTGUARD_TRUSTED_PROXIES` 填 nginx 的地址，同机时填 `127.0.0.1/32,::1/128`，见下文「前置 nginx」 |
| 使用其他机器上的 Redis | 两个 yaml 的 `Redis.Host` |
| Redis 设了密码（`requirepass`） | `botguard.env` 的 `BOTGUARD_REDIS_PASSWORD`。Docker 部署由安装脚本自动生成；本机安装用的是系统自带的 Redis，脚本不改它的配置，和其他程序或其他用户共用时建议自己设上 |
| 使用 MySQL | `botguard.env` 的 `BOTGUARD_DB_DRIVER='mysql'`、`BOTGUARD_DB_DSN='user:pass@tcp(host:3306)/botguard'`，再执行 `sudo botguard migrate` |
| 开启高风险内存困难 PoW 或未封装信号加分 | `gateway.yaml` 的 `Challenge.Argon2id`（高风险与被刷模式签发 `argon2id-target-v1`）、`Risk.UnsealedSignalsScore`（页面引用 `/sdk/v1/` 时对未封装明文信号加分） |
| 允许告警 Webhook 发往内网地址 | `admin-web.yaml` 的 `Alert.AllowPrivateWebhook: true`（默认 `false` 拦截私网/回环地址防 SSRF） |
| 调整限流、验证难度、数据保留天数 | `gateway.yaml` 的 `RateLimit`、`Risk`，`admin-web.yaml` 的 `Cleanup`，每一项都有注释 |

`botguard init` 只会创建缺少的文件，已有的文件只修改参数里指定的项，密钥不会被重新生成。

**不要修改 `BOTGUARD_SECRET_KEK`。** 数据库里的应用密钥用它加密，改了之后已有的密钥对全部无法使用。确实需要更换时，按下文「更换 KEK」操作。

## 日常运维

```bash
botguard status                    # 版本、两个服务的状态和 /readyz
sudo botguard restart              # 重启全部；restart gateway 只重启一个
sudo botguard stop / start
botguard logs gateway -n 300 -f    # 查看日志
sudo botguard ctl app list         # 执行任意 botguard-ctl 命令，自动加载 botguard.env
sudo botguard ctl action set -app app_xxx -action transfer -security-level fortress -require-intent -reject-exact-ip -durable-consume
sudo botguard ctl policy save -app app_xxx -note "上线前基线策略"
sudo botguard ctl policy list -app app_xxx
sudo botguard ctl policy rollback -app app_xxx -id 1
sudo botguard ctl admin reset-password -username admin
```

也可以直接使用 systemd：

```bash
sudo systemctl restart botguard-gateway botguard-admin-web
journalctl -u botguard-gateway -f
```

服务崩溃后 systemd 会在 5 秒后自动拉起；2 分钟内连续失败 5 次就停止重试（通常是配置或密钥错误），修复后执行 `sudo botguard restart`。

`status` 中 `/readyz` 返回的状态：`ready` 表示正常；`store_unavailable` 表示数据库或 Redis 不可用；`schema_outdated` 表示库结构比程序旧（MySQL 部署忘记迁移）。

数据和日志不会无限增长：管理后台每小时清理过期的审计日志、已失效的密钥对及 `botguard_consumed_token` 中已过期的核验账本记录（也可手动执行 `sudo botguard ctl data purge`），Redis 中的数据都会自动过期，日志由 journald 轮转。

### 备份与恢复

```bash
sudo botguard backup               # 备份数据库和配置，服务不用停
sudo botguard restore              # 列出备份
sudo botguard restore 20270105T020000Z-v0.8.2-manual
```

需要 v0.8.2 及以上。每份备份是 `/var/backups/botguard/` 下的一个目录（macOS 和源码开发在程序目录的 `backups/`，可以用 `BOTGUARD_BACKUP_DIR` 改），包含 `botguard.db`、`config/`（两个 yaml 和 `botguard.env`）和 `VERSION`。

- **备份里有密钥**，并且和数据库在同一块磁盘上。请定期复制到别的机器，并像 `botguard.env` 一样保管。手动备份不会自动删除。
- `restore` 会停止服务，检查备份是否完整，换入数据库，迁移到当前程序的库结构，再启动并确认就绪。原来的数据库改名为 `botguard.db.before-restore-<时间>`，留在同一目录，确认没问题后自行删除。检查没通过时不改动任何数据。
- 默认只恢复数据库。备份里的 KEK 和现在的不同时会拒绝，因为应用密钥解不开；加 `--with-config` 同时恢复配置和密钥。
- **恢复到新机器**：安装同一版本或更新的版本，把备份目录复制过去，执行 `sudo botguard restore /路径/备份目录 --with-config`。
- **定时备份**：新建 `/etc/cron.d/botguard-backup`，内容为 `0 3 * * * root /usr/bin/botguard backup`（发布包安装是 `/usr/local/bin/botguard`），末尾要有换行。手动备份不会自动清理，请自己定期删除旧的。
- 在脚本里执行 `restore` 时加 `-y` 跳过确认。
- **不要只复制 `botguard.db`**：最近的写入可能还在旁边的 `botguard.db-wal` 里，单独复制会丢数据。
- **MySQL** 部署的备份只有配置，数据库请用 `mysqldump --single-transaction` 备份、用 `mysql` 导入。
- Redis 中只有限流计数、一次性 token 和统计等临时数据，不需要备份。
- Docker 部署见 [install.md](install.md)「Docker」。

## 升级

| 安装方式 | 命令 |
|---|---|
| deb / rpm 包 | `sudo apt-get install --only-upgrade botguard` 或 `sudo dnf upgrade botguard` |
| 发布包 | `sudo botguard upgrade`（最新版）或 `sudo botguard upgrade v0.3.1` |
| 源码 | `sudo botguard update`（git pull、编译、备份、迁移、重启） |
| Docker | 重新执行安装命令；手动部署的见 [install.md](install.md)「Docker」 |

有新版本时，管理后台的控制台会提示超级管理员，「系统状态」页列出管理后台和各 gateway 的版本（见 [admin.md](admin.md)「版本更新」）。deb/rpm 和发布包安装的服务器还可以在「系统状态」页一键升级，效果和下表的命令相同，见 [admin.md](admin.md)「一键升级」。

升级会自动完成：校验下载文件、备份、替换程序、迁移数据库、重启服务，最后确认两个服务的 `/readyz` 都是 `ready`。配置和数据保持不变。新版本需要修改配置时，会写在 Release 说明里。

- `upgrade` 先校验 `checksums.txt`（配置了发布公钥 `/etc/botguard/release-pubkey`、`BOTGUARD_RELEASE_PUBKEY` 或 `DEFAULT_RELEASE_PUBKEY` 时，在校验 SHA-256 与解压前会先下载 `checksums.txt.sig` 并通过 `botguard-ctl verify-release` 核验绑定版本标签的 Ed25519 签名；设置 `BOTGUARD_REQUIRE_SIGNATURE=1` 可强制要求签名校验），不通过就立即放弃，不改任何文件；文件通过改名替换，运行中的服务不受影响。
- **升级前自动备份**（Docker 除外，见 [install.md](install.md)「Docker」）数据库和配置到 `/var/backups/botguard/<时间>-<旧版本>-auto`，保留最近 5 份。备份失败就不迁移、不重启。确定不需要时设 `BOTGUARD_SKIP_BACKUP=1`。**MySQL 部署只备份配置**，升级前请自己用 `mysqldump` 备份数据库。
- **备份或迁移失败时不重启**，正在运行的旧版本继续服务；新版本没有就绪时命令报错退出。`botguard status` 会提示升级没有完成，处理好之后执行 `sudo botguard finish-upgrade` 接着做。发布包和源码安装也可以重新执行升级命令；deb/rpm 不行，包管理器认为已经装好，不会再做任何事。
- deb/rpm 升级遇到上面的问题时，`apt` / `dnf` 本身仍显示成功（否则会影响这台机器上其他软件的安装），请看输出里的提示或执行 `botguard status`。
- 迁移只向前，旧程序不能直接用迁移过的数据库，见下文「退回旧版本」。
- SQLite 部署在服务启动时自动迁移。MySQL 部署由 `upgrade` / `update` 先执行 `botguard-ctl migrate up`，再重启服务；库结构落后时 gateway 的 `/readyz` 返回 `schema_outdated`，不会接收流量。确定没有新迁移时，可以设 `BOTGUARD_SKIP_MIGRATE=1` 跳过。
- 多台 gateway 共用一个 MySQL 时，先迁移，再逐台替换 gateway。迁移完成到旧 gateway 下线之间，旧版本可能不认识新的配置值（例如旧版会把 `interactive` 模式当作无感处理），这段时间应尽量短。

### 退回旧版本

先恢复升级前的备份，不启动服务，再装旧程序。备份之后产生的配置改动和事件会丢失。

1. **deb/rpm 先下载旧版本的安装包**（软件源里只有最新版），确认下载成功再往下做，恢复之后服务是停着的。文件在 [Releases](https://github.com/dkeepersun/BotGuard/releases)，arm64 机器把 `amd64` 换成 `arm64`、`x86_64` 换成 `aarch64`：

   ```bash
   curl -fLO https://github.com/dkeepersun/BotGuard/releases/download/v0.8.2/botguard_0.8.2_amd64.deb
   curl -fLO https://github.com/dkeepersun/BotGuard/releases/download/v0.8.2/botguard-0.8.2-1.x86_64.rpm
   ```

2. 恢复数据库。不带参数时列出备份，名称里有版本号：

   ```bash
   sudo botguard restore
   sudo botguard restore 20270105T020000Z-v0.8.2-auto --no-start
   ```

3. 装旧程序，会自动启动服务，按安装方式三选一：

   ```bash
   sudo botguard upgrade v0.8.2                                             # 发布包
   sudo apt-get install --allow-downgrades ./botguard_0.8.2_amd64.deb       # deb
   sudo dnf downgrade ./botguard-0.8.2-1.x86_64.rpm                         # rpm
   ```

### 从 v0.3.x 升级到 v0.6.0

可以直接升级，不用逐个版本升。v0.3 的管理后台还没有新版本提示和一键升级，这一次在服务器上执行命令：

| 安装方式（有 `/opt/botguard/PACKAGED` 的是 deb/rpm 包） | 命令 |
|---|---|
| deb 包 | `sudo apt-get update && sudo apt-get install --only-upgrade botguard` |
| rpm 包 | `sudo dnf upgrade botguard` |
| 发布包 | `sudo botguard upgrade v0.6.0`，然后 `sudo botguard install-systemd --user botguard` |
| Docker | `.env` 里写死了 `BOTGUARD_VERSION=0.3.0` 时改成 `0.6.0`（或删掉这一行），再 `docker compose pull && docker compose up -d` |

- **发布包要多执行一步**：v0.3 的 `upgrade` 只替换文件，不会安装一键升级用的 `botguard-update.path` / `botguard-update.service`。升级后执行一次 `install-systemd`（`--user` 是服务的运行用户，安装脚本默认 `botguard`，可以用 `systemctl show -p User botguard-gateway` 查看），以后就能在「系统状态」页一键升级。deb/rpm 包的安装后脚本会自动执行这一步。
- **迁移**：这段区间只有 0007（action 的「允许页面指定题型」开关）。SQLite 在启动时自动迁移，MySQL 由升级命令先执行 `migrate up`。
- **配置不用改**：v0.4–v0.6 新增的配置项（按网段限流、连续失败封禁、降级工作量下限、`Update`）都有默认值，`/etc/botguard` 里的旧配置照常可用。Redis 设了密码时，在 `botguard.env` 加 `BOTGUARD_REDIS_PASSWORD`，没设就不用管。
- **验证**：`sudo botguard status` 显示 v0.6.0、两个服务就绪；管理后台「系统状态」列出各 gateway 的版本。

升级后行为上的变化：

1. **页面上的 `kinds` / `levels` 默认不生效**（v0.4）：被忽略，改按 action 策略出题。需要的 action 在后台勾选「允许页面指定题型」（`botguard ctl action set -client-kinds`）。打开后 `kinds` / `levels` 谁都能写，机器人也能每次只要列表里最简单的题型，只在确实需要的 action 上打开。
2. **高风险请求不再给无障碍备用路径**（v0.4），照样出列表中最难的题型。
3. **按网段限流和连续失败封禁**（v0.5）：同一网段（IPv4 /24、IPv6 /48）每个应用每分钟最多 300 道图片题，跨应用每分钟最多签发 1200 次，同一 IP 在 10 分钟内失败 20 次后签发返回 429。大量用户共用出口 IP（公司、学校、运营商 NAT）时，按需调高 `gateway.yaml` 的 `RateLimit.InteractivePerPrefixPerMinute`、`RateLimit.ChallengePerPrefixPerMinute`、`Risk.FailureBlockThreshold`。
4. **新题型要手动开启**（v0.6）：已有 action 的题型不变，新建 action 默认只勾 8 种。时钟读数、镜像辨别、九宫格计数需要浏览器组件 0.3.0 及以上：用 gateway 托管脚本（`/sdk/v1/`）的页面随服务端升级；用 npm 安装组件的先升级到 `@botguard/browser@0.3.0` 再勾选。仍有旧组件请求时，应用的「验证策略」页会提醒。见 [challenge-catalog.md](challenge-catalog.md) §7.5。
5. **以后的升级**（v0.6）：管理后台提示新版本；deb/rpm 包和发布包（做了上面的 `install-systemd`）可以在「系统状态」页一键升级。按钮只升级管理后台所在的服务器，其他运行 gateway 的服务器在各自机器上执行升级命令。

PHP、Laravel、Go SDK 不需要跟着升级。

### v0.6.1 之后的行为变化

下一个版本（照片背景、多语言、被刷模式）升级后：

1. **题目背景默认混用照片**：所有应用默认“照片与程序生成各半”，照片来自内置的 57 张 CC0 风景照。不想要照片的应用在「背景图」标签改为“只用程序生成”。安全要求高的应用上传自己的照片并取消内置照片，见 [admin.md](admin.md)「背景图」。gateway 和管理后台的程序各增大约 5 MB，内存多约 30 MB（照片解码后缓存）。
2. **迁移 0008、0009**：背景设置和上传的照片、外观与文案。SQLite 启动时自动迁移，MySQL 由升级命令先执行 `migrate up`。
3. **浏览器组件 0.4.0**：新增语言、主题、圆角和文案。gateway 托管的 `/sdk/v1/` 脚本随服务端升级；npm 安装的组件不升级也照常工作（拿到简体中文提示），只是用不了新选项和后台的「外观与文案」。
4. **被刷模式**：某个应用两分钟内图片题答错 100 次以上、且占图片题答题数七成以上时（不出图就通过的不计），该应用 15 分钟内所有请求的风险等级上调一级（低风险也要做题）。平时失败就多的大流量应用，按需调高 `gateway.yaml` 的 `Risk.AttackFailures`；设为 0 关闭。见 [challenge-types.md](challenge-types.md) §5.1。
5. **新的风险原因码**：`CDP`、`NATIVE_TAMPERED`、`TRAJECTORY_SMOOTH`、`APP_UNDER_ATTACK`，会出现在 verify 的 `risk_reasons` 里。按原因码做二次判断的业务方可以把它们加进规则。

### 从 v0.7.x 升级到 v0.8.0

v0.8.0（事件入库、风险信号页、收紧验证规则）升级后：

1. **迁移 0010**：新增事件表 `botguard_event`。SQLite 启动时自动迁移，MySQL 由升级命令先执行 `migrate up`。
2. **事件写进数据库**：gateway 把每次 solve 和 verify 的事件放进 Redis 队列，管理后台每 2 秒写入数据库，保留 30 天（`admin-web.yaml` 的 `Cleanup.EventDays`）。数据库按每天 10 万次验证估算每天多约 40 MB；用量大的部署可以调短保留天数，或在 `admin-web.yaml` 设 `EventLog.Enabled: false`、在 `gateway.yaml` 设 `EventQueueLimit: 0` 关闭。Redis 每个应用最多多占约 20000 条事件（约 6 MB），只在管理后台停止期间才会积满。
3. **gateway 仍然不写数据库**，只读账号照常可用；写数据库的是管理后台，它本来就需要写权限。
4. **配置不用改**：新增的配置项都有默认值。
5. **被刷模式只统计图片题**：失败次数和占比都不再计入不出图就通过的请求，平时答错就多的应用可能更容易进入被刷模式，按需调高 `gateway.yaml` 的 `Risk.AttackFailures`。
6. **三类凭证必须再验一次**：备用方式（`fallback`）、容量降级、高风险。verify 照常返回通过，直接调用接口的业务方要自己判断，规则见 [contract-v1.md](../api/contract-v1.md) 的“需要再验一次”。PHP SDK 从 0.1.2 起可用 `$result->stepUp()`；Go 中间件和 Laravel 包默认已拦下，行为不变。
7. **一道题的已提交标记多留 1 秒**：避免有效期最后一秒重复提交，接入方不用改。

### 从 v0.8.0 升级到 v0.8.1

修复版，没有新迁移，配置不用改也能运行。升级后：

1. **事件每道题只记一条**：过期、重复提交、被限流、来源或格式不对的请求不再写进事件列表，只计入统计；以前反复提交同一道过期的题就能冲掉真实事件。提交接口的限流也提前到了过期检查之前。
2. **触屏点选不再误拒**：答错后自动换的题、嵌入式（inline）的题，触屏答案不再按鼠标规则校验。gateway 托管的 `/sdk/v1/` 脚本随服务端升级；npm 安装的 `@botguard/browser` 要升级到 0.5.1，才能修好答错后换题的情况。
3. **被刷模式更难被单个来源触发**：同一网段（IPv4 /24、IPv6 /48）的失败最多计入 `Risk.AttackFailures` 的十分之一，也就是至少要有十个网段；计算失败占比时不算失败最多的那个网段；PoW 不对不再计入。进入被刷模式后，该应用所有验证的 PoW 都至少乘以 `Risk.HighDifficultyFactor`（默认 4），固定出题和无感两种方式也会生效。
4. **反向代理的地址可以写在环境变量里**：`BOTGUARD_TRUSTED_PROXIES`。Docker 部署重新执行安装命令时会补上这一项，并更新 `compose.yml`（只执行 `docker compose pull` 不会更新它，这一项也就不生效）；端口只绑定本机的部署会自动信任同机代理。本机安装的旧配置见下文「前置 nginx」。
5. **PHP SDK 0.1.2**：首页和 README 的示例用到的 `$result->stepUp()` 从这个版本开始提供，直接使用 PHP SDK 的项目请升级。Laravel 包不受影响。
6. **Go SDK 的 `WithRequestID`**：不要返回客户端传来的值（例如 `Idempotency-Key` 请求头），否则一个 token 可以反复通过。用到的项目请检查，见 [Go SDK 文档](../packages/go/README.md)。
7. **Go 和依赖的安全更新**：用 Go 1.26.12 构建。

### 从 v0.8.1 升级到 v0.8.2

升级和备份的可靠性。没有新迁移，配置不用改。

1. **升级前自动备份、升级后确认就绪**，失败可以接着做，见上文。新增 `botguard backup`、`botguard restore`、`botguard finish-upgrade`。
2. **这一次升级只有 deb/rpm 会自动备份。** 发布包（包括一键升级）和源码部署仍由 v0.8.1 的脚本执行，从下一次升级开始才会自动备份；Docker 部署只在新版本带有迁移时备份旧库，这一版没有。`botguard backup` 要 v0.8.2 才有，Linux 上用发布包或源码安装、使用默认目录和 SQLite 的，升级前可以这样备份：

   ```bash
   sudo botguard stop
   sudo sh -c 'umask 077; tar -czf /root/botguard-before-v0.8.2.tar.gz -C / etc/botguard var/lib/botguard'
   sudo botguard start
   ```

   macOS 备份程序目录下的 `etc` 和 `data`。MySQL 部署请自己用 `mysqldump --single-transaction` 备份数据库。
3. SQLite 启动时如果有待执行的迁移，会先把旧库备份到数据库所在目录的 `backups/before-<迁移编号>.db`，保留 3 份，所以磁盘上要留出数据库大小的空间。备份失败只记日志，不影响启动；手动执行 `botguard-ctl migrate up` 时则不迁移。

### 从 v0.8.2 升级到 v0.9.0

v0.9.0 包含三项向前数据库迁移（`0011`–`0013`）及告警通知、应用级名单与策略快照回滚、业务意图预签发绑定、持久化防双花核验账本、内存困难 PoW 和多语言官方服务端 SDK。所有新增配置项均有向后兼容默认值，`/etc/botguard/` 下的既有配置文件无需改动即可直接升级。

1. **数据库迁移 `0011`、`0012`、`0013`**：
   - 一次性完成三项向前迁移：
     - `0011`：新增告警渠道表 `botguard_alert_channel`；
     - `0012`：新增按应用 IP/CIDR 名单表 `botguard_list_entry`，以及 `botguard_app` 的自定义中/高风险阈值列 `risk_medium`、`risk_high`；
     - `0013`：`botguard_app_action` 新增 `require_intent`、`durable_consume` 列（默认均为关闭 `0`，不影响现有应用），并新增策略快照表 `botguard_policy_snapshot` 与防双花核验账本表 `botguard_consumed_token`。
   - **执行方式**：SQLite 部署在启动时自动备份旧库（`backups/before-<迁移编号>.db`）并完成迁移；MySQL 部署由 `sudo botguard upgrade`（或 `update`）自动先执行 `migrate up` 再重启服务（手动替换二进制升级时请先运行 `botguard-ctl migrate up`）。
   - **MySQL 账号权限说明**：全部 action 保持 `durable_consume` 默认关闭时，`gateway` 仍然不写数据库，只读数据库账号照常可用；一旦为某个 action 开启了 `durable_consume`，MySQL 部署中 `gateway` 所用的数据库账号必须具备 `botguard_consumed_token` 表的读写（`SELECT` / `INSERT`）权限。
2. **告警通知与通用 Webhook 默认防 SSRF（`Alert.AllowPrivateWebhook`）**：
   - 升级后不会自动发送任何消息，需超级管理员在管理后台「系统管理 → 告警通知」手动添加钉钉、飞书、企业微信或通用 Webhook 渠道才生效，见下文「告警通知」。
   - 通用 Webhook 渠道默认拒绝发往回环、私网（RFC1918 / IPv6 ULA）与 CGNAT 地址（DNS 解析结果同样校验，且不跟随 HTTP 重定向）以防止 SSRF；若告警接收端部署在公司内网，请在 `admin-web.yaml` 中显式设置 `Alert.AllowPrivateWebhook: true`（链路本地与云元数据网段 `169.254.0.0/16`、`fe80::/10` 始终禁止）。
3. **按应用 IP/CIDR 名单、自定义风险阈值与策略版本快照回滚（`policy save|list|rollback`）**：
   - 可在管理后台应用的「名单与风控」页，或使用 `botguard ctl list`、`botguard ctl app set-risk` 为单个应用配置精确 IP / CIDR 封禁或白名单（支持过期时间，重叠网段封禁优先）与独立中/高风险阈值（默认 `0` 沿用 `gateway.yaml` 全局阈值）。
   - 修改风控阈值、允许来源、action 策略或 IP 名单前后，可在管理后台「名单与风控 → 策略版本快照与回滚」或命令行保存快照并一键回滚（每个应用保留最近 50 份快照，回滚时在单事务内自动生成 `回滚前自动快照`、递增策略版本并写入审计日志）：
     ```bash
     sudo botguard ctl policy save -app app_xxx -note "大促风控收紧前"
     sudo botguard ctl policy list -app app_xxx
     sudo botguard ctl policy rollback -app app_xxx -id 3
     ```
4. **预签发业务意图绑定（`-require-intent` / `bgi1`）与持久化防双花核验账本（`-durable-consume`）**：
   - **强制业务意图绑定（`-require-intent`）**：可在后台应用 action 设置或执行 `sudo botguard ctl action set -app <app_key> -action <名称> -require-intent`（关闭传 `-require-intent=false`）开启。开启后前端必须携带业务后端 `signIntent` 离线签发的 `bgi1` 意图票据请求 `/v1/challenges`，且后端 `/v1/verify` 必须核对同一业务主体（`intent` / `intent_hash`，原始 PII 在业务服务端本地做 SHA-256 摘要，不会发往网关），否则拒绝（签发缺失/无效返回 `403 INTENT_REQUIRED` / `INTENT_INVALID`，核验主体不匹配返回 `200 INTENT_MISMATCH`）。
   - **持久化防双花核验账本（`-durable-consume`）**：可在后台或执行 `sudo botguard ctl action set -app <app_key> -action <名称> -durable-consume` 按高价值 action 开启。开启后 `/v1/verify` 通过数据库 `botguard_consumed_token` 闭合 Redis 主从异步复制故障切换时的 token 重放窗口（已过期的记录由管理后台每小时自动清理；MySQL 权限要求见上文第 1 条）。
5. **高风险内存困难 PoW（`Challenge.Argon2id`，默认关闭）**：
   - `gateway.yaml` 的 `Challenge.Argon2id.Enabled` 默认 `false`；开启后仅对高风险请求和处于被刷模式的应用签发 RFC 9106 `argon2id-target-v1`（白名单 IP 保持 `sha256-target-v1`），服务端由 `MaxConcurrent`（`0` 为 CPU 核数）与 `MaxMemoryMB` 做非阻塞并发和内存上限保护（超限直接返回 `503`，不排队）。通过 npm 静态打包 `@botguard/browser` 的站点请先升级至 `0.6.0` 再开启；引用 gateway `/sdk/v1/` 脚本的站点随服务端自动升级。
6. **信号按小时轮换封装（`Risk.UnsealedSignalsScore`，默认 `0`）与新增抗 AI / 跨网段原因码**：
   - gateway 托管的 `/sdk/v1/signals.js` 会按小时派生轮换密钥对浏览器信号加密认证（`signals_sealed`）。`Risk.UnsealedSignalsScore` 默认 `0`（兼容 npm 静态打包的明文 `signals`）；当业务页统一加载 `/sdk/v1/` 脚本时可设为 `30`，使直接发送明文 JSON 信号的脚本命中 `UNSEALED_SIGNALS`。
   - `verify` 返回的 `risk_reasons` 新增抗 AI 自动化与跨网段原因码：`WORKER_MISMATCH`、`MEDIA_MISMATCH`、`CANVAS_TAMPERED`、`CLIENT_HINTS_MISMATCH`、`TLS_UA_MISMATCH`（需可信代理透传 `X-BG-TLS-Fingerprint`，见下文「前置 nginx」）、`UNSEALED_SIGNALS`、`CLICK_PATH_SUSPICIOUS`、`IP_ALLOWLISTED`，以及核验请求传入 `client_ip` 且与解题网段不同时的 `VERIFY_IP_CHANGED`。按原因码做二次风控判断的业务方可将它们纳入规则。
7. **托管组件升级至 `0.6.0`、新增 Node.js / Python / Java 17+ 官方服务端 SDK 与发布包 Ed25519 离线验签（`BOTGUARD_RELEASE_PUBKEY` / `verify-release`）**：
   - gateway 托管的 `/sdk/v1/` 组件随服务端升级至 `0.6.0`（支持 `argon2id-target-v1`、点选/九宫格轨迹采集、`signals_sealed` 轮换封装与 `intent` 业务意图属性）；使用 npm 打包且需启用 Argon2id 或 `bgi1` 意图绑定的前端项目请升级 `@botguard/browser` 至 `0.6.0`。
   - 新增零第三方运行时依赖的官方服务端 SDK：`@botguard/node`（`0.1.0`）、`botguard`（Python `0.1.0`）与 `io.botguard:botguard-sdk`（Java 17+ `0.1.0`）；同时 `botguard/php-sdk`（`0.2.0`）、`botguard/laravel`（`0.5.0`）及 Go SDK（`packages/go/v0.4.0`、`gin/v0.3.0`、`gozero/v0.3.0`）同步支持 `client_ip` 与 `bgi1` 意图签发/核验（未启用新特性的现有 SDK 接入无需强制跟着升级），管理后台「接入代码」页提供全部语言示例。
   - `botguard upgrade` 支持通过 `/etc/botguard/release-pubkey` 或 `BOTGUARD_RELEASE_PUBKEY`（或脚本内固化的 `DEFAULT_RELEASE_PUBKEY`）调用 `botguard-ctl verify-release` 离线校验绑定版本标签的 `checksums.txt.sig`（设置 `BOTGUARD_REQUIRE_SIGNATURE=1` 可强制要求签名校验）。

### 从 v0.9.0 升级到 v0.10.0

v0.10.0（L4 / Fortress 多轮异构防御、20 种交互题型含 5 款莫拉维克 1-Tap 直觉题、双 key 滑动窗口限流与全链路抗多模态 Agent 加固）包含一项向前数据库迁移（`0014`）。所有新增配置项与策略列均带向后兼容默认值，`/etc/botguard/` 下的既有配置文件与存量服务端 SDK 接入无需改动即可直接升级。

1. **数据库迁移 `0014`**：
   - `botguard_app_action` 新增安全等级列 `security_level`（默认 `'standard'`，可选 `'strict'` / `'fortress'`）与精确出口 IP 锁定列 `reject_exact_ip_change`（默认 `0`）。SQLite 部署在启动时自动备份并迁移；MySQL 部署由 `sudo botguard upgrade`（或 `update`）自动先执行 `migrate up` 再重启服务。
   - 策略版本快照（`policy save|list|rollback`）同步涵盖每个 action 的 `security_level` 与 `reject_exact_ip_change`（回滚旧快照时自动按默认值 `'standard'` / `false` 兼容恢复）。
2. **既有题型无损减负重构 + 九款 L4 高防高效题型（含 5 款莫拉维克 1-Tap 直觉题，共 20 种）**：
   - **零前端改动即刻生效**：`slider`（±7px 容差）、`rotate`（±10° 容差、无外圈接缝三维重力地平线转正）、`jigsaw`（6px 物理网格切缝 + 温和块级曝光）与全部传统点选/选格题全面瘦身减负；所有存量 `0.1.0`–`0.6.0` 前端组件无需升级即可直接受益。
   - **九款 L4 新题型（需浏览器组件 `0.7.0+`）**：新增曲线轨道滑块 `slider_orbit`（±9.5px 容差、65°~110° 中低角速度 + 同朝向假缺口）、穿插磨砂丝带追踪 `trace_end`（4 丝带 + 高亮起点双外圈）、格式塔错觉与三维绳圈拓扑选格 `gestalt`（2×3 放大）、5 款莫拉维克 System-1 一击直觉题（`shadow_anomaly` 3D 假影子立辨、`hybrid_pop` 高低频背景巨像跃出、`gabor_pop` V1 同向波纹圆环跃出、`motion` 10 帧 @ 18fps 动态迷彩图标跃出、`slit_scan` 12 帧 @ 20fps 全画布百叶窗狭缝透视）以及三维空间推理 `spatial_3d`（中风险随机抽题自动避开 `spatial_3d`）。引用 gateway 托管 `/sdk/v1/` 脚本的页面随服务端自动升级至 `0.7.0`；使用 npm 静态打包的站点请先升级 `@botguard/browser` 至 `0.7.0` 再为线上 action 勾选这 9 款 L4 题型（管理后台会按 `widget` 版本提示仍在使用 `< 0.7.0` 组件的流量占比）。
   - **多背景源预生成题库（`PuzzlePool`）**：后台预生成池扩展为同时覆盖内置三种背景模式（`mixed` / `photo` / `procedural`）与活跃自定义背景图应用的环形缓冲池，大幅降低高防应用在突发流量下的 `CAPACITY_DEGRADED` 降级。
3. **L4 安全等级（`-security-level`）与精确出口 IP 锁定（`-reject-exact-ip`）**：
   - 可在管理后台应用「验证策略」或命令行按 action 配置：
     ```bash
     sudo botguard ctl action set -app app_xxx -action login -security-level strict
     sudo botguard ctl action set -app app_xxx -action transfer -security-level fortress -require-intent -reject-exact-ip -durable-consume
     ```
   - `strict` 档平时保持单轮，当第 1 轮作答命中 GUI Agent 推理死寂（`AGENT_REASONING_PAUSE`）、反复弃答挑题（`CHALLENGE_GRINDING`）、轨迹平滑、Fitts 异常、触屏按压驻留异常（`DWELL_SUSPICIOUS`）、跨会话拆解（`SESSION_MISMATCH`）或高风险时，对 `0.7.0+` 组件在 `/v1/solutions` 原地无缝下发第 2 轮异构题型（`step_up: true`）；`fortress` 档禁用无感与 `fallback` 并强制执行两轮异构挑战。
   - **注意 `-reject-exact-ip` 的 fail-closed 约束**：一旦为某个 action 开启 `reject_exact_ip_change`，业务服务端调用 `/v1/verify` **必须**传入真实访客 `client_ip`；漏传 `client_ip` 或签发/解题/核验任一环节的精确出口桶（IPv4 `/32`、IPv6 `/64`）变化，均在消费前直接返回 HTTP 200 `Rejected: VERIFY_IP_CHANGED`（不消耗原 token）。未开启该开关时，传入 `client_ip` 且同 `/24`（`/48`）内精确出口变化会在 `PASS` 的 `risk_reasons` 中追加 `EXACT_IP_CHANGED`。
4. **双 key Lua 滑动窗口限流、反挑题与可信代理 `X-BG-ASN-Class`**：
   - 网关限流器由单桶固定窗口升级为“上一时间窗剩余权重 + 当前时间窗”双 key Lua 滑动窗口，消除整分边界 `2×` 突发毛刺，且已超限拒绝的 `429` 请求不会膨胀当前窗口计数。
   - 新增连续弃答反挑题计数（默认连续 5 次未核销命中 `CHALLENGE_GRINDING` +50 分锁定最难题，12 次直接 `429`）、`bgi1` `intent_hash` 维度频控与失败熔断（`INTENT_HIGH_RATE`、`INTENT_RECENT_FAILURES`）、网段失败熔断 `Risk.PrefixFailureBlockThreshold`（默认 60）以及 `v2` 60 秒时间窗 + `challenge_id` 绑定信号封套（向下兼容 `v1`）。
   - 可信反向代理除 `X-BG-TLS-Fingerprint` 外，现可通过 `X-BG-ASN-Class` 透传客户端网络类型（如 `idc` / `hosting` / `datacenter` / `cloud`，见下文「前置 nginx」），命中机房网络记 `IDC_NETWORK`（+25 分）。
   - `/v1/verify` 的 `risk_level` 严格保持 `"low" | "medium" | "high"` 三值契约不变（极高危在 `risk_reasons` 中附加 `CRITICAL_RISK`）；全部 6 款服务端 SDK 同步导出 `EXACT_IP_CHANGED` 并在 `IPChanged()` / `RejectIPChange` 中自动识别。
5. **升级服务端 SDK 的行为变化（node `0.2.0`、php-sdk `0.3.0`、laravel `0.6.0`、Go 核心包 `v0.5.0`、java `0.2.0`）**：
   - `ipChanged()` / `IPChanged()` 现在也把同网段内的精确出口变化（`EXACT_IP_CHANGED`）算作 IP 变化。已开启 `reject_ip_change`（Laravel）或 `RejectIPChange`（Go 中间件）、或自行按 `ipChanged()` 拒绝的业务，升级 SDK 后可能比以前拦得更多：运营商 CGNAT、多出口办公网的访客会在同一 `/24` 内换 IP。升级后先观察拒绝量；只想拦跨网段变化时，改为直接检查 `risk_reasons` 里的 `IP_CHANGED` / `VERIFY_IP_CHANGED`。
   - 不升级 SDK 也能继续使用 v0.10.0 的 gateway，只是 `ipChanged()` 不识别 `EXACT_IP_CHANGED`。

### 更换 KEK

1. 生成新值：`echo "k1:$(openssl rand -base64 32)"`（`k1` 换成新的编号，例如 `k2`）。
2. 在 `botguard.env` 中把旧值移到 `BOTGUARD_SECRET_KEK_PREVIOUS`，新值写进 `BOTGUARD_SECRET_KEK`，然后 `sudo botguard restart`。
3. 在管理后台或用 `botguard ctl secret rotate` 轮换所有应用的密钥对。
4. 全部轮换完成后，清空 `BOTGUARD_SECRET_KEK_PREVIOUS` 并重启。

管理员的动态码（TOTP）密钥也用 KEK 加密。清空旧值之前，开启了动态码的管理员需要重新设置动态码，否则这些账号的动态码将无法验证。

告警渠道的地址也用 KEK 加密，管理后台带着新旧两个值启动时会自动换用新值，不用处理。

## 运行监控

gateway 自己统计接口请求、错误码（限流 429、服务不可用 503 等）、图片题降级次数和题库余量，有两种看法：

- **管理后台「数据分析 → 运行状况」**：每台 gateway 每分钟往 Redis 写一条摘要（保留 24 小时），页面显示近 60 分钟的趋势、各实例的最近上报时间（超过 3 分钟没有上报标为失联）和异常记录。多台 gateway 共用一个 Redis 即可，不用额外部署。
- **Prometheus 指标**：`gateway.yaml` 的 `DevServer` 在 `127.0.0.1:6470/metrics` 导出 `botguard_gateway_requests_total`、`botguard_gateway_errors_total{code}`、`botguard_gateway_degraded_total{cause}`、`botguard_gateway_puzzle_pool_ready{kind}`，以及 go-zero 自带的 `http_server_requests_*` 和 Go 运行时指标。这个端口没有认证，只监听本机或内网地址；pprof 默认关闭。同一台机器跑多个 gateway 时给每个配不同端口。

**异常记录**：某一分钟出现 503、出现降级，或限流拒绝达到 `Monitor.RateLimitedPerMinute`（默认 300）时，记一条异常，显示在「运行状况」页，并写入 gateway 的错误日志（日志目录下的 `error.log`，级别 `alert`，内容以 `health anomaly` 开头）。要收到通知，见下文「告警通知」。

| 异常 | 常见原因 | 处理 |
| --- | --- | --- |
| 服务不可用（503） | Redis 或 MySQL 故障、连接数打满、慢查询 | 看「系统状态」的依赖检查和 gateway 日志 |
| 容量降级 | 某个应用超过 `RateLimit.InteractivePerAppPerMinute`，或图片生成满载且题库为空 | 确认是否被攻击；正常流量就调高配额、调大 `PuzzlePool` 或加机器 |
| 限流激增 | 单个 IP 刷接口，或 nginx 后面没配 `TrustedProxies`，所有用户共用一个 IP | 先检查 `TrustedProxies`；确认是攻击就在 nginx 或防火墙封 IP |

实例名默认是 `主机名:端口`，可以用 `Monitor.Instance` 指定。

### 告警通知

超级管理员在管理后台「系统管理 → 告警通知」添加渠道后，出现问题和恢复时会发消息。支持钉钉、飞书、企业微信的群机器人和通用 Webhook，最多 10 个渠道，每个渠道可以选择接收哪些内容。没有渠道时不发送。

| 告警 | 什么时候发 |
| --- | --- |
| 依赖故障 | 数据库、Redis、库结构或 gateway 的 `/readyz`（`BOTGUARD_GATEWAY_URL`）异常超过 1 分钟 |
| gateway 失联 | 某个实例约 5 分钟没有上报。10 分钟内有新名称的实例接替时不算失联。自己编排容器时请固定主机名或设置 `Monitor.Instance`，否则停机更久后重建会误报 |
| 服务不可用、容量降级、限流激增 | 与上面的异常记录相同 |
| 应用被刷 | 某个应用进入被刷模式，见 [challenge-types.md](challenge-types.md) §5.1 |

- 同一个问题只通知一次，一直没恢复时每 6 小时提醒一次（`Alert.RemindHours`，0 为不提醒）；消失 5 分钟后发送恢复通知。同时出现的多个问题合并成一条消息。
- 发送失败会自动重试，间隔从 30 秒逐步加长到 5 分钟，失败原因显示在告警通知页。问题恢复时仍没送达的，之后 1 小时内继续尝试，只发一条恢复消息。
- **检查由管理后台执行，管理后台或整台服务器停机时发不出告警。** 请另外用外部监控检查 gateway 的 `/healthz`。
- 主动下线一台 gateway 时会收到一次失联告警，24 小时后不再提醒。
- 部署了多个管理后台时只有一个负责发送；它停止后，其他的约 90 秒后接手。Redis 故障期间无法协调，每个管理后台都会发，可能收到重复消息；这期间重启管理后台，会忘记已经发过的告警，可能重复通知或缺少恢复通知。如果 Redis 的数据丢失，丢失前约 30 秒内刚发出的告警也可能没有恢复通知。
- 管理后台要能访问机器人的地址；需要代理时，在 `botguard.env` 设 `HTTPS_PROXY`；Docker 部署在 `.env` 设 `BOTGUARD_HTTPS_PROXY`（需要新版 `compose.yml`）。
- **通用 Webhook 默认禁止内网地址（防 SSRF）**：默认拒绝回环、私网（RFC1918 / IPv6 ULA）和 CGNAT 地址（DNS 解析结果同样校验，且不跟随 HTTP 重定向）。若 Webhook 接收端在内网，请在 `admin-web.yaml` 中设 `Alert.AllowPrivateWebhook: true`；链路本地与云元数据地址（`169.254.0.0/16`、`fe80::/10`）始终禁止访问。
- 渠道地址和签名密钥用 `BOTGUARD_SECRET_KEK` 加密保存在数据库里，保存后不再显示。
- 消息里有实例名、应用名称和 app_key、gateway 地址，没有访客的 IP 和验证内容。

检查间隔和开关在 `admin-web.yaml` 的 `Alert` 里，旧配置没有这一段时使用默认值（开启，每 30 秒检查一次）。

**各渠道的设置**：钉钉的安全设置选“加签”并把密钥填到“签名密钥”，或选“自定义关键词”并填 `BotGuard`；飞书开启“签名校验”时填上密钥；企业微信只需要地址。

**通用 Webhook** 收到的是 `POST` JSON，返回 2xx 表示成功，不跟随重定向：

```json
{
  "source": "botguard",
  "site": "https://gw.example.com",
  "sent_at": 1800000000,
  "text": "BotGuard 告警\n…",
  "alerts": [
    { "status": "firing", "rule": "dependency", "key": "dependency:Redis", "title": "Redis 异常",
      "detail": "无法连接（会话与统计不可用）", "started_at": 1799999940 }
  ]
}
```

`status` 是 `firing`（出现）、`reminder`（仍未恢复）或 `resolved`（恢复，另带 `ended_at`）；`rule` 是 `dependency`、`gateway_lost`、`unavailable`、`degraded`、`rate_limited`、`attack`，测试消息是 `test`。填了签名密钥时带两个请求头：`X-BotGuard-Timestamp`（Unix 秒）和 `X-BotGuard-Signature`，后者是以密钥对 `时间戳 + "\n" + 原始请求体` 计算的 HMAC-SHA256（十六进制小写）。接收方应核对签名，并拒绝时间戳相差太大的请求。同一条消息可能重复送达，`firing` 和 `resolved` 可以用 `key`、`status` 和 `started_at` 去重；`reminder` 每次提醒这三项都相同，不要这样去重。

## 前置 nginx

gateway 和 admin-web 建议都放在 nginx 后面，由 nginx 负责 TLS、慢速客户端和第一层限流。程序本身也有兜底：请求头必须在 5 秒内收完、整个请求 10 秒内收完、请求头不超过 64 KiB、空闲连接 120 秒后关闭；按 IP 的限流在 Redis 计数，已经超限的 IP 在本进程内直接拒绝，不再访问 Redis；库里不存在的 app_key 和 secret_id 每个进程每秒最多查 20 次数据库（每 10 秒从库里加载一次已有 key 的清单，新建的 key 最多 10 秒后可用，和应用缓存一致）。

必须同时配置可信代理：`botguard.env` 的 `BOTGUARD_TRUSTED_PROXIES`，逗号分隔，nginx 与 gateway 同机时填 `127.0.0.1/32,::1/128`；gateway 和管理后台共用。v0.8.0 及更早安装的 `gateway.yaml`、`admin-web.yaml` 里写的是 `TrustedProxies: []`，要改成 `TrustedProxies: ["${BOTGUARD_TRUSTED_PROXIES}"]`，或直接把地址写进去。Docker 见 [install.md](install.md)「Docker」。不配时所有用户的 IP 都是 nginx 的地址，共用一份限流额度，几个用户就会把所有人限住；gateway 发现这种情况时，每 10 分钟在错误日志里提示一次（`X-Forwarded-For … ignored`）。

参考配置（gateway，按实际流量调整数值）：

```nginx
# http 块
limit_req_zone  $binary_remote_addr zone=bg_req:20m rate=20r/s;
limit_conn_zone $binary_remote_addr zone=bg_conn:20m;

upstream botguard_gateway {
    server 127.0.0.1:8090;
    keepalive 64;
}

# server 块
client_header_timeout 10s;
client_body_timeout   10s;
send_timeout          10s;
client_max_body_size  64k;     # gateway 最大请求体 32 KiB

location / {
    limit_req  zone=bg_req burst=40 nodelay;
    limit_conn bg_conn 20;
    limit_req_status  429;
    limit_conn_status 429;

    proxy_pass http://botguard_gateway;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $remote_addr;   # 前面还有 CDN 时改用 $proxy_add_x_forwarded_for，并把 CDN 网段加进 TrustedProxies
    # 若边缘代理/模块支持提取客户端 TLS 指纹（如 JA4）或 GeoIP2 ASN 网络分类（如 idc / hosting / datacenter / cloud / residential），
    # 可通过以下请求头传给 gateway 识别脚本 TLS 栈（TLS_UA_MISMATCH）与机房代理（IDC_NETWORK）；
    # 没有采集能力时清空这两个请求头，避免信任链上游残留伪造值（非 TrustedProxies 直连来源发送的这些头会被 gateway 自动忽略）：
    proxy_set_header X-BG-TLS-Fingerprint "";
    proxy_set_header X-BG-ASN-Class       "";
    proxy_connect_timeout 2s;
    proxy_read_timeout    10s;
}
```

nginx 的 `limit_req` 只是粗粒度的第一道闸，按接口的精确额度仍由 gateway 的 `RateLimit` 决定，所以 nginx 的值要比 gateway 宽松，避免先于 gateway 拒绝正常用户。upstream 的 `keepalive_timeout`（默认 60 秒）要小于 gateway 的 120 秒空闲超时，否则可能偶发 502。

## 手动部署

不使用安装脚本时，按以下步骤部署（也适用于无法访问 GitHub 的服务器：在其他机器上下载发布包后拷贝过去）。需要 root 或 sudo。

```bash
# 1. 放好程序。把 0.3.0 换成要安装的版本，arm64 机器把 amd64 换成 arm64
sudo install -d /opt/botguard && cd /opt/botguard
sudo curl -fLO https://github.com/dkeepersun/BotGuard/releases/download/v0.3.0/botguard_0.3.0_linux_amd64.tar.gz
sudo curl -fLO https://github.com/dkeepersun/BotGuard/releases/download/v0.3.0/checksums.txt
sha256sum -c --ignore-missing checksums.txt
sudo tar xzf botguard_0.3.0_linux_amd64.tar.gz --strip-components=1 && sudo rm botguard_*.tar.gz checksums.txt
sudo ln -sf /opt/botguard/scripts/botguard.sh /usr/local/bin/botguard

# 2. 安装 Redis：Debian / Ubuntu 用 apt install redis-server，RHEL 系用 dnf install redis

# 3. 生成配置、创建 botguard 用户；不带 -y 时会询问监听地址和公开地址
sudo botguard init

# 4. 注册 systemd 服务并启动，创建第一个管理员
sudo botguard install-systemd --user botguard
sudo botguard ctl admin create -username admin
```

源码部署时，第 1 步改为 `sudo git clone https://github.com/dkeepersun/BotGuard.git /opt/botguard && sudo /opt/botguard/scripts/botguard.sh build`（需要 Go），之后用 `sudo botguard update` 升级。

想确认下载的包确实由本仓库的发布工作流构建，可以执行 `gh attestation verify botguard_0.3.0_linux_amd64.tar.gz -R dkeepersun/BotGuard`，或下载同目录下的 `checksums.txt.sig` 后用 `botguard-ctl verify-release -version v0.3.0 -file checksums.txt -sig checksums.txt.sig -pubkey "<发布公钥>"` 离线校验 Ed25519 签名（配置 `/etc/botguard/release-pubkey` 或 `BOTGUARD_RELEASE_PUBKEY` 后，后续执行 `sudo botguard upgrade` 会自动验签）。

`install-systemd` 的参数：

- `--user <用户>` / `--group <组>`：服务的运行身份，默认是执行命令的用户（经 sudo 时取 `SUDO_USER`）。这个用户要能读程序目录下的 `bin/`，并能读写数据库文件；`botguard.env` 由 systemd 以 root 身份读取，保持 0600 即可。
- `--no-start`：只安装并设为开机自启，不启动。

重复执行 `install-systemd` 是安全的：会覆盖单元文件、`daemon-reload` 并重启服务，可以用来更换运行用户或配置路径。`sudo botguard uninstall-systemd` 停止、禁用并删除两个单元文件，不删除程序、配置和数据。

没有 systemd 的系统（例如 Alpine）上，`botguard start` / `stop` 以后台进程方式运行服务，日志写到程序目录的 `logs/`，不会开机自启。

## 注意

- `botguard.env` 里不要写 `export`：systemd 的 EnvironmentFile 不认，带 `export` 的行会被忽略，服务会因缺少密钥无法启动。`install-systemd` 发现这种行会拒绝安装，并给出修正命令。
- 单元文件开启了 `ProtectSystem=full`（`/usr`、`/etc` 只读）和 `NoNewPrivileges`。服务只写 `/var/lib/botguard`（systemd 的 `StateDirectory`，自动归运行用户所有）。
- 程序目录不是 git 仓库时（例如用 rsync 上传源码），编译时会自动加 `-buildvcs=false`，管理后台「系统信息」中的版本显示为“开发构建”。各程序都可以用 `-version`（botguard-ctl 用 `version`）查看版本。
