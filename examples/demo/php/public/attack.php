<?php

declare(strict_types=1);

// Simulated attacks and mistakes. Each scenario returns what was expected,
// what happened, and every HTTP exchange, so the page can show why it failed.
require __DIR__ . '/../src/bootstrap.php';

use BotGuard\Signer;
use BotGuard\VerifyRequest;

if ($_SERVER['REQUEST_METHOD'] !== 'POST') {
    json_out(['error' => 'POST only'], 405);
}
session_start();
$cfg = demo_config();
$scenario = (string) ($_POST['scenario'] ?? '');
$widgetToken = (string) ($_POST['token'] ?? '');
$validActions = ['login', 'register', 'post', 'pay', 'comment', 'share', 'orbit', 'checkin', 'coupon', 'ribbon', 'vote', 'booking', 'redeem', 'invite', 'topology', 'shadow', 'hybrid', 'gabor', 'radar', 'slit', 'scene3d', 'transfer'];
$widgetAction = in_array($_POST['action'] ?? '', $validActions, true) ? (string) $_POST['action'] : 'login';
$rec = new RecordingTransport();
$app1 = fn() => client_for($cfg['BG_SECRET_ID'], $cfg['BG_SECRET_KEY'], $rec, $cfg['BG_APP_KEY']);
$verify = fn($client, string $appKey, string $token, string $action, ?string $clientIp = null, ?string $intent = null) => run_verify($client, new VerifyRequest($appKey, $token, $action, VerifyRequest::newRequestId(), $clientIp, $intent));
$needToken = fn() => json_out(['scenario' => $scenario, 'error' => '这个场景需要一个新的 token：请先点击左侧验证组件完成验证（不要点登录）']);

$kinds = [
    'invisible' => '无感', 'slider' => '滑块', 'rotate' => '旋转对齐', 'jigsaw' => '推理拼图',
    'slider_orbit' => '曲线轨道滑块', 'click_order' => '语序点选', 'click_icon' => '图标点选',
    'trace_end' => '穿插丝带追踪', 'spatial' => '空间推理', 'click_text' => '文字点选',
    'click_shape' => '图形点选', 'clock' => '时钟读数', 'grid_count' => '六宫格计数',
    'mirror' => '镜像辨别', 'gestalt' => '格式塔与拓扑',
    'shadow_anomaly' => '3D假影子立辨', 'hybrid_pop' => '背景巨像跃出', 'gabor_pop' => '波纹圆环跃出',
    'motion' => '动态迷彩跃出', 'slit_scan' => '百叶窗狭缝透视',
    'spatial_3d' => '三维空间推理', 'fallback' => '备用',
];

$describePow = function (array $c): string {
    $p = $c['data']['params'];
    $attempts = number_format($p['puzzles'] * round(2 ** 48 / max(1, hexdec(substr($p['target'], 0, 12)))));
    if (($c['data']['algorithm'] ?? '') === 'argon2id-target-v1') {
        $mem = $p['memory_kib'] ?? 1024;
        $iter = $p['iterations'] ?? 2;
        return "argon2id-target-v1（{$mem} KiB × {$iter} 轮，约 {$attempts} 次内存困难哈希）";
    }
    return "sha256-target-v1（约 {$attempts} 次哈希）";
};

/** Sends a hand-signed verify request, bypassing the SDK. */
$rawVerify = function (string $body, array $headers) use ($cfg, $rec): array {
    try {
        $resp = $rec->post($cfg['internal_endpoint'] . Signer::VERIFY_PATH, $headers, $body);
        $json = json_decode($resp->body, true);
        $category = $resp->status === 200 ? (($json['data']['success'] ?? false) ? 'Passed' : 'Rejected') : ($resp->status < 429 ? 'CallerError' : 'Unknown');
        $labels = ['Passed' => '通过', 'Rejected' => '拒绝', 'CallerError' => '调用方错误', 'Unknown' => '结果未知'];
        return ['category' => $category, 'label' => $labels[$category], 'http' => $resp->status,
            'reason' => $json['data']['reason'] ?? $json['code'] ?? null, 'message' => $json['message'] ?? null];
    } catch (Throwable $e) {
        return ['category' => 'Unknown', 'label' => '结果未知', 'message' => $e->getMessage()];
    }
};

