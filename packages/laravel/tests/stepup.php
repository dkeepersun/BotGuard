<?php
// Step-up policy of BotGuard\Laravel\BotGuard, without a Laravel install:
// php packages/laravel/tests/stepup.php (monorepo only; uses packages/php).
declare(strict_types=1);
namespace Psr\Log { interface LoggerInterface { public function info($m, array $c = []); public function error($m, array $c = []); } }
namespace {
require __DIR__ . '/../../php/autoload.php';
require __DIR__ . '/../src/BotGuard.php';
use BotGuard\Client; use BotGuard\Laravel\BotGuard; use BotGuard\Transport\{TransportInterface, Response};
final class Log implements Psr\Log\LoggerInterface { public array $lines = []; public function info($m, array $c = []) { $this->lines[] = "info: $m"; } public function error($m, array $c = []) { $this->lines[] = "error: $m"; } }
final class Fake implements TransportInterface {
    /** @var list<array<string, mixed>> */
    public array $bodies = [];
    public function __construct(private string $extra) {}
    public function post(string $url, array $headers, string $body): Response {
        $b = json_decode($body, true);
        $this->bodies[] = $b;
        return new Response(200, [], '{"code":"OK","data":{"success":true,"app_key":"' . $b['app_key'] . '","action":"' . $b['action'] . '","verified_at":1' . $this->extra . '}}');
    }
}
$fails = 0;
$check = function (string $name, bool $ok) use (&$fails) { echo ($ok ? 'ok   ' : 'FAIL ') . $name . "\n"; if (!$ok) $fails++; };
$client = fn (string $extra) => new Client('https://gw.example', 'key_test_1', 'secret', ['app_key' => 'app_test_1', 'transport' => new Fake($extra)]);
$cases = [
    'fallback' => [',"challenge_kind":"fallback","risk_level":"low","risk_reasons":["FALLBACK_CHOSEN"]', BotGuard::STEP_UP_FALLBACK],
    'degraded' => [',"challenge_kind":"invisible","risk_level":"low","risk_reasons":["CAPACITY_DEGRADED"]', BotGuard::STEP_UP_DEGRADED],
    'high_risk' => [',"challenge_kind":"spatial","risk_level":"high","risk_reasons":["WEBDRIVER"]', BotGuard::STEP_UP_HIGH_RISK],
];
foreach ($cases as $key => [$extra, $why]) {
    $log = new Log();
    $g = new BotGuard($client($extra), $log);
    $check("$key rejected by default", $g->passes('tok', 'login') === false && $g->lastStepUp() === $why && str_contains(implode("\n", $log->lines), $why));
    $check("$key verify() unchanged", $g->verify('tok', 'login')->passed() === true);
    $g = new BotGuard($client($extra), new Log(), [$key => true]);
    $check("$key allowed when accepted", $g->passes('tok', 'login') === true && $g->lastStepUp() === null);
    $g = new BotGuard($client($extra), new Log(), [$key => 'true']);
    $check("$key: only bool true accepts (provider casts env strings)", $g->passes('tok', 'login') === false);
}
$g = new BotGuard($client(',"challenge_kind":"slider","risk_level":"medium"'), new Log());
$check('ordinary pass', $g->passes('tok', 'login') === true && $g->lastStepUp() === null);
$g = new BotGuard($client(''), new Log());
$check('older gateway without risk fields', $g->passes('tok', 'login') === true);

// botguard.origins
$origins = ['https://shop.example.com', ' HTTPS://*.Example.org/ '];
$want = [
    'https://shop.example.com' => true, 'https://a.example.org' => true, 'https://a.b.example.org' => true,
    'https://example.org' => false, 'https://evil-example.org' => false, 'https://a.example.org.evil.cn' => false,
    'http://a.example.org' => false, 'https://a.example.org:8443' => false, 'https://other.example.com' => false,
];
foreach ($want as $origin => $ok) {
    $g = new BotGuard($client(',"risk_level":"low","origin":"' . $origin . '"'), new Log(), [], $origins);
    $check("origin $origin " . ($ok ? 'allowed' : 'refused'), $g->passes('tok', 'login') === $ok);
}
$g = new BotGuard($client(',"risk_level":"low"'), new Log(), [], $origins);
$check('origin missing (older gateway) refused', $g->passes('tok', 'login') === false);
$g = new BotGuard($client(',"origin":"https://any.example"'), new Log(), [], []);
$check('no origins configured: not checked', $g->passes('tok', 'login') === true);
$log = new Log();
$g = new BotGuard($client(',"origin":"https://shop.example.com"'), $log, [], ['https://shop.example.com', 'shop.example.com/']);
$check('malformed origins refuse every pass, logged', $g->passes('tok', 'login') === false && str_contains(implode("\n", $log->lines), 'error: '));

// botguard.send_client_ip & botguard.reject_ip_change
$fake = new Fake(',"risk_level":"low"');
$g = new BotGuard(new Client('https://gw.example', 'key_test_1', 'secret', ['app_key' => 'app_test_1', 'transport' => $fake]), new Log());
$check('send_client_ip off: client_ip omitted', $g->passes('tok', 'login') === true && !array_key_exists('client_ip', $fake->bodies[0]));

foreach (['203.0.113.8', '2001:db8::42'] as $validIp) {
    $fake = new Fake(',"risk_level":"low"');
    $g = new BotGuard(
        new Client('https://gw.example', 'key_test_1', 'secret', ['app_key' => 'app_test_1', 'transport' => $fake]),
        new Log(),
        [],
        [],
        static fn (): string => $validIp,
    );
    $check("send_client_ip forwards $validIp", $g->passes('tok', 'login') === true && ($fake->bodies[0]['client_ip'] ?? null) === $validIp);
}

foreach (['null' => null, 'empty' => '', 'malformed' => 'not-an-ip', 'with port' => '203.0.113.8:8080', 'too long' => str_repeat('1', 65)] as $label => $rawIp) {
    $fake = new Fake(',"risk_level":"low"');
    $log = new Log();
    $g = new BotGuard(
        new Client('https://gw.example', 'key_test_1', 'secret', ['app_key' => 'app_test_1', 'transport' => $fake]),
        $log,
        [],
        [],
        static fn (): ?string => $rawIp,
    );
    $check("send_client_ip omits $label request->ip() safely", $g->passes('tok', 'login') === true && !array_key_exists('client_ip', $fake->bodies[0]) && $log->lines === []);
}

// Explicit $clientIp on verify() overrides resolver and validates caller input.
$fake = new Fake(',"risk_level":"low"');
$g = new BotGuard(
    new Client('https://gw.example', 'key_test_1', 'secret', ['app_key' => 'app_test_1', 'transport' => $fake]),
    new Log(),
    [],
    [],
    static fn (): string => '203.0.113.1',
);
$resExplicit = $g->verify('tok', 'login', 'req-explicit', '198.51.100.9');
$check('verify() explicit clientIp sent', $resExplicit->passed() && ($fake->bodies[0]['client_ip'] ?? null) === '198.51.100.9');
$caughtBadIp = null;
try {
    $g->verify('tok2', 'login', 'req-bad', '198.51.100.9:8080');
} catch (\BotGuard\Exception\CallerErrorException $e) {
    $caughtBadIp = $e;
}
$check('verify() explicit malformed clientIp throws CallerErrorException', $caughtBadIp !== null && $caughtBadIp->errorCode === 'INVALID_REQUEST' && count($fake->bodies) === 1);

// reject_ip_change policy: off by default, rejects VERIFY_IP_CHANGED and IP_CHANGED when enabled.
foreach (['VERIFY_IP_CHANGED', 'IP_CHANGED'] as $reason) {
    $extra = ',"challenge_kind":"slider","risk_level":"medium","risk_reasons":["' . $reason . '"]';
    $gDefault = new BotGuard($client($extra), new Log());
    $check("$reason allowed when reject_ip_change is false", $gDefault->passes('tok', 'login') === true && $gDefault->lastStepUp() === null);

    $log = new Log();
    $gStrict = new BotGuard($client($extra), $log, [], [], null, true);
    $check("$reason rejected when reject_ip_change is true", $gStrict->passes('tok', 'login') === false
        && $gStrict->lastStepUp() === null
        && str_contains(implode("\n", $log->lines), 'info: '));
    $resStrict = $gStrict->verify('tok', 'login');
    $check("$reason verify() remains passed with ipChanged()", $resStrict->passed() === true && $resStrict->ipChanged() === true);
}
// High-risk token rejected for reject_ip_change reports lastStepUp() === null (re-verify, not SMS step-up).
$gHighIp = new BotGuard($client(',"challenge_kind":"spatial","risk_level":"high","risk_reasons":["VERIFY_IP_CHANGED"]'), new Log(), [], [], null, true);
$check('reject_ip_change precedes step-up without setting lastStepUp', $gHighIp->passes('tok', 'login') === false && $gHighIp->lastStepUp() === null);

$gCleanStrict = new BotGuard($client(',"challenge_kind":"slider","risk_level":"low","risk_reasons":["NO_SIGNALS"]'), new Log(), [], [], null, true);
$check('reject_ip_change lets non-changed pass through', $gCleanStrict->passes('tok', 'login') === true);

if (!function_exists('env')) {
    function env(string $k, mixed $default = null): mixed { return $default; }
}
$cfg = require __DIR__ . '/../config/botguard.php';
$check('config defaults send_client_ip and reject_ip_change to false', ($cfg['send_client_ip'] ?? null) === false && ($cfg['reject_ip_change'] ?? null) === false);

echo $fails ? "$fails FAILED\n" : "all passed\n";
exit($fails ? 1 : 0);
}
