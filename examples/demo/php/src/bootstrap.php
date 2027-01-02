<?php

declare(strict_types=1);

// Shared setup for the demo pages. The SDK is loaded with its plain
// autoloader; a Composer project would use vendor/autoload.php instead.
require getenv('BG_SDK_AUTOLOAD') ?: '/sdk/php/autoload.php';
require __DIR__ . '/RecordingTransport.php';
require __DIR__ . '/BotSolver.php';

use BotGuard\Client;
use BotGuard\Exception\CallerErrorException;
use BotGuard\Exception\ProtocolException;
use BotGuard\Exception\UnknownResultException;
use BotGuard\VerifyRequest;
use BotGuard\VerifyResult;

/** Server-rendered voucher code bound to a bgi1 intent ticket on the redeem tab. */
const DEMO_REDEEM_VOUCHER = 'DEMO-2027-GIFT';

/** @return array<string, string> credentials written by seed.sh */
function demo_config(): array
{
    static $cfg = null;
    if ($cfg !== null) {
        return $cfg;
    }
    $file = getenv('BG_DEMO_ENV') ?: '/shared/demo.env';
    $cfg = [];
    foreach (is_readable($file) ? file($file, FILE_IGNORE_NEW_LINES | FILE_SKIP_EMPTY_LINES) : [] as $line) {
        [$k, $v] = array_pad(explode('=', $line, 2), 2, '');
        $cfg[trim($k)] = trim($v);
    }
    $cfg['public_endpoint'] = getenv('BG_PUBLIC_ENDPOINT') ?: 'http://localhost:8090';
    // Through lan.sh's HTTPS proxy (a phone on the local network), the
    // gateway is served from the same HTTPS origin; local visitors keep the
    // plain localhost gateway, whose certificate problem they never see.
    $lan = getenv('BG_LAN_ORIGIN') ?: '';
    if ($lan !== '' && ($_SERVER['HTTP_X_FORWARDED_PROTO'] ?? '') === 'https'
        && 'https://' . ($_SERVER['HTTP_HOST'] ?? '') === $lan) {
        $cfg['public_endpoint'] = $lan;
    }
    $cfg['internal_endpoint'] = getenv('BG_INTERNAL_ENDPOINT') ?: 'http://localhost:8090';
    return $cfg;
}

function demo_ready(): bool
{
    $c = demo_config();
    return ($c['BG_APP_KEY'] ?? '') !== '' && ($c['BG_SECRET_KEY'] ?? '') !== '';
}

function client_for(string $secretId, string $secretKey, RecordingTransport $recorder, ?string $appKey = null): Client
{
    $options = ['transport' => $recorder];
    if ($appKey !== null && $appKey !== '') {
        $options['app_key'] = $appKey;
    }
    return new Client(demo_config()['internal_endpoint'], $secretId, $secretKey, $options);
}

/**
 * Pre-signs an offline bgi1 intent ticket binding "redeem" to
 * DEMO_REDEEM_VOUCHER so index.php can render intent="..." with zero extra
 * AJAX round-trip.
 */
function demo_redeem_intent(): string
{
    if (!demo_ready()) {
        return '';
    }
    $cfg = demo_config();
    $client = client_for($cfg['BG_SECRET_ID'], $cfg['BG_SECRET_KEY'], new RecordingTransport(), $cfg['BG_APP_KEY']);
    return $client->signIntent('redeem', DEMO_REDEEM_VOUCHER, 3600);
}

/**
 * Returns the visitor IP only when REMOTE_ADDR is a valid IPv4/IPv6 literal,
 * so verifyToken(..., $clientIp) omits client_ip instead of failing on bad input.
 */
function visitor_ip(): ?string
{
    $raw = trim((string) ($_SERVER['REMOTE_ADDR'] ?? ''));
    return $raw !== '' && filter_var($raw, FILTER_VALIDATE_IP) !== false ? $raw : null;
}

/**
 * Runs one verify closure and maps it onto the four contract outcomes, exactly
 * as a business server should branch on them.
 *
 * @param callable(): VerifyResult $call
 * @return array<string, mixed>
 */
function run_verify_call(callable $call): array
{
    try {
        $r = $call();
        if ($r->passed()) {
            $reason = $r->riskReasons !== [] ? 'risk_reasons: ' . implode(', ', $r->riskReasons) : null;
            return ['category' => 'Passed', 'label' => '通过', 'step_up' => $r->stepUp(),
                'ip_changed' => $r->ipChanged(), 'reason' => $reason, 'detail' => $r->toArray()];
        }
        return ['category' => 'Rejected', 'label' => '拒绝', 'reason' => $r->reason, 'detail' => $r->toArray()];
    } catch (CallerErrorException $e) {
        return ['category' => 'CallerError', 'label' => '调用方错误', 'reason' => $e->errorCode, 'http' => $e->httpStatus, 'message' => $e->getMessage()];
    } catch (ProtocolException $e) {
        return ['category' => 'Unknown', 'label' => '结果未知（协议错误）', 'http' => $e->httpStatus, 'message' => $e->getMessage()];
    } catch (UnknownResultException $e) {
        return ['category' => 'Unknown', 'label' => '结果未知', 'reason' => $e->errorCode, 'http' => $e->httpStatus,
            'retry_after' => $e->retryAfter, 'message' => $e->getMessage()];
    }
}

