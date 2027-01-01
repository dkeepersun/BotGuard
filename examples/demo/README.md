# BotGuard 本地演示

一条命令在本机拉起完整环境：MySQL、Redis、gateway、管理后台、PHP 演示站。在浏览器里能直接体验全部 **20 种交互验证题型**（含 5 款莫拉维克 System-1 一击直觉题）、**L4 堡垒 ~2.4 秒双轮异构追问（`step_up: true`）** 与无感自适应验证，查看 PHP SDK 怎么离线预签发 `bgi1` 业务意图票据、签名并附带访客 `client_ip` 与业务 `intent` 调用 `/v1/verify`（含 SQL 防双花持久化账本与精确出口 IP 锁定），以及逐个触发跨账号意图篡改、高风险 Argon2id 内存困难 PoW、Worker 伪装检测、异地打码换网段核验、Client Hints 请求头矛盾等攻防场景。

## 启动

需要 Docker（含 compose）和 openssl。

```sh
examples/demo/start.sh
```

然后打开 <http://localhost:8080>（演示站）和 <http://localhost:8091>（管理后台）。管理后台账号是 `admin`，演示默认密码 `123456`（可用环境变量 `BG_DEMO_ADMIN_PASSWORD` 改）；改过又忘了时运行 `examples/demo/reset-admin.sh` 恢复。这个弱密码只为本地测试方便，`lan.sh` 开放到局域网时要注意，测完关掉。

- 第一次运行会生成 `examples/demo/.env`，里面是 MySQL 密码、challenge 签名密钥和 secret 加密主密钥（KEK）。这些都是本地演示用的随机值，已被 git 忽略。
- 第一次启动要拉取 `php:8.3-cli-alpine` 镜像，并在容器里编译 gateway 和 botguard-ctl，需要几分钟。如果访问 proxy.golang.org 慢，先 `export GOPROXY=https://goproxy.cn,direct` 再运行。
- 服务只监听 127.0.0.1：页面在 8080，gateway 在 8090，管理后台在 8091。

停止：

```sh
docker compose -f examples/demo/docker-compose.yml down      # 保留数据
docker compose -f examples/demo/docker-compose.yml down -v   # 连数据一起清空，下次重新初始化
```

## 启动时做了什么

`seed` 服务用 `botguard-ctl` 完成初始化（重复启动不会重复创建）：

1. 执行数据库迁移；
2. 创建两个应用「演示商城」和「演示论坛」，用来演示多应用隔离；
3. 每个应用允许来源 `http://localhost:8080` 和 `http://127.0.0.1:8080`，配置 **22 个 action**（常规 SHA-256 PoW 均为 8 道子题、每题约 3000 次哈希）：
   - `login` 为 `adaptive`（开启全部 **20 种交互题型**）；
   - `register`、`comment`、`share`、`orbit`、`post`、`checkin`、`coupon`、`ribbon`、`invite`、`pay`、`booking`、`redeem`、`vote`、`topology`、`shadow`、`hybrid`、`gabor`、`radar`、`slit`、`scene3d` 为 `interactive`，分别固定出滑块、旋转对齐、推理拼图、曲线轨道滑块、文字点选、语序点选、图标点选、穿插丝带追踪、镜像辨别、图形点选、时钟读数、六宫格计数、空间推理、格式塔与拓扑选格、3D 假影子立辨、背景巨像跃出、波纹圆环跃出、动态迷彩跃出、百叶窗狭缝透视、三维空间推理；
   - `transfer` 开启了 **L4 堡垒模式**（`-security-level fortress -kinds shadow_anomaly,hybrid_pop,gabor_pop,motion,slit_scan,slider_orbit -durable-consume -reject-exact-ip`）：第 1 轮随机抽取静态直觉一击题或曲线轨道题，通过后服务端返回 `step_up: true` 原地无缝跨感知族切换至第 2 轮动态时空一击题（`motion` / `slit_scan`），真人点两下约 2.4 秒丝滑过关；
   - 其中高价值操作 `redeem`（兑换）额外开启了 `-require-intent -durable-consume`：前端必须携带服务端离线预签发的 `bgi1` 业务意图票据才能请求 `/v1/challenges`（缺失返回 `403 INTENT_REQUIRED`），且核验通过的 token 除写入 Redis 外还会同步落库到 MySQL `botguard_consumed_token` 防双花持久化账本，即使 Redis 主从切换或故障丢失数据也能阻止双花并保持同 `request_id` 幂等重放；
   - `gateway.yaml` 同时开启了演示参数的高风险内存困难工作量证明 `Challenge.Argon2id`（`1024 KiB × 2 轮`、4 道子题、难度 4，并发上限 4、内存上限 64 MB），进入高风险档时约 50–100 ms 即可在浏览器或服务端看到 `argon2id-target-v1` 的签发与校验；
   - 已有演示数据在每次启动时也会同步这些 action 配置（配置没变时不会产生新的策略版本和审计记录）；
