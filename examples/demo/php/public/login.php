<?php

declare(strict_types=1);

// Reference server integration for the adaptive "login" action (see seed.sh):
// validate form fields first, then verify the single-use token with fixed
// action and visitor client_ip (when valid) so cross-network relay solves
// surface VERIFY_IP_CHANGED.
require __DIR__ . '/../src/bootstrap.php';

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

// 2. Forward visitor client_ip only when valid, and keep action fixed on the server.
$token = (string) ($_POST['botguard_token'] ?? '');
$rawIp = trim((string) ($_SERVER['REMOTE_ADDR'] ?? ''));
$clientIp = $rawIp !== '' && filter_var($rawIp, FILTER_VALIDATE_IP) !== false ? $rawIp : null;

$recorder = new RecordingTransport();
$client = client_for($cfg['BG_SECRET_ID'], $cfg['BG_SECRET_KEY'], $recorder, $cfg['BG_APP_KEY']);
$outcome = run_verify_call(fn() => $client->verifyToken($token, 'login', null, $clientIp));

// 3. Branch on Passed / StepUp / Rejected / CallerError / Unknown.
respond_form($token, $outcome, $recorder->calls, fn() => "登录成功：欢迎，{$username}（演示站不校验密码）");
