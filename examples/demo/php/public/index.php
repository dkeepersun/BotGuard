<?php

declare(strict_types=1);

require __DIR__ . '/../src/bootstrap.php';
$cfg = demo_config();
$ready = demo_ready();
$redeemIntent = demo_redeem_intent();
?>
<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>BotGuard 演示</title>
  <link rel="stylesheet" href="/assets/demo.css">
  <!-- 前端只需要引入组件，并给出 gateway 地址、公开的 app_key 和 action。 -->
  <script type="module" src="/botguard/botguard.js"></script>
  <script type="module" src="/assets/demo.js"></script>
</head>
<body>
<header>
  <h1>BotGuard 演示 <small>浏览器组件 + PHP SDK + gateway</small></h1>
  <div class="chips">
    <span class="chip">应用 <b>演示商城</b> <code><?= h($cfg['BG_APP_KEY'] ?? '-') ?></code></span>
    <span class="chip">secret_id <code><?= h($cfg['BG_SECRET_ID'] ?? '-') ?></code></span>
    <span class="chip">secret_key <code><?= h(mask($cfg['BG_SECRET_KEY'] ?? '-', 4)) ?></code>（只在 PHP 服务端）</span>
    <span class="chip">gateway <a href="<?= h($cfg['public_endpoint']) ?>/readyz" target="_blank"><?= h($cfg['public_endpoint']) ?></a></span>
  </div>
</header>

<?php if (!$ready): ?>
  <p class="warn">没有读到演示凭据（/shared/demo.env）。请确认 seed 服务已成功运行：<code>docker compose logs seed</code></p>
<?php endif; ?>

