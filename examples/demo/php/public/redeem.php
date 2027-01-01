<?php

declare(strict_types=1);

// Reference server integration for high-value "redeem" (see seed.sh):
// - seed.sh enables -require-intent -durable-consume (3x3 grid_count + SQL ledger);
// - index.php pre-signs DEMO_REDEEM_VOUCHER via $client->signIntent('redeem', ...)
//   into <botguard-widget intent="..."> with zero extra AJAX round-trip;
// - POST verifies ['client_ip' => $clientIp, 'intent' => $voucher] so tampering
//   the voucher after solving is rejected with INTENT_MISMATCH (without burning
//   the token), while a valid pass is persisted in MySQL botguard_consumed_token.
require __DIR__ . '/../src/bootstrap.php';

if ($_SERVER['REQUEST_METHOD'] !== 'POST') {
    json_out(['error' => 'POST only'], 405);
}
session_start();
$cfg = demo_config();

// 1. Ordinary field validation first; it must not consume the token.
$username = trim((string) ($_POST['username'] ?? ''));
$password = (string) ($_POST['password'] ?? '');
$voucher = array_key_exists('voucher', $_POST) ? (string) $_POST['voucher'] : DEMO_REDEEM_VOUCHER;
if ($username === '' || $password === '' || trim($voucher) === '') {
    json_out(['business' => '请填写用户名、密码和兑换券码（尚未调用 BotGuard，token 未被消耗）', 'outcome' => null, 'calls' => []]);
}

// 2. Verify with fixed action, visitor client_ip, and exact business intent subject.
$token = (string) ($_POST['botguard_token'] ?? '');
$clientIp = visitor_ip();
$recorder = new RecordingTransport();
$client = client_for($cfg['BG_SECRET_ID'], $cfg['BG_SECRET_KEY'], $recorder, $cfg['BG_APP_KEY']);
$outcome = run_verify_call(fn() => $client->verifyToken($token, 'redeem', [
    'client_ip' => $clientIp,
    'intent' => $voucher,
]));

// 3. Branch on Passed / StepUp / Rejected / CallerError / Unknown.
respond_form(
    $token,
    $outcome,
    $recorder->calls,
    fn() => "兑换成功（演示，已写入 SQL 防双花账本）：券码 {$voucher}，用户 {$username}",
    'redeem',
    $voucher,
);