4. 每个应用生成一组密钥对，写入容器内的 `/shared/demo.env`，只供 PHP 服务端读取，不会打印到日志；
5. 创建管理后台的超级管理员 `admin`，演示默认密码 `123456`（`botguard-ctl admin set-password -allow-weak`，只适合本地测试）。

## 页面上能看到什么

**① 模拟业务操作（全部 20 种交互题型 + L4 堡垒 ~2.4 秒双轮异构）**：22 个标签页，登录按风险自适应，20 个各固定一种交互题型，外加 1 个 L4 堡垒双轮异构转账标签页。

- **登录（adaptive）**：正常浏览器通常无感通过；风险中等时从题池随机抽题（`spatial_3d` 仅保留给高风险或堡垒档），风险高时出最难的三维空间推理并切换为 `argon2id-target-v1` 内存困难 PoW。
- **注册（滑块 `slider`）**：拖动滑块对准缺口；也可以用 Tab 把焦点移到滑块，用方向键移动、回车确认。
- **评论（旋转对齐 `rotate`）**：无接缝三维重力地标（石拱门/灯塔/松树/帆船），外圈是独立背景，彻底免疫传统圆周接缝相关性脚本。
- **分享（推理拼图 `jigsaw`）**：物理切缝（6px 边框裁除）+ 独立图块曝光偏色，把错位的两块拖到一起交换回来。
- **解锁（曲线轨道滑块 `slider_orbit`）**：拖动滑块时拼块沿二次贝塞尔曲线轨迹移动并同步等角速度旋转，对齐正确姿态后松手。
- **发帖（文字点选 `click_text`）**：按提示顺序点击 2~3 个汉字，点错可以「重置」。
- **签到（语序点选 `click_order`）**：按成语半填空锚点（如 `点成语：春 _ 花 _`）依次点击 4 个汉字。
- **领券（图标点选 `click_icon`）**：按提示条里 2~3 个图标的顺序点击大图中对应的图标。
- **领奖（穿插丝带追踪 `trace_end`）**：顺着左侧双金圈高亮的 2 个指定字母丝带（共 4 条大角度交叉丝带），穿过中央半透明磨砂遮挡条点击右侧终点圆盘。
- **邀请（镜像辨别 `mirror`）**：对照提示日常剪影，在 2×4 网格中选出所有水平翻转（而非 ±45° 旋转）的格子，确认提交。
- **支付（图形点选 `click_shape`）**：在 1~4 点瞬间感数区与清晰几何图形中按序点击 2~3 个目标。
- **预约（时钟读数 `clock`）**：按提示的两个时刻，在正立数字表盘中依次点击对应表盘。
- **兑换（六宫格计数 `grid_count` + `bgi1` 意图绑定 + SQL 防双花账本）**：在 2×3 六宫格（每格 ≤ 4 个图形）中选出所有恰好含 2 或 3 个目标图形的格子，确认提交。服务端渲染页面时通过 `$client->signIntent('redeem', 'DEMO-2027-GIFT', 3600)` 零额外往返预签发 `bgi1` 意图票据并写入 `<botguard-widget intent="...">`，提交时 `redeem.php` 以 `verifyToken($token, 'redeem', ['client_ip' => $clientIp, 'intent' => $voucher])` 双向校验业务意图并写入 SQL 防双花账本；若在完成六宫格验证后手动篡改表单中的兑换券码再点“兑换”，gateway 会返回 `200 Rejected · INTENT_MISMATCH`（且不消耗原 token）。
- **投票（空间推理 `spatial`）**：按 ≤ 11 字精简方位提示点击相邻图形。
- **提现（格式塔与拓扑选格 `gestalt`）**：在 2×3 大网格中辨认双环相扣（Hopf 链环）或隐形错觉轮廓的 2 个目标格并点击确认。
- **光影（3D假影子立辨 `shadow_anomaly`）**：1-Tap 直觉题，角落可见明显发光太阳，桌面 6~7 个立体物中唯独 1 个物体的桌面投影逆向指向太阳，单击该物体即过。
- **巨像（背景巨像跃出 `hybrid_pop`）**：1-Tap 直觉题，表层连续细线小诱饵劫持边缘梯度与 VLM 注意力，单击背景中与参考图标一致的 ~68px 低频柔和巨型剪影即过。
- **圆环（波纹圆环跃出 `gabor_pop`）**：1-Tap 直觉题，~85 个严格零均值随机相位 Gabor 波片均匀分布，单击 7~8 个切向波片围成闭合圆圈的圆心即过。
- **秒杀（动态迷彩跃出 `motion`）**：1-Tap 动态题（192×120×10 帧 @ 18fps），单帧与背景散斑同分布零泄露，动起来刚性粗壮图标以 3.7~4.2px/帧跃出，单击即过。
- **透视（百叶窗狭缝透视 `slit_scan`）**：1-Tap 动态题（224×140×12 帧 @ 20fps），全画布统一百叶窗栅格（~73% 遮挡 + 同色柔和木纹色带），单击栅栏后与参考图标一致的平滑滑行大图标即过。
- **鉴定（三维空间推理 `spatial_3d`）**：纯 Go 光线投射渲染三维立体桌面，按 ≤ 12 字精简空间提示（圆锥所指、底座/上方或最前物体）依次点击。
- **转账（L4 堡垒双轮异构 `transfer`）**：开启 `-security-level fortress -kinds shadow_anomaly,hybrid_pop,gabor_pop,motion,slit_scan,slider_orbit -durable-consume -reject-exact-ip`，第 1 轮静态直觉/曲线轨道题通过后原地无缝切换至跨感知族第 2 轮（优先动态时空一击题），真人点两下约 2.4 秒丝滑过关才签发一次性 token。