<main>
  <section class="card">
    <h2>① 模拟业务操作（全部 20 种交互题型 + L4 堡垒 ~2.4 秒双轮异构）</h2>
    <div class="tabs" role="tablist">
      <button type="button" class="tab active" data-action="login" data-endpoint="/login.php" data-submit="登录">登录 · 自适应</button>
      <button type="button" class="tab" data-action="register" data-endpoint="/register.php" data-submit="注册">注册 · 滑块</button>
      <button type="button" class="tab" data-action="comment" data-endpoint="/comment.php" data-submit="评论">评论 · 旋转对齐</button>
      <button type="button" class="tab" data-action="share" data-endpoint="/share.php" data-submit="分享">分享 · 推理拼图</button>
      <button type="button" class="tab" data-action="orbit" data-endpoint="/orbit.php" data-submit="解锁">解锁 · 曲线轨道滑块</button>
      <button type="button" class="tab" data-action="post" data-endpoint="/post.php" data-submit="发帖">发帖 · 文字点选</button>
      <button type="button" class="tab" data-action="checkin" data-endpoint="/checkin.php" data-submit="签到">签到 · 语序点选</button>
      <button type="button" class="tab" data-action="coupon" data-endpoint="/coupon.php" data-submit="领取">领券 · 图标点选</button>
      <button type="button" class="tab" data-action="ribbon" data-endpoint="/ribbon.php" data-submit="领奖">领奖 · 穿插丝带追踪</button>
      <button type="button" class="tab" data-action="invite" data-endpoint="/invite.php" data-submit="邀请">邀请 · 镜像辨别</button>
      <button type="button" class="tab" data-action="pay" data-endpoint="/pay.php" data-submit="支付">支付 · 图形点选</button>
      <button type="button" class="tab" data-action="booking" data-endpoint="/booking.php" data-submit="预约">预约 · 时钟读数</button>
      <button type="button" class="tab" data-action="redeem" data-endpoint="/redeem.php" data-submit="兑换" data-intent="<?= h($redeemIntent) ?>">兑换 · 六宫格计数</button>
      <button type="button" class="tab" data-action="vote" data-endpoint="/vote.php" data-submit="投票">投票 · 空间推理</button>
      <button type="button" class="tab" data-action="topology" data-endpoint="/topology.php" data-submit="提现">提现 · 格式塔与拓扑</button>
      <button type="button" class="tab" data-action="shadow" data-endpoint="/shadow.php" data-submit="光影">光影 · 3D假影子立辨</button>
      <button type="button" class="tab" data-action="hybrid" data-endpoint="/hybrid.php" data-submit="巨像">巨像 · 背景巨像跃出</button>
      <button type="button" class="tab" data-action="gabor" data-endpoint="/gabor.php" data-submit="圆环">圆环 · 波纹圆环跃出</button>
      <button type="button" class="tab" data-action="radar" data-endpoint="/radar.php" data-submit="秒杀">秒杀 · 动态迷彩跃出</button>
      <button type="button" class="tab" data-action="slit" data-endpoint="/slit.php" data-submit="透视">透视 · 百叶窗狭缝透视</button>
      <button type="button" class="tab" data-action="scene3d" data-endpoint="/scene3d.php" data-submit="鉴定">鉴定 · 三维空间推理</button>
      <button type="button" class="tab" data-action="transfer" data-endpoint="/transfer.php" data-submit="转账">转账 · L4 堡垒双轮</button>
    </div>
    <p class="hint" id="mode-hint">登录用 adaptive 模式（已启用全部 20 种交互题型）：正常浏览器通常无感通过；风险中等时从题池随机抽题，风险高时出最高防题型并切换为内存困难的 Argon2id PoW。演示站不校验密码。</p>
    <label class="size-pick">显示方式
      <select id="size">
        <option value="default">默认（点击后在下方展开）</option>
        <option value="float">触发式（鼠标移上去时浮在上方）</option>
        <option value="inline">嵌入式（自动加载拼图）</option>
        <option value="compact">紧凑（H5 / App：宽 100%，图片高 120px）</option>
        <option value="popup">弹出层（点提交按钮时弹出）</option>
      </select>
    </label>
    <form id="login" autocomplete="off" data-endpoint="/login.php">
      <label>用户名 <input name="username" value="demo"></label>
      <label>密码 <input name="password" type="password" value="demo123"></label>
      <label id="voucher-field" hidden>兑换券码（服务端已预签发 <code>bgi1</code> 意图绑定，篡改后提交将返回 <code>INTENT_MISMATCH</code>）
        <input id="voucher-input" name="voucher" value="<?= h(DEMO_REDEEM_VOUCHER) ?>" disabled>
      </label>
      <botguard-widget id="widget"
        endpoint="<?= h($cfg['public_endpoint']) ?>"
        app-key="<?= h($cfg['BG_APP_KEY'] ?? '') ?>"
        action="login"></botguard-widget>
      <button type="submit" id="submit">登录</button>
    </form>
    <div id="business" class="business" hidden></div>

    <h2>② 模拟攻击与误用</h2>
    <p class="hint">每个按钮由 PHP 服务端模拟一种攻击或配置错误，结果显示在右侧。标 ★ 的需要先点验证组件拿到一个新 token（不要点登录）。</p>
    <div class="attacks">
      <button data-scenario="no_token">不带 token 提交</button>
      <button data-scenario="forged_token">伪造 token</button>
      <button data-scenario="replay">重放已用过的 token</button>
      <button data-scenario="intent_mismatch">跨账号复用意图绑定凭证</button>
      <button data-scenario="wrong_action" data-needs-token>★ 登录 token 用于注册</button>
      <button data-scenario="cross_app" data-needs-token>★ 商城 token 拿到论坛用</button>
      <button data-scenario="wrong_pair">用论坛密钥对冒充商城</button>
      <button data-scenario="wrong_secret">错误的 secret_key</button>
      <button data-scenario="replay_signed">重发已签名的请求</button>
      <button data-scenario="stale_signature">过期的签名时间戳</button>
      <button data-scenario="flood">刷签发接口 40 次</button>
      <button data-scenario="bot_solve">脚本自动求解 PoW</button>
    </div>

    <h2>③ 风险信号、L4 抗 AI 检测与滑块</h2>
    <p class="hint">测试 L4 反挑题（CHALLENGE_GRINDING）、跨会话拆解（SESSION_MISMATCH）、环境伪装检测、Argon2id 内存困难 PoW 升级、异地打码换网段核验、Client Hints 请求头矛盾，以及页面内 canvas 找缺口脚本。</p>
    <div class="attacks">
      <button data-scenario="challenge_grinding">L4 刷题挑软柿子（连续弃答）</button>
      <button data-scenario="session_mismatch">L4 跨会话拆解（真机取题脚本交卷）</button>
      <button data-scenario="headless_signals">无头浏览器特征</button>
      <button data-scenario="worker_mismatch">无头 / Worker 环境伪装不一致</button>
      <button data-scenario="client_hints_mismatch">请求头特征矛盾（Sec-CH-UA）</button>
      <button data-scenario="relay_ip_change">异地打码代答（换网段核验）</button>
      <button data-scenario="no_signals">不带信号直接调接口</button>
      <button data-scenario="failures_escalate">同一 IP 连续失败</button>
      <button data-bot="line">脚本找缺口 + 直线拖动</button>
      <button data-bot="human">脚本找缺口 + 仿人轨迹</button>
      <button data-scenario="random_click">脚本随机点击图形题</button>
    </div>
  </section>

  <section class="card">
    <h2>调用过程 <button id="clear" class="link">清空</button></h2>
    <p class="hint">浏览器端（蓝）是组件发出的事件；服务端（绿/橙/红/灰）是 PHP SDK 调用 /v1/verify 的结果，按契约分为 通过 / 拒绝 / 调用方错误 / 结果未知 四类。展开可看签名请求和原始响应。</p>
    <ol id="timeline"></ol>
  </section>
</main>
</body>
</html>