switch ($scenario) {
    case 'no_token':
        $r = ['title' => '不带 token 直接提交', 'expect' => 'Rejected · TOKEN_INVALID',
            'explain' => '机器人跳过前端组件、直接 POST 表单。缺失、为空或格式不对的 token 由 PHP SDK 在本地直接判为业务拒绝，不会请求 gateway（所以下面没有网络交互记录）；业务服务器据此拒绝登录。',
            'outcome' => $verify($app1(), $cfg['BG_APP_KEY'], '', 'login')];
        break;

    case 'forged_token':
        $fake = 'bgt1.' . $cfg['BG_APP_KEY'] . '.' . rtrim(strtr(base64_encode(random_bytes(32)), '+/', '-_'), '=');
        $r = ['title' => '伪造格式正确的 token', 'expect' => 'Rejected · TOKEN_INVALID',
            'explain' => 'token 是服务端生成的 256 位随机数，只在 Redis 中记录摘要；照着格式拼一个，gateway 查不到记录。',
            'outcome' => $verify($app1(), $cfg['BG_APP_KEY'], $fake, 'login')];
        break;

    case 'replay':
        $last = (string) ($_SESSION['last_token'] ?? '');
        if ($last === '') {
            json_out(['scenario' => $scenario, 'error' => '请先用左侧表单完成一次提交，再重放那次的 token']);
        }
        $lastAction = in_array($_SESSION['last_action'] ?? '', $validActions, true) ? (string) $_SESSION['last_action'] : 'login';
        $lastIntent = is_string($_SESSION['last_intent'] ?? null) && $_SESSION['last_intent'] !== '' ? $_SESSION['last_intent'] : null;
        $r = ['title' => "重放上一次 {$lastAction} 用过的 token", 'expect' => 'Rejected · TOKEN_CONSUMED',
            'explain' => 'token 是一次性的：核验通过时原子地标记为已消费（开启 -durable-consume 的 action 如 redeem 还会同步写入 MySQL botguard_consumed_token 防双花账本），换一个 request_id 再用就会被拒。',
            'outcome' => $verify($app1(), $cfg['BG_APP_KEY'], $last, $lastAction, null, $lastIntent)];
        break;

    case 'intent_mismatch':
        // Attacker solves a real challenge using Alice's bgi1 intent ticket
        // ("user:alice"), then submits that genuine token for Bob ("user:bob").
        $base = $cfg['internal_endpoint'];
        $origin = 'http://localhost:8080';
        $ua = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/140.0.0.0';
        $clean = ['user_agent' => $ua, 'ms_to_click' => 2500,
            'pointer_moves_before_click' => 38, 'pointer_type' => 'mouse'];
        $client = $app1();
        $aliceTicket = $client->signIntent('login', 'user:alice');
        [$s1, $ch] = $rec->browserCall("$base/v1/challenges", $origin, [
            'app_key' => $cfg['BG_APP_KEY'],
            'action' => 'login',
            'intent' => $aliceTicket,
            'signals' => $clean,
        ], ['User-Agent' => $ua]);
        if ($s1 === 200 && ($ch['data']['kind'] ?? '') !== 'invisible') {
            // Keep one-click simulation deterministic even if an earlier scenario raised this container IP's risk.
            [$s1, $ch] = $rec->browserCall("$base/v1/challenges", $origin, [
                'app_key' => $cfg['BG_APP_KEY'],
                'action' => 'login',
                'intent' => $aliceTicket,
                'fallback' => true,
                'signals' => $clean,
            ], ['User-Agent' => $ua]);
        }
        if ($s1 !== 200) {
            json_out(['scenario' => $scenario, 'error' => "签发失败 HTTP $s1（可能刚运行过「刷签发接口」，等一分钟再试）", 'calls' => $rec->calls]);
        }
        $sol = BotSolver::solve($ch['data']['algorithm'], $ch['data']['challenge_id'], $ch['data']['params']);
        [$s2, $solved] = $rec->browserCall("$base/v1/solutions", $origin, [
            'app_key' => $cfg['BG_APP_KEY'],
            'challenge' => $ch['data']['challenge'],
            'nonces' => $sol['nonces'],
            'signals' => $clean,
        ], ['User-Agent' => $ua]);
        if ($s2 !== 200) {
            json_out(['scenario' => $scenario, 'error' => "提交答案失败 HTTP $s2", 'calls' => $rec->calls]);
        }
        $aliceToken = (string) ($solved['data']['token'] ?? '');
        $outcome = run_verify_call(fn() => $client->verifyToken($aliceToken, 'login', ['intent' => 'user:bob']));
        $r = [
            'title' => '跨账号复用意图绑定凭证（user:alice 解题 token 提交给 user:bob）',
            'expect' => 'Rejected · INTENT_MISMATCH',
            'explain' => '服务端用 $client->signIntent(\'login\', \'user:alice\') 离线签发 bgi1 意图票据，攻击者拿到该票据完成挑战换出真 token（内部已绑定 sha256("user:alice")），却在业务核验时用于 user:bob。服务端调用 verifyToken(..., [\'intent\' => \'user:bob\']) 后，gateway 比对意图摘要不符，返回 200 Rejected: INTENT_MISMATCH（且不消耗 Alice 的原 token）。',
            'outcome' => $outcome,
        ];
        break;

    case 'wrong_action':
        $widgetToken !== '' || $needToken();
        $otherAction = $widgetAction === 'register' ? 'login' : 'register';
        $r = ['title' => "拿 {$widgetAction} 的 token 去核验 {$otherAction}", 'expect' => 'Rejected · ACTION_MISMATCH',
            'explain' => 'token 绑定签发时的 action。业务服务器在 verify 时写死自己的 action，挪用到别的操作会被拒；这次拒绝不会消耗 token，它仍可用于原操作。',
            'outcome' => $verify($app1(), $cfg['BG_APP_KEY'], $widgetToken, $otherAction)];
        break;

    case 'cross_app':
        $widgetToken !== '' || $needToken();
        $app2 = client_for($cfg['BG_SECRET2_ID'], $cfg['BG_SECRET2_KEY'], $rec, $cfg['BG_APP2_KEY']);
        $r = ['title' => '把「演示商城」的 token 拿到「演示论坛」使用', 'expect' => 'Rejected · APP_MISMATCH',
            'explain' => '多应用隔离：论坛用自己的 app_key 和密钥对核验，但 token 属于商城，直接拒绝，且不会消耗商城的 token。',
            'outcome' => $verify($app2, $cfg['BG_APP2_KEY'], $widgetToken, $widgetAction)];
        break;

    case 'wrong_pair':
        $app2 = client_for($cfg['BG_SECRET2_ID'], $cfg['BG_SECRET2_KEY'], $rec);
        $r = ['title' => '用论坛的密钥对去核验商城的 app_key', 'expect' => 'CallerError · 403 APP_FORBIDDEN',
            'explain' => '密钥对只属于一个应用。拿 A 应用的密钥对冒充 B 应用是配置错误或越权，返回 403，SDK 抛出 CallerErrorException。',
            'outcome' => $verify($app2, $cfg['BG_APP_KEY'], 'any', 'login')];
        break;

    case 'wrong_secret':
        $bad = client_for($cfg['BG_SECRET_ID'], 'this-is-not-the-secret-key', $rec);
        $r = ['title' => '用错误的 secret_key 签名', 'expect' => 'CallerError · 401 UNAUTHORIZED',
            'explain' => 'secret_key 从不出现在请求里，只用来算 HMAC 签名；签名对不上即 401。未知 secret_id 也返回同样的错误，无法用来探测。',
            'outcome' => $verify($bad, $cfg['BG_APP_KEY'], 'any', 'login')];
        break;

    case 'replay_signed':
        // Capture one signed request and send it twice, byte for byte.
        $body = (new VerifyRequest($cfg['BG_APP_KEY'], '', 'login', VerifyRequest::newRequestId()))->toJson();
        $headers = Signer::headers($cfg['BG_SECRET_ID'], $cfg['BG_SECRET_KEY'], $body);
        $first = $rawVerify($body, $headers);
        $second = $rawVerify($body, $headers);
        $r = ['title' => '截获一个已签名的 verify 请求并原样重发', 'expect' => '第二次 CallerError · 401 NONCE_REUSED',
            'explain' => "第一次正常处理（{$first['category']} · {$first['reason']}）。签名里的 nonce 在 Redis 中只能用一次，原样重发被判为重放。合法重试应由 SDK 重新签名。",
            'outcome' => $second];
        break;

    case 'stale_signature':
        $body = (new VerifyRequest($cfg['BG_APP_KEY'], '', 'login', VerifyRequest::newRequestId()))->toJson();
        $r = ['title' => '发送 10 分钟前签名的请求', 'expect' => 'CallerError · 401 TIMESTAMP_EXPIRED',
            'explain' => '签名带时间戳，与 gateway 时间相差超过 ±300 秒即拒绝，旧请求即使 nonce 没用过也无法重放；也能帮助发现服务器时钟不准。',
            'outcome' => $rawVerify($body, Signer::headers($cfg['BG_SECRET_ID'], $cfg['BG_SECRET_KEY'], $body, time() - 600))];
        break;

    case 'flood':
        $counts = [];
        for ($i = 0; $i < 40; $i++) {
            [$status] = $rec->browserCall($cfg['internal_endpoint'] . '/v1/challenges', 'http://localhost:8080', ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login']);
            $counts[$status] = ($counts[$status] ?? 0) + 1;
        }
        // Keep only a few exchanges so the page stays readable.
        $rec->calls = array_merge(array_slice($rec->calls, 0, 2), array_slice($rec->calls, -2));
        $ok = $counts[200] ?? 0;
        $limited = $counts[429] ?? 0;
        $r = ['title' => '脚本 1 秒内刷 40 次签发接口（伪造 Origin）', 'expect' => '同一 IP 每分钟累计超过 30 次后返回 429',
            'explain' => "结果：{$ok} 次成功、{$limited} 次被限流（演示配置为每 IP 每分钟 30 次）。注意脚本可以随意伪造 Origin 头，Origin 只约束浏览器，不能当作身份。限流按 IP 计，同一分钟内再点「脚本自动求解」也会被限流。",
            'outcome' => ['category' => $limited > 0 ? 'Rejected' : 'Passed', 'label' => $limited > 0 ? '已触发限流' : '未触发限流', 'reason' => "200×{$ok}，429×{$limited}"]];
        break;

    case 'bot_solve':
        $base = $cfg['internal_endpoint'];
        $origin = 'http://localhost:8080';
        // A script can forge "clean browser" signals; without them NO_SIGNALS
        // alone escalates it to an interactive puzzle.
        $signals = ['user_agent' => 'Mozilla/5.0 (Macintosh) Chrome/140', 'ms_to_click' => 2600,
            'pointer_moves_before_click' => 40, 'pointer_type' => 'mouse'];
        [$s1, $ch] = $rec->browserCall("$base/v1/challenges", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login', 'signals' => $signals],
            ['User-Agent' => $signals['user_agent']]);
        if ($s1 !== 200) {
            $r = ['title' => '脚本自动求解 PoW', 'expect' => 'Passed', 'explain' => '签发被拒（可能刚运行过「刷签发接口」，等一分钟限流窗口过去再试）。',
                'outcome' => ['category' => 'Unknown', 'label' => "签发失败 HTTP $s1", 'reason' => $ch['code'] ?? null]];
            break;
        }
        if (($ch['data']['kind'] ?? '') !== 'invisible') {
            // Other server-side scenarios (e.g. repeated failures) share this IP and raise its risk.
            $r = ['title' => '脚本不经浏览器，自己求解 PoW', 'expect' => 'Passed（这是 PoW 的真实局限）',
                'explain' => '这个 IP 刚有过失败记录（例如运行过「同一 IP 连续失败」），风险升高，服务端改出交互题；只会算 PoW 的脚本拿不到 token。等 10 分钟失败窗口过去再试，就能看到纯 PoW 被脚本攻破。',
                'outcome' => ['category' => 'Rejected', 'label' => '已升级', 'reason' => '本次出题：' . $ch['data']['kind']]];
            break;
        }
        $t0 = microtime(true);
        $sol = BotSolver::solve($ch['data']['algorithm'], $ch['data']['challenge_id'], $ch['data']['params']);
        $ms = (int) round((microtime(true) - $t0) * 1000);
        [, $s] = $rec->browserCall("$base/v1/solutions", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'challenge' => $ch['data']['challenge'], 'nonces' => $sol['nonces']],
            ['User-Agent' => $signals['user_agent']]);
        $token = $s['data']['token'] ?? '';
        $r = ['title' => '脚本不经浏览器，自己求解 PoW', 'expect' => 'Passed（这是 PoW 的真实局限）',
            'explain' => "脚本伪造了一份正常浏览器的信号，再用 PHP 在服务器上 {$ms} 毫秒完成了 " . number_format($sol['attempts']) . ' 次哈希，拿到了真 token。PoW 只提高批量请求的成本，不能区分人和机器；需要配合限流、按风险调高难度和业务规则。',
            'outcome' => $verify($app1(), $cfg['BG_APP_KEY'], $token, 'login')];
        break;

    case 'headless_signals':
    case 'no_signals':
        // The same adaptive "login" action, asked for by a clean browser and by a script.
        $base = $cfg['internal_endpoint'] . '/v1/challenges';
        $ua = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/140.0.0.0';
        $clean = ['user_agent' => $ua, 'ms_to_click' => 2600,
            'pointer_moves_before_click' => 40, 'pointer_type' => 'mouse'];
        $bad = $scenario === 'no_signals' ? null : $clean + ['webdriver' => true, 'headless_ua' => true, 'software_gl' => true];
        [, $a] = $rec->browserCall($base, 'http://localhost:8080', ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login', 'signals' => $clean], ['User-Agent' => $ua]);
        $payload = ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login'];
        if ($bad !== null) {
            $payload['signals'] = $bad;
        }
        [$status, $b] = $rec->browserCall($base, 'http://localhost:8080', $payload, ['User-Agent' => $ua]);
        if ($status !== 200) {
            json_out(['scenario' => $scenario, 'error' => "签发失败 HTTP $status（可能刚运行过「刷签发接口」，等一分钟再试）", 'calls' => $rec->calls]);
        }
        $r = $scenario === 'no_signals'
            ? ['title' => '脚本直接调签发接口，不带任何浏览器信号', 'expect' => '正常浏览器：无感；脚本：随机一种交互题',
                'explain' => '没有信号本身就是信号（NO_SIGNALS +40）：真实浏览器里的组件一定会上报。中等风险从已启用的交互题池里随机出题，攻击者没法只针对一种题优化。风险分不会返回给浏览器。']
            : ['title' => '无头浏览器特征（webdriver、HeadlessChrome UA、软件渲染 WebGL）', 'expect' => '正常浏览器：无感；无头浏览器：三维空间推理 + argon2id-target-v1',
                'explain' => '命中 WEBDRIVER、HEADLESS_UA、SOFTWARE_GL，风险分 100，进入高风险档：出列表中最难的三维空间推理题（spatial_3d），并自动切换为内存困难的 argon2id-target-v1。注意浏览器信号仍可被伪造，所以还要结合 Worker 一致性与服务端请求头信号。'];
        $r['outcome'] = ['category' => 'Rejected', 'label' => '已升级',
            'reason' => "正常浏览器：{$kinds[$a['data']['kind']]}、{$describePow($a)}；本次：{$kinds[$b['data']['kind']]}、{$describePow($b)}"];
        break;

    case 'worker_mismatch':
        // Stealth plugin hides navigator.webdriver on main thread, leaving
        // DedicatedWorker WorkerNavigator out of sync (worker_mismatch: true).
        $base = $cfg['internal_endpoint'] . '/v1/challenges';
        $ua = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36';
        $clean = ['user_agent' => $ua, 'ms_to_click' => 2400,
            'pointer_moves_before_click' => 36, 'pointer_type' => 'mouse'];
        // Main thread reports webdriver=false, but worker_mismatch (+45) +
        // prototype patch native_tampered (+40) reaches 85 >= 70 (high risk).
        $stealth = $clean + ['webdriver' => false, 'worker_mismatch' => true, 'native_tampered' => true];
        [, $a] = $rec->browserCall($base, 'http://localhost:8080', ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login', 'signals' => $clean], ['User-Agent' => $ua]);
        [$status, $b] = $rec->browserCall($base, 'http://localhost:8080', ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login', 'signals' => $stealth], ['User-Agent' => $ua]);
        if ($status !== 200) {
            json_out(['scenario' => $scenario, 'error' => "签发失败 HTTP $status（可能刚运行过「刷签发接口」，等一分钟再试）", 'calls' => $rec->calls]);
        }
        $r = [
            'title' => '无头 / Worker 环境伪装不一致（worker_mismatch → 高风险 Argon2id）',
            'expect' => '主线程伪装 webdriver=false 仍被识破：升级为空间推理 + argon2id-target-v1',
            'explain' => '许多反检测插件只改写主线程 window.navigator（留下 NATIVE_TAMPERED +40），却漏掉 DedicatedWorker 里的 WorkerNavigator（命中 WORKER_MISMATCH +45；单独命中也已超过中风险阈值 30）。总分进入高风险档（≥70）后，gateway 不仅出最难的空间推理题，还把 PoW 升级为内存困难的 argon2id-target-v1（展开下方第二个响应可见 algorithm 与 memory_kib: 1024），缩小 GPU 批量算力优势。',
            'outcome' => ['category' => 'Rejected', 'label' => '已升级（高风险 Argon2id）',
                'reason' => "正常浏览器：{$kinds[$a['data']['kind']]}、{$describePow($a)}；伪装无头：{$kinds[$b['data']['kind']]}、{$describePow($b)}"],
        ];
        break;

    case 'relay_ip_change':
        // Solve on the demo client network (either a widget token the user
        // just solved, or an automatic solve from this container), then verify
        // from the business server reporting a different public visitor IP.
        $relayIp = '198.51.100.42';
        $usedWidgetToken = false;
        $token = $widgetToken;
        $action = $widgetAction;
        if ($token !== '') {
            $usedWidgetToken = true;
        } else {
            $base = $cfg['internal_endpoint'];
            $origin = 'http://localhost:8080';
            $ua = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/140.0.0.0';
            $clean = ['user_agent' => $ua, 'ms_to_click' => 2500,
                'pointer_moves_before_click' => 38, 'pointer_type' => 'mouse'];
            $action = 'login';
            [$s1, $ch] = $rec->browserCall("$base/v1/challenges", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'action' => $action, 'signals' => $clean], ['User-Agent' => $ua]);
            if ($s1 !== 200) {
                json_out(['scenario' => $scenario, 'error' => "签发失败 HTTP $s1（可能刚运行过「刷签发接口」，等一分钟再试）", 'calls' => $rec->calls]);
            }
            if (($ch['data']['kind'] ?? '') !== 'invisible') {
                json_out(['scenario' => $scenario,
                    'error' => '当前容器 IP 近期有失败记录，自动签发出了交互题（' . ($ch['data']['kind'] ?? '-') . '）。请先点左侧验证组件完成一次验证（不要点提交），再点本按钮测试换网段核验。',
                    'calls' => $rec->calls]);
            }
            $sol = BotSolver::solve($ch['data']['algorithm'], $ch['data']['challenge_id'], $ch['data']['params']);
            [$s2, $solved] = $rec->browserCall("$base/v1/solutions", $origin,
                ['app_key' => $cfg['BG_APP_KEY'], 'challenge' => $ch['data']['challenge'], 'nonces' => $sol['nonces'], 'signals' => $clean],
                ['User-Agent' => $ua]);
            if ($s2 !== 200) {
                json_out(['scenario' => $scenario, 'error' => "提交答案失败 HTTP $s2", 'calls' => $rec->calls]);
            }
            $token = (string) ($solved['data']['token'] ?? '');
        }
        $client = $app1();
        $boundIntent = $usedWidgetToken && $action === 'redeem' ? DEMO_REDEEM_VOUCHER : null;
        $outcome = run_verify_call(fn() => $client->verifyToken($token, $action, null, $relayIp, $boundIntent));
        $r = [
            'title' => "异地打码代答（解题网段 ≠ 业务核验访客 IP {$relayIp}）",
            'expect' => 'Passed · risk_reasons 含 VERIFY_IP_CHANGED（$result->ipChanged() === true）',
            'explain' => "代答平台在自己的网络中完成验证拿到真 token，再把 token 传给异地攻击者（业务服务器收到访客 IP {$relayIp} 并在 verifyToken(..., \$clientIp) 中透传）。gateway 比对核验网段（IPv4 /24、IPv6 /48）与解题网段不一致，在 risk_reasons 中返回 VERIFY_IP_CHANGED。因手机用户可能切换 Wi-Fi / 蜂窝网，协议默认仍返回通过，业务方可用 \$result->ipChanged() 判断，或在 Go Guard（RejectIPChange）、Laravel（reject_ip_change）、Node（rejectIpChange）、Python（reject_ip_change）中开启跨网段直接拦截。",
            'outcome' => $outcome,
            'consumed_widget_token' => $usedWidgetToken,
        ];
        break;

    case 'client_hints_mismatch':
        // Script spoofs User-Agent (and matching JS signals.user_agent) as
        // macOS Chrome, but leaves Sec-CH-UA / Sec-CH-UA-Platform contradicting it.
        $base = $cfg['internal_endpoint'] . '/v1/challenges';
        $origin = 'http://localhost:8080';
        $macUa = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36';
        $clean = ['user_agent' => $macUa, 'ms_to_click' => 2600,
            'pointer_moves_before_click' => 42, 'pointer_type' => 'mouse'];
        [, $a] = $rec->browserCall($base, $origin, ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login', 'signals' => $clean], [
            'User-Agent' => $macUa,
            'Sec-CH-UA' => '"Chromium";v="140", "Google Chrome";v="140"',
            'Sec-CH-UA-Platform' => '"macOS"',
            'Sec-CH-UA-Mobile' => '?0',
        ]);
        [$status, $b] = $rec->browserCall($base, $origin, ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login', 'signals' => $clean], [
            'User-Agent' => $macUa,
            'Sec-CH-UA' => '"Chromium";v="140", "HeadlessChrome";v="140"',
            'Sec-CH-UA-Platform' => '"Linux"',
            'Sec-CH-UA-Mobile' => '?0',
        ]);
        if ($status !== 200) {
            json_out(['scenario' => $scenario, 'error' => "签发失败 HTTP $status（可能刚运行过「刷签发接口」，等一分钟再试）", 'calls' => $rec->calls]);
        }
        $r = [
            'title' => '请求头特征矛盾（Sec-CH-UA / Platform 与 User-Agent 不符）',
            'expect' => '一致请求头：无感；矛盾请求头：命中 CLIENT_HINTS_MISMATCH 升级为交互题',
            'explain' => '自动化脚本常把 User-Agent 和 JS 里的 user_agent 一起改成 macOS Chrome，却忘了无头 Chromium 自动发送的 Sec-CH-UA（含 HeadlessChrome）或真实容器系统 Sec-CH-UA-Platform: "Linux"（或桌面 UA 却带 Sec-CH-UA-Mobile: ?1 / Sec-Fetch-Mode: navigate）。gateway 在服务端直接交叉比对 HTTP 请求头，命中 CLIENT_HINTS_MISMATCH（+35），无需信任客户端 JS 信号即可将其升级为交互题。',
            'outcome' => ['category' => 'Rejected', 'label' => '已升级（CLIENT_HINTS_MISMATCH）',
                'reason' => "一致请求头：{$kinds[$a['data']['kind']]}；矛盾请求头：{$kinds[$b['data']['kind']]}"],
        ];
        break;

    case 'failures_escalate':
        // Three failed solves from this IP (the PHP container), then a clean browser request.
        $base = $cfg['internal_endpoint'];
        $origin = 'http://localhost:8080';
        $clean = ['ms_to_click' => 2600, 'pointer_moves_before_click' => 40, 'pointer_type' => 'mouse'];
        [, $before] = $rec->browserCall("$base/v1/challenges", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login', 'signals' => $clean]);
        for ($i = 0; $i < 3; $i++) {
            [$st, $ch] = $rec->browserCall("$base/v1/challenges", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'register', 'signals' => $clean]);
            if ($st !== 200) {
                json_out(['scenario' => $scenario, 'error' => "签发失败 HTTP $st（可能刚运行过「刷签发接口」，等一分钟再试）", 'calls' => $rec->calls]);
            }
            $rec->browserCall("$base/v1/solutions", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'challenge' => $ch['data']['challenge'],
                'nonces' => array_fill(0, $ch['data']['params']['puzzles'], '0'), 'answer' => ['x' => 0, 'trajectory' => []]]);
        }
        [, $after] = $rec->browserCall("$base/v1/challenges", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'login', 'signals' => $clean]);
        $r = ['title' => '同一 IP 连续 3 次求解失败后再来', 'expect' => '之前：无感；之后：交互题（随机）',
            'explain' => 'gateway 按 IP 记录 10 分钟内的失败次数（IP_RECENT_FAILURES，每次 +10，最多 +40），这是攻击者无法伪造的服务端信号。即使浏览器信号完全正常，也会被升级。这里的 IP 是 PHP 容器，不影响你自己的浏览器。',
            'outcome' => ['category' => 'Rejected', 'label' => '已升级', 'reason' => "之前：{$before['data']['kind']}，之后：{$after['data']['kind']}"]];
        $rec->calls = array_merge(array_slice($rec->calls, 0, 1), array_slice($rec->calls, 1, 2), array_slice($rec->calls, -1));
        break;

    case 'challenge_grinding':
        // L4 anti-grinding: script cherry-picks puzzles by repeatedly requesting
        // interactive challenges and abandoning them without submitting /v1/solutions
        // (0 failed solve records). Runs against BG_APP2_KEY so BG_APP_KEY stays clean.
        $base = $cfg['internal_endpoint'] . '/v1/challenges';
        $origin = 'http://localhost:8080';
        $ua = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36';
        $clean = ['user_agent' => $ua, 'ms_to_click' => 2500, 'pointer_moves_before_click' => 36, 'pointer_type' => 'mouse'];
        $app2Key = $cfg['BG_APP2_KEY'];
        $drawn = [];
        for ($i = 0; $i < 5; $i++) {
            [$st, $abandoned] = $rec->browserCall($base, $origin, ['app_key' => $app2Key, 'action' => 'orbit', 'signals' => $clean], ['User-Agent' => $ua]);
            if ($st !== 200) {
                json_out(['scenario' => $scenario, 'error' => "签发失败 HTTP $st（连续弃答已达 12 次封禁上限或触发限流，稍后再试）", 'calls' => $rec->calls]);
            }
            $k = (string) ($abandoned['data']['kind'] ?? '-');
            $drawn[] = $kinds[$k] ?? $k;
        }
        [$st6, $after] = $rec->browserCall($base, $origin, ['app_key' => $app2Key, 'action' => 'login', 'signals' => $clean], ['User-Agent' => $ua]);
        if ($st6 === 429) {
            $r = [
                'title' => 'L4 刷题挑软柿子（连续弃答不提交 → CHALLENGE_GRINDING 熔断）',
                'expect' => '连续弃答 ≥ 12 次直接 429 RATE_LIMITED 并计入被刷指标',
                'explain' => '脚本反复请求题目却不提交答案以逃避错题统计。gateway 按应用 + IP 桶维护未核销交互题计数，连续弃答 ≥ 5 次命中 CHALLENGE_GRINDING（+50 分）锁死最难题型，累计达 12 次直接返回 HTTP 429 限流。',
                'outcome' => ['category' => 'Rejected', 'label' => '已触发挑题限流（HTTP 429）', 'reason' => 'RATE_LIMITED'],
            ];
            break;
        }
        if ($st6 !== 200) {
            json_out(['scenario' => $scenario, 'error' => "第 6 次签发失败 HTTP $st6", 'calls' => $rec->calls]);
        }
        $afterKind = (string) ($after['data']['kind'] ?? '-');
        $afterName = $kinds[$afterKind] ?? $afterKind;
        $r = [
            'title' => 'L4 刷题挑软柿子（连续 5 次弃答不提交 → CHALLENGE_GRINDING）',
            'expect' => '0 错题记录仍被识破：正常浏览器信号在 adaptive 登录下被直接锁死三维空间推理 + 高难度 PoW',
            'explain' => '传统脚本或多模态 VLM Agent 常遇到低置信度难题就直接丢弃不提交（0 失败记录），反复重抽直到抽中简单题。gateway 按应用 + IP 维护连续未核销交互题计数：前 5 次弃答（' . implode(' → ', $drawn) . '）后，第 6 次即使携带满分正常浏览器信号请求 adaptive 登录，也立即命中 CHALLENGE_GRINDING（+50 分，强制高风险），直接锁死最高难度题「' . $afterName . '」并升级 PoW（连续弃答达 12 次将直接 429 封禁）。本演示在「演示论坛」应用上执行，不影响左侧「演示商城」表单。',
            'outcome' => ['category' => 'Rejected', 'label' => '已锁死最高难度题（CHALLENGE_GRINDING）',
                'reason' => "连续弃答 5 题后出题：{$afterName}、{$describePow($after)}"],
        ];
        break;

    case 'session_mismatch':
        // L4 split-session detection: pure browser fetches /v1/challenges with clean
        // Chrome headers & signals, then hands the challenge JSON to a bare Python
        // worker (different User-Agent / stripped Client Hints / omitted signals)
        // calling /v1/solutions.
        $base = $cfg['internal_endpoint'];
        $origin = 'http://localhost:8080';
        $chromeUa = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36';
        $clean = ['user_agent' => $chromeUa, 'ms_to_click' => 2400, 'pointer_moves_before_click' => 38, 'pointer_type' => 'mouse'];
        $browserHeaders = [
            'User-Agent' => $chromeUa,
            'Sec-CH-UA' => '"Chromium";v="140", "Google Chrome";v="140"',
            'Sec-CH-UA-Platform' => '"macOS"',
            'Sec-CH-UA-Mobile' => '?0',
        ];
        [$s1, $ch] = $rec->browserCall("$base/v1/challenges", $origin, [
            'app_key' => $cfg['BG_APP_KEY'],
            'action' => 'login',
            'signals' => $clean,
        ], $browserHeaders);
        if ($s1 === 200 && ($ch['data']['kind'] ?? '') !== 'invisible') {
            [$s1, $ch] = $rec->browserCall("$base/v1/challenges", $origin, [
                'app_key' => $cfg['BG_APP_KEY'],
                'action' => 'login',
                'fallback' => true,
                'signals' => $clean,
            ], $browserHeaders);
        }
        if ($s1 !== 200 || !in_array($ch['data']['kind'] ?? '', ['invisible', 'fallback'], true)) {
            json_out(['scenario' => $scenario, 'error' => "签发失败或当前容器处于高风险状态（HTTP $s1），请稍后再试", 'calls' => $rec->calls]);
        }
        $sol = BotSolver::solve($ch['data']['algorithm'], $ch['data']['challenge_id'], $ch['data']['params']);
        // Bare Python solver submits /v1/solutions without signals and with mismatched UA / Client Hints.
        [$s2, $solved] = $rec->browserCall("$base/v1/solutions", $origin, [
            'app_key' => $cfg['BG_APP_KEY'],
            'challenge' => $ch['data']['challenge'],
            'nonces' => $sol['nonces'],
        ], ['User-Agent' => 'python-requests/2.32.3']);
        if ($s2 !== 200) {
            json_out(['scenario' => $scenario, 'error' => "提交答案失败 HTTP $s2", 'calls' => $rec->calls]);
        }
        $splitToken = (string) ($solved['data']['token'] ?? '');
        $client = $app1();
        $outcome = run_verify_call(fn() => $client->verifyToken($splitToken, 'login'));
        $r = [
            'title' => 'L4 跨会话拆解打码（真机取题 → 裸 Python 集群交卷 → SESSION_MISMATCH）',
            'expect' => 'Passed 但升级为 high 高风险（STEP_UP_HIGH_RISK）：risk_reasons 含 SESSION_MISMATCH + NO_SIGNALS',
            'explain' => '高阶黑产常用一台纯净真机浏览器只负责调用 /v1/challenges 拿低风险题目，再把 JSON 转交给后端 Python/Go 算力集群调 /v1/solutions（裸脚本 TLS/UA 栈且省略 signals）。L4 在 challenge 密文中封印签发时的 UA / TLS / Client-Hints / 信号封套指纹：提交阶段环境变化立即命中 SESSION_MISMATCH（+35）并补计缺失的 NO_SIGNALS（+40），总分 75 升入 high 高风险，触发服务端 SDK 的 STEP_UP_HIGH_RISK 二次验证拦截（在 strict / fortress 档位下更会在提交阶段直接要求二轮异构追问或拒绝）。',
            'outcome' => $outcome,
        ];
        break;

    case 'random_click':
        // A script that cannot read the image clicks at random, but with
        // plausible timing, against the shape-counting puzzle.
        $base = $cfg['internal_endpoint'];
        $origin = 'http://localhost:8080';
        $clean = ['ms_to_click' => 2600, 'pointer_moves_before_click' => 40, 'pointer_type' => 'mouse'];
        [$st, $ch] = $rec->browserCall("$base/v1/challenges", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'action' => 'pay', 'signals' => $clean]);
        if ($st !== 200) {
            json_out(['scenario' => $scenario, 'error' => "签发失败 HTTP $st（可能刚运行过「刷签发接口」，等一分钟再试）", 'calls' => $rec->calls]);
        }
        $c = $ch['data'];
        $pow = BotSolver::solve($c['algorithm'], $c['challenge_id'], $c['params']);
        $clicks = [];
        $t = 900;
        for ($i = 0; $i < $c['click']['targets']; $i++) {
            $t += random_int(500, 1200);
            $clicks[] = [$t, random_int(10, $c['click']['width'] - 10), random_int(10, $c['click']['height'] - 10)];
        }
        [$st] = $rec->browserCall("$base/v1/solutions", $origin, ['app_key' => $cfg['BG_APP_KEY'], 'challenge' => $c['challenge'], 'nonces' => $pow['nonces'],
            'answer' => ['clicks' => $clicks, 'moves_between' => array_fill(0, count($clicks), 12)], 'signals' => $clean]);
        $r = ['title' => '脚本对图形点选题随机点击', 'expect' => 'ANSWER_INVALID',
            'explain' => "题目是「{$c['click']['prompt']}」。脚本读得懂文字提示，但不会数点数和边数、也找不到位置，随机点 {$c['click']['targets']} 下几乎不可能全中（还要顺序正确）。这道题对通用多模态大模型也极难；但专门训练的检测模型可以攻破它，所以它仍然只是提高成本。",
            'outcome' => ['category' => $st === 200 ? 'Passed' : 'Rejected', 'label' => $st === 200 ? '意外通过' : '拒绝（solve 阶段）', 'http' => $st, 'reason' => $st === 422 ? 'ANSWER_INVALID' : null]];
        break;

    case 'verify_token':
        // Used by the in-page script scenarios: verify whatever token they obtained.
        $action = in_array($_POST['action'] ?? '', $validActions, true) ? (string) $_POST['action'] : 'register';
        $boundIntent = $action === 'redeem' ? DEMO_REDEEM_VOUCHER : null;
        $r = ['title' => '业务服务器核验脚本拿到的 token', 'expect' => '看 risk_level 和 risk_reasons',
            'explain' => '即使脚本通过了滑块，业务服务器仍能从 verify 结果中看到题型和风险原因，可据此追加验证。',
            'outcome' => $verify($app1(), $cfg['BG_APP_KEY'], $widgetToken, $action, visitor_ip(), $boundIntent)];
        break;

    default:
        json_out(['error' => '未知场景'], 400);
}

json_out(['scenario' => $scenario] + $r + ['calls' => $rec->calls]);