面板下方的「无法完成验证？」是无障碍备用路径。

标签页下方的「显示方式」可以切换五种展示模式：默认、触发式（`float`）、嵌入式（`inline`）、紧凑（H5 / App：宽 100%、图片高 120px）、弹出层（`popup`，点提交按钮时弹出）。用浏览器开发者工具切到手机尺寸，可以直接看效果。

提交后，PHP 用 SDK 签名调用 `/v1/verify`（并在访客 IP 合法时一并传入 `client_ip`），页面会显示这次的通过方式、风险等级和风险原因码。

右侧“调用过程”按时间倒序显示每一步：

- 蓝色：浏览器端事件，包括取 challenge（题型与 `sha256-target-v1` / `argon2id-target-v1` 算法）、交互采样（拖动、点选或网格勾选）、Worker 并行求解和换 token；
- 绿 / 橙 / 红 / 灰：服务端核验结果，分别对应通过 / 拒绝 / 调用方错误 / 结果未知四类；
- 每条都可以展开，看到带签名头的请求和原始响应。

**② 模拟攻击与误用**：

| 按钮 | 预期结果 | 说明 |
|---|---|---|
| 不带 token 提交 | 拒绝 · TOKEN_INVALID | 跳过前端组件直接提交表单；SDK 本地拒绝，不请求 gateway |
| 伪造 token | 拒绝 · TOKEN_INVALID | token 是服务端随机数，拼不出来 |
| 重放已用过的 token | 拒绝 · TOKEN_CONSUMED | token 只能用一次（需先完成一次表单提交；`redeem` 同时由 SQL 防双花账本兜底） |
| 跨账号复用意图绑定凭证 | 拒绝 · INTENT_MISMATCH | 用 `user:alice` 的 `bgi1` 票据完成真实挑战换出真 token，再提交给 `user:bob` 核验被拒（且不消耗 Alice 的原 token） |
| ★ 登录 token 用于注册 | 拒绝 · ACTION_MISMATCH | token 绑定 action；不消耗 token |
| ★ 商城 token 拿到论坛用 | 拒绝 · APP_MISMATCH | 多应用隔离；不消耗 token |
| 用论坛密钥对冒充商城 | 调用方错误 · 403 APP_FORBIDDEN | 密钥对只属于一个应用 |
| 错误的 secret_key | 调用方错误 · 401 UNAUTHORIZED | 签名对不上 |
| 重发已签名的请求 | 调用方错误 · 401 NONCE_REUSED | 截获的签名请求不能重放 |
| 过期的签名时间戳 | 调用方错误 · 401 TIMESTAMP_EXPIRED | 签名超出 ±300 秒窗口 |
| 刷签发接口 40 次 | 部分 429 | 演示配置为每 IP 每分钟 30 次 |
| 脚本自动求解 PoW | **通过** | 诚实展示 PoW 的局限：脚本也能算，只是有成本 |