/** @return array<string, mixed> */
function run_verify(Client $client, VerifyRequest $req): array
{
    return run_verify_call(fn() => $client->verify($req));
}

/** @param array<string, mixed> $data */
function json_out(array $data, int $status = 200): never
{
    http_response_code($status);
    header('Content-Type: application/json; charset=utf-8');
    header('Cache-Control: no-store');
    echo json_encode($data, JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES | JSON_PRETTY_PRINT);
    exit;
}

function h(string $s): string
{
    return htmlspecialchars($s, ENT_QUOTES | ENT_SUBSTITUTE, 'UTF-8');
}

function mask(string $s, int $keep = 6): string
{
    return strlen($s) <= $keep ? $s : substr($s, 0, $keep) . '…';
}

/**
 * Completes a form submission after verifyToken() returns one of the four
 * contract outcomes.
 *
 * @param array<string, mixed> $outcome
 * @param list<array<string, mixed>> $calls
 * @param callable(): string $onPass
 */
function respond_form(string $token, array $outcome, array $calls, callable $onPass, string $action = 'login', ?string $intent = null): never
{
    // Keep the token (with its action and optional intent) so the replay scenario can try it again.
    if ($token !== '') {
        $_SESSION['last_token'] = $token;
        $_SESSION['last_action'] = $action;
        $_SESSION['last_intent'] = $intent;
    }
    // A step-up token was cheap for a bot to get: ask for a second check first.
    $category = ($outcome['step_up'] ?? null) !== null ? 'StepUp' : $outcome['category'];
    $business = match ($category) {
        'StepUp' => "需要再验一次（{$outcome['step_up']}）：真实业务在这里要求短信验证码，验过才继续",
        'Passed' => $onPass() . risk_note($outcome['detail']),
        'Rejected' => '人机验证未通过，请重新验证后再提交',
        'CallerError' => '服务配置错误，请联系管理员（不要提示用户重试）',
        default => '验证服务暂时不可用，请稍后再试（不要放行）',
    };
    json_out(['business' => $business, 'outcome' => $outcome, 'calls' => $calls]);
}

/**
 * The integration a business server actually needs: validate the form,
 * verify the token with the SDK (action fixed by the handler, never taken
 * from the browser), and only then run the business operation. The risk
 * fields let the business add its own checks, e.g. SMS for high risk.
 *
 * @param callable(string): string $onSuccess
 */
function handle_form(string $action, callable $onSuccess): never
{
    if ($_SERVER['REQUEST_METHOD'] !== 'POST') {
        json_out(['error' => 'POST only'], 405);
    }
    session_start();
    $cfg = demo_config();

    // 1. Ordinary field validation first; it must not consume the token.
    $username = trim((string) ($_POST['username'] ?? ''));
    $password = (string) ($_POST['password'] ?? '');
    if ($username === '' || $password === '') {
        json_out(['business' => '请填写用户名和密码（尚未调用 BotGuard，token 未被消耗）', 'outcome' => null, 'calls' => []]);
    }

    // 2. Verify, forwarding visitor client_ip when valid.
    $token = (string) ($_POST['botguard_token'] ?? '');
    $clientIp = visitor_ip();
    $recorder = new RecordingTransport();
    $client = client_for($cfg['BG_SECRET_ID'], $cfg['BG_SECRET_KEY'], $recorder, $cfg['BG_APP_KEY']);
    $outcome = run_verify_call(fn() => $client->verifyToken($token, $action, null, $clientIp));

    // 3. Only a pass may continue.
    respond_form($token, $outcome, $recorder->calls, fn() => $onSuccess($username), $action);
}

/** @param array<string, mixed> $detail */
function risk_note(array $detail): string
{
    $kinds = [
        'invisible' => '无感验证', 'slider' => '滑块验证', 'rotate' => '旋转对齐验证', 'jigsaw' => '推理拼图验证',
        'slider_orbit' => '曲线轨道滑块', 'click_order' => '语序点选', 'click_icon' => '图标点选',
        'trace_end' => '穿插丝带追踪', 'spatial' => '空间推理', 'click_text' => '文字点选',
        'click_shape' => '图形点选', 'clock' => '时钟读数', 'grid_count' => '六宫格计数',
        'mirror' => '镜像辨别', 'gestalt' => '格式塔与拓扑选格',
        'shadow_anomaly' => '3D假影子立辨', 'hybrid_pop' => '背景巨像跃出', 'gabor_pop' => '波纹圆环跃出',
        'motion' => '动态迷彩跃出', 'slit_scan' => '百叶窗狭缝透视',
        'spatial_3d' => '三维空间推理', 'fallback' => '无障碍备用验证',
    ];
    $kind = $kinds[$detail['challenge_kind'] ?? ''] ?? '未知方式';
    $reasons = is_array($detail['risk_reasons'] ?? null) && $detail['risk_reasons'] !== []
        ? '，风险原因：' . implode(', ', $detail['risk_reasons'])
        : '';
    return "。本次通过方式：{$kind}，风险等级：" . ($detail['risk_level'] ?? '-') . $reasons;
}