标 ★ 的场景要先点验证组件拿到新 token（不要点登录）。

**③ 风险信号、抗 AI 检测与滑块**：

| 按钮 | 预期结果 | 说明 |
|---|---|---|
| 无头浏览器特征 | 无感 → 空间推理 + `argon2id-target-v1` | 上报 webdriver、HeadlessChrome、软件渲染 WebGL，进入高风险档 |
| 无头 / Worker 环境伪装不一致 | 无感 → 空间推理 + `argon2id-target-v1` | 主线程把 `webdriver` 伪装成 `false`，但 DedicatedWorker 环境不一致（`worker_mismatch: true`）且留下原型篡改痕迹，进入高风险并切换为内存困难 Argon2id PoW |
| 请求头特征矛盾（Sec-CH-UA） | 无感 → 随机交互题（`CLIENT_HINTS_MISMATCH`） | 脚本把 `User-Agent` 与 JS `user_agent` 改成 macOS Chrome，但 `Sec-CH-UA` / `Sec-CH-UA-Platform` 暴露 `HeadlessChrome` / `Linux`，服务端直接识破 |
| 异地打码代答（换网段核验） | **通过** · `risk_reasons` 含 `VERIFY_IP_CHANGED` | 在演示客户端网段完成解题，业务核验时透传异地访客 `client_ip`（`198.51.100.42`）；`$result->ipChanged()` 为 `true`，展示 `RejectIPChange` / `reject_ip_change` 如何拦截代答农场 |
| 不带信号直接调接口 | 无感 → 随机一种交互题 | 没有信号本身就是信号（`NO_SIGNALS`） |
| 同一 IP 连续失败 | 无感 → 随机一种交互题 | IP 近期失败次数是攻击者无法伪造的服务端信号 |
| 脚本找缺口 + 直线拖动 | 拒绝 · ANSWER_INVALID | 页面脚本用 canvas 找缺口，匀速直线轨迹（或被干扰假缺口误导）被拦下 |
| 脚本找缺口 + 仿人轨迹 | **通过**（或被假缺口拦下） | 如实展示滑块的上限：若找准缺口并生成仿人轨迹可通过；业务方仍能从风险原因看到异常 |
| 脚本随机点击图形题 | 拒绝 · ANSWER_INVALID | 读得懂提示，但不会数、也找不到位置 |

“页面脚本”两个场景在你自己的浏览器里运行，失败会计入你这个 IP 的失败次数，之后登录可能会出现交互题（10 分钟后恢复）。

## 对照代码看接入方式

| 位置 | 内容 |
|---|---|
| `php/public/index.php` | 前端接入：引入 `/botguard/botguard.js`，放一个 `<botguard-widget>`，按需设置公开 `app_key` 与服务端预签发的 `intent`（`bgi1` 票据） |
| `php/public/login.php` | 服务端常规接入：字段校验 → SDK `verifyToken($token, 'login', null, $clientIp)` 核验（action 写死，访客 IP 合法时一并透传）→ 只有“通过”才执行业务 |
| `php/public/redeem.php` | 高价值业务意图绑定与防双花接入：`$client->signIntent('redeem', ...)` 预签发 `bgi1` 票据 → `verifyToken($token, 'redeem', ['client_ip' => $clientIp, 'intent' => $voucher])` 双向校验业务主体并落库 SQL `botguard_consumed_token` 账本 |
| `php/src/bootstrap.php` | 把 SDK 的四类结果与 Step-Up 二次验证映射成业务处理方式 |
| `php/public/attack.php` | 各个攻击、伪装与换网段核验场景的实现 |
| `gateway.yaml` | 本地演示网关配置（含高风险 `Challenge.Argon2id` 参数） |
| `seed.sh` | 用 `botguard-ctl` 开通应用与全部 11 种交互题型 action 的完整命令 |

`php/src/RecordingTransport.php` 只为在页面上展示请求和响应，真实接入直接用 SDK 默认的 cURL 传输即可。

## 和易盾的对应关系

| 易盾 | BotGuard |
|---|---|
| captchaId（前端公开） | `app_key` |
| secretId / secretKey | `secret_id` / `secret_key`（`botguard-ctl secret create` 生成） |
| `initNECaptcha({captchaId, ...})` | `<botguard-widget endpoint app-key action>` |
| 表单字段 `NECaptchaValidate` | 表单字段 `botguard_token` |
| `NECaptchaVerifier->verify($validate, $user)` | `Client->verifyToken($token, $action, $requestId, $clientIp)` |
| MD5(排序参数 + secretKey) 签名 | HMAC-SHA256 签整个请求体，带时间戳和 nonce 防重放 |
| 返回 `result: true/false` | 通过 / 拒绝 / 调用方错误 / 结果未知四类，配置错误不会被当成“用户没通过” |

## 管理后台

<http://localhost:8091>，用 `admin` / `123456` 登录。在演示站上做几次验证、跑几个攻击场景，再到后台看：

- **控制台**：签发量、通过率、拦截次数、核验结果、题型与风险分布、风险原因排行；
- **应用管理**：两个演示应用的来源、验证策略（含全部 11 种交互题型）、IP/CIDR 名单与风险阈值、密钥对、填好 app_key 的多语言接入代码；
- **实时事件**：每次浏览器提交和服务端核验的结果，3 秒自动刷新；
- **题型预览**：现场生成 11 种交互题型样例，打开「显示答案」可以看到正确位置；
- **系统管理 → 告警通知** 与 **审计日志**：配置钉钉 / 飞书 / 企业微信 / Webhook 告警渠道，查看后台和 seed 脚本做过的每一项变更。

## 用手机测试（H5）

验证组件用到浏览器的加密接口，只在 HTTPS 或 localhost 页面上可用；手机通过 `http://局域网地址` 访问时会提示“需要在 HTTPS 页面中使用”。`lan.sh` 用 Caddy 在本机局域网地址上提供 HTTPS（本机自签证书）：

```sh
examples/demo/lan.sh
```

- 手机和电脑连同一个 Wi-Fi，打开脚本打印的地址：演示站 `https://局域网地址:8443`，管理后台 `https://局域网地址:8444`。演示站和 gateway 共用 8443，证书只需接受一次。
- 证书是本机自签的，手机会提示“连接不是私密连接”：iPhone 点“显示详细信息 → 访问此网站”，安卓点“高级 → 继续”。
- 脚本会把 `https://局域网地址:8443` 加进两个演示应用的允许来源。
- 这两个端口对局域网开放，演示用的密钥都是随机生成的；测完可以执行脚本最后打印的命令关闭。

建议在手机上依次试：

1. 「注册 · 滑块」「评论 · 旋转对齐」「分享 · 推理拼图」：用手指拖动拼图块或圆盘（组件全程采集 `pointer_type: "touch"` 轨迹）；
2. 「光影 · 3D假影子立辨」「巨像 · 背景巨像跃出」「圆环 · 波纹圆环跃出」「秒杀 · 动态迷彩跃出」「透视 · 百叶窗狭缝透视」「转账 · L4 堡垒双轮」以及「发帖 · 文字点选」「兑换 · 六宫格计数」「邀请 · 镜像辨别」：用手指体验 1-Tap 单击即过（堡垒模式点两下 ~2.4 秒过关）与多目标/选格触控容差（其中「兑换」同时验证移动端 `bgi1` 业务意图绑定与 SQL 防双花账本）；
3. 「显示方式」切换为「紧凑」和「弹出层」各试一次；
4. 管理后台：登录后在「实时事件」里能看到刚才的记录，触摸操作的风险原因会带「触摸输入」（`TOUCH_INPUT`）；在「个人设置」里用手机上的身份验证器扫码绑定动态码，退出后用动态码登录。
