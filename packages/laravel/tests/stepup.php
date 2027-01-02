<?php
// Step-up policy of BotGuard\Laravel\BotGuard, without a Laravel install:
// php packages/laravel/tests/stepup.php (monorepo only; uses packages/php).
declare(strict_types=1);
namespace Psr\Log { interface LoggerInterface { public function info($m, array $c = []); public function error($m, array $c = []); } class NullLogger implements LoggerInterface { public function info($m, array $c = []) {} public function error($m, array $c = []) {} } }
namespace Illuminate\Contracts\Validation { interface ImplicitRule { public function passes($attribute, $value); public function message(); } }
namespace Illuminate\Container {
    class Container {
        private static ?self $instance = null;
        /** @var array<string, mixed> */
        public array $bindings = [];
        public static function getInstance(): self { return self::$instance ??= new self(); }
        public static function setInstance(?self $c): void { self::$instance = $c; }
        public function bound(string $id): bool { return array_key_exists($id, $this->bindings); }
        public function make(string $id): mixed {
            $v = $this->bindings[$id] ?? null;
            return $v instanceof \Closure ? $v($this) : $v;
        }
        public function singleton(string $id, \Closure $fn): void {
            $this->bindings[$id] = function ($app) use ($fn) { static $inst; return $inst ??= $fn($app); };
        }
        public function scoped(string $id, \Closure $fn): void { $this->bindings[$id] = $fn; }
    }
}
namespace Illuminate\Support {
    abstract class ServiceProvider {
        public function __construct(protected $app) {}
        protected function mergeConfigFrom(string $path, string $key): void {}
        protected function publishes(array $paths, $groups = null): void {}
        protected function callAfterResolving(string $name, \Closure $cb): void {
            if ($this->app->bound($name)) { $cb($this->app->make($name), $this->app); }
        }
    }
}
namespace Illuminate\Support\Facades {
    abstract class Facade {
        protected static $cached = true;
        abstract protected static function getFacadeAccessor(): string;
        public static function __callStatic(string $method, array $args): mixed {
            $inst = \Illuminate\Container\Container::getInstance()->make(static::getFacadeAccessor());
            return $inst->$method(...$args);
        }
    }
}
namespace Illuminate\View {
    abstract class Component {
        public $attributes = null;
    }
}
namespace {
require __DIR__ . '/../../php/autoload.php';
require __DIR__ . '/../src/BotGuard.php';
require __DIR__ . '/../src/Rules/BotGuardToken.php';
require __DIR__ . '/../src/View/Widget.php';
require __DIR__ . '/../src/BotGuardServiceProvider.php';
require __DIR__ . '/../src/Facades/BotGuard.php';
require __DIR__ . '/../src/helpers.php';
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

// reject_ip_change policy: off by default, rejects VERIFY_IP_CHANGED, IP_CHANGED, and EXACT_IP_CHANGED when enabled.
foreach (['VERIFY_IP_CHANGED', 'IP_CHANGED', 'EXACT_IP_CHANGED'] as $reason) {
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

// Shared cross-language /v1/verify outcome contract fixtures (verify() + passes()).
final class RawFixtureTransport implements TransportInterface {
    public int $calls = 0;
    public function __construct(private int $status, private array $headers, private string $body) {}
    public function post(string $url, array $headers, string $body): Response {
        $this->calls++;
        return new Response($this->status, $this->headers, $this->body);
    }
}
$outcomeSuite = json_decode((string) file_get_contents(__DIR__ . '/../../../api/fixtures/verify-outcomes-v1.json'), true);
$check('verify-outcomes-v1.json loads (36 cases)', is_array($outcomeSuite) && ($outcomeSuite['version'] ?? null) === 'v1' && count($outcomeSuite['cases'] ?? []) >= 36);
$fReq = $outcomeSuite['request'];
foreach ($outcomeSuite['cases'] as $tc) {
    $caseName = $tc['name'];
    $respSpec = $tc['response'];
    $exp = $tc['expect'];
    $normHeaders = array_change_key_case($respSpec['headers'] ?? [], CASE_LOWER);
    $nonRetryable = $exp['outcome'] === 'caller_error'
        || ($exp['outcome'] === 'unknown' && (($exp['protocol'] ?? false) === true || ($exp['status'] ?? 0) === 429));

    $mkGuard = function (array $accept = [], bool $rejectIpChange = false) use ($fReq, $respSpec, $normHeaders, $nonRetryable): array {
        $tr = new RawFixtureTransport((int) $respSpec['status'], $normHeaders, (string) $respSpec['body']);
        $cl = new Client('https://gw.example', 'key_test_1', 'secret', [
            'app_key' => $fReq['app_key'],
            'transport' => $tr,
            'retries' => $nonRetryable ? 2 : 0,
        ]);
        $lg = new Log();
        return [new BotGuard($cl, $lg, $accept, [], null, $rejectIpChange), $tr, $lg];
    };

    [$guardVerify, $trVerify] = $mkGuard();
    $caught = null;
    $res = null;
    try {
        $res = $guardVerify->verify($fReq['token'], $fReq['action'], $fReq['request_id']);
    } catch (\Throwable $e) {
        $caught = $e;
    }

    [$guardPasses, , $logPasses] = $mkGuard();
    $boolPass = $guardPasses->passes($fReq['token'], $fReq['action']);

    switch ($exp['outcome']) {
        case 'passed':
            $wantDefaultPass = $exp['step_up'] === null;
            $check(
                "fixture [$caseName]: verify() + passes()",
                $caught === null
                && $trVerify->calls === 1
                && $res !== null
                && $res->passed()
                && $res->appKey === $fReq['app_key']
                && $res->action === $fReq['action']
                && $res->requestId === $fReq['request_id']
                && $res->verifiedAt === $exp['verified_at']
                && $res->challengeKind === $exp['challenge_kind']
                && $res->riskLevel === $exp['risk_level']
                && $res->riskReasons === $exp['risk_reasons']
                && $res->origin === $exp['origin']
                && $res->stepUp() === $exp['step_up']
                && BotGuard::stepUp($res) === $exp['step_up']
                && $res->ipChanged() === $exp['ip_changed']
                && $boolPass === $wantDefaultPass
                && $guardPasses->lastStepUp() === $exp['step_up'],
            );
            if ($exp['ip_changed']) {
                [$guardStrict] = $mkGuard(['fallback' => true, 'degraded' => true, 'high_risk' => true], true);
                $check("fixture [$caseName]: reject_ip_change refuses pass", $guardStrict->passes($fReq['token'], $fReq['action']) === false);
            }
            break;

        case 'rejected':
            $check(
                "fixture [$caseName]: verify() + passes()",
                $caught === null
                && $trVerify->calls === 1
                && $res !== null
                && !$res->passed()
                && $res->rejected()
                && $res->reason === $exp['reason']
                && $res->requestId === $fReq['request_id']
                && $res->stepUp() === null
                && $res->ipChanged() === false
                && $boolPass === false
                && $guardPasses->lastStepUp() === null
                && $logPasses->lines === [],
            );
            break;

        case 'caller_error':
            $check(
                "fixture [$caseName]: verify() + passes()",
                $res === null
                && $trVerify->calls === 1
                && $caught instanceof \BotGuard\Exception\CallerErrorException
                && !($caught instanceof \BotGuard\Exception\UnknownResultException)
                && $caught->httpStatus === $exp['status']
                && $caught->errorCode === $exp['code']
                && $caught->requestId === $fReq['request_id']
                && $boolPass === false
                && $guardPasses->lastStepUp() === null
                && str_contains(implode("\n", $logPasses->lines), 'error: '),
            );
            break;

        case 'unknown':
            $isProto = $caught instanceof \BotGuard\Exception\ProtocolException;
            $check(
                "fixture [$caseName]: verify() + passes()",
                $res === null
                && $trVerify->calls === 1
                && $caught instanceof \BotGuard\Exception\UnknownResultException
                && $isProto === $exp['protocol']
                && $caught->httpStatus === $exp['status']
                && $caught->errorCode === $exp['code']
                && $caught->retryAfter === $exp['retry_after_seconds']
                && $caught->requestId === $fReq['request_id']
                && $boolPass === false
                && $guardPasses->lastStepUp() === null
                && str_contains(implode("\n", $logPasses->lines), 'error: '),
            );
            break;

        default:
            $check("fixture [$caseName]: known outcome", false);
    }
}

// Shared cross-language bgi1 intent ticket fixtures via BotGuard\Laravel\BotGuard.
$intentSuite = json_decode((string) file_get_contents(__DIR__ . '/../../../api/fixtures/intent-ticket-v1.json'), true);
$check('intent-ticket-v1.json loads', is_array($intentSuite) && ($intentSuite['version'] ?? null) === 'v1' && count($intentSuite['cases'] ?? []) >= 15);
foreach ($intentSuite['cases'] as $tc) {
    $caseName = $tc['name'];
    $lgGuard = new BotGuard(
        new Client('https://gw.example', $tc['secret_id'], $tc['secret_key'], [
            'app_key' => $tc['app_key'],
            'transport' => new Fake(''),
        ]),
        new Log(),
    );
    if ($tc['valid']) {
        $gotHash = BotGuard::hashIntent($tc['subject']);
        $gotTicket = $lgGuard->signIntent($tc['action'], $tc['subject'], (int) $tc['ttl_seconds'], (int) $tc['now']);
        $check("laravel intent fixture [$caseName]", $gotHash === $tc['intent_hash'] && $gotTicket === $tc['ticket']);
    } else {
        $caughtIntent = null;
        try {
            $lgGuard->signIntent($tc['action'], $tc['subject'], (int) $tc['ttl_seconds'], (int) $tc['now']);
        } catch (\BotGuard\Exception\CallerErrorException $e) {
            $caughtIntent = $e;
        }
        $check(
            "laravel intent fixture [$caseName] invalid",
            $caughtIntent !== null && $caughtIntent->httpStatus === 0 && $caughtIntent->errorCode === $tc['error_code'],
        );
    }
}

// Laravel passes() / verify() intent & intent_hash serialization, omission, memo isolation, and validation errors.
$fakeIntent = new Fake(',"risk_level":"low"');
$gIntent = new BotGuard(
    new Client('https://gw.example', 'key_test_1', 'secret', ['app_key' => 'app_test_1', 'transport' => $fakeIntent]),
    new Log(),
);
$check('laravel passes() without intent omits intent_hash', $gIntent->passes('tok_unset', 'login') === true && !array_key_exists('intent_hash', $fakeIntent->bodies[0]));

$subjLaravel = '订单:2026-手机-13800138000';
$hashLaravel = BotGuard::hashIntent($subjLaravel);
$check('laravel passes() with raw intent hashes locally', $gIntent->passes('tok_intent', 'login', $subjLaravel) === true
    && ($fakeIntent->bodies[1]['intent_hash'] ?? null) === $hashLaravel
    && !array_key_exists('intent', $fakeIntent->bodies[1]));

// Memo isolation: same token with different intent must NOT reuse earlier memoized pass!
$check('laravel memo isolates distinct intent subjects', $gIntent->passes('tok_intent', 'login', 'user:other@example.com') === true
    && count($fakeIntent->bodies) === 3
    && ($fakeIntent->bodies[2]['intent_hash'] ?? null) === BotGuard::hashIntent('user:other@example.com'));

// Pre-hashed intent_hash via verify() options array.
$resOpt = $gIntent->verify('tok_opt', 'login', ['request_id' => 'req-opt-1', 'intent_hash' => $hashLaravel]);
$check('laravel verify() options array intent_hash', $resOpt->passed() && ($fakeIntent->bodies[3]['intent_hash'] ?? null) === $hashLaravel);

// Invalid intent + intentHash together: verify() throws CallerErrorException, passes() returns false & logs error.
$errLog = new Log();
$gBadIntent = new BotGuard(
    new Client('https://gw.example', 'key_test_1', 'secret', ['app_key' => 'app_test_1', 'transport' => new Fake('')]),
    $errLog,
);
$check('laravel passes() fails closed and logs error on conflicting intent + intentHash',
    $gBadIntent->passes('tok', 'login', 'alice', $hashLaravel) === false
    && str_contains(implode("\n", $errLog->lines), 'error: '));

// Laravel BotGuardToken rule, botguard:action[,field] validator rule, Facade::signIntent, and <x-botguard> Widget.
$container = new \Illuminate\Container\Container();
\Illuminate\Container\Container::setInstance($container);
$ruleTransport = new Fake(',"risk_level":"low"');
$container->bindings[\BotGuard\Laravel\BotGuard::class] = new BotGuard(
    new Client('https://gw.example', 'key_test_1', 'secret', ['app_key' => 'app_test_1', 'transport' => $ruleTransport]),
    new Log(),
);
$container->bindings['config'] = new class {
    public function get(string $k, mixed $d = null): mixed {
        return [
            'botguard.public_endpoint' => 'https://gw.example/',
            'botguard.app_key' => 'app_test_1',
            'botguard.field' => 'botguard_token',
        ][$k] ?? $d;
    }
};
$validatorStub = new class {
    public ?\Closure $implicitRule = null;
    public function extendImplicit(string $name, \Closure $cb, string $msg): void { $this->implicitRule = $cb; }
};
$container->bindings['validator'] = $validatorStub;
(new \BotGuard\Laravel\BotGuardServiceProvider($container))->boot();
$ext = $validatorStub->implicitRule;
$check('ServiceProvider registers implicit botguard validator', $ext instanceof \Closure);

$fakeValidatorInstance = new class {
    /** @var array<string, mixed> */
    public array $data = ['username' => 'alice@example.com', 'nested' => ['phone' => '13800138000'], 'empty_field' => ''];
    public function getData(): array { return $this->data; }
};
$check('botguard:login without field binding omits intent_hash',
    $ext('botguard_token', 'tok_v1', ['login'], $fakeValidatorInstance) === true
    && !array_key_exists('intent_hash', $ruleTransport->bodies[0]));
$check('botguard:login,username binds request field as intent',
    $ext('botguard_token', 'tok_v2', ['login', 'username'], $fakeValidatorInstance) === true
    && ($ruleTransport->bodies[1]['intent_hash'] ?? null) === BotGuard::hashIntent('alice@example.com'));
$check('botguard:sms,nested.phone supports dot-notation request field binding',
    $ext('botguard_token', 'tok_v3', ['sms', 'nested.phone'], $fakeValidatorInstance) === true
    && ($ruleTransport->bodies[2]['intent_hash'] ?? null) === BotGuard::hashIntent('13800138000'));
$check('botguard:login,empty_field fails closed without sending unbound pass',
    $ext('botguard_token', 'tok_v4', ['login', 'empty_field'], $fakeValidatorInstance) === false
    && count($ruleTransport->bodies) === 3);
foreach ([[''], ['login', ''], ['login', 'a', 'b']] as $badParams) {
    $threwInvalidArg = false;
    try {
        $ext('botguard_token', 'tok', $badParams, $fakeValidatorInstance);
    } catch (\InvalidArgumentException) {
        $threwInvalidArg = true;
    }
    $check('botguard validator rejects malformed params ' . json_encode($badParams), $threwInvalidArg);
}

// BotGuardToken object rule with closure intent & fluent withIntentHash + Facade::signIntent + Widget subject auto-signing.
$ruleObj = (new \BotGuard\Laravel\Rules\BotGuardToken('transfer'))->withIntent(static fn (): string => 'order:99');
$check('BotGuardToken rule withIntent closure hashes locally',
    $ruleObj->passes('botguard_token', 'tok_r1') === true
    && ($ruleTransport->bodies[3]['intent_hash'] ?? null) === BotGuard::hashIntent('order:99'));
$facadeTicket = \BotGuard\Laravel\Facades\BotGuard::signIntent('transfer', 'order:99', 300, 1790000000);
$widgetSigned = new \BotGuard\Laravel\View\Widget('transfer', intent: $facadeTicket);
$widgetSubject = new \BotGuard\Laravel\View\Widget('transfer', subject: 'order:99', intentTtl: 120);
$check('Facade::signIntent & Widget intent/subject binding',
    str_starts_with($facadeTicket, 'bgi1.key_test_1.1790000300.')
    && $widgetSigned->intent === $facadeTicket
    && is_string($widgetSubject->intent)
    && str_starts_with($widgetSubject->intent, 'bgi1.key_test_1.')
    && str_contains($widgetSigned->render(), 'intent="{{ $intent }}"'));

echo $fails ? "$fails FAILED\n" : "all passed\n";
exit($fails ? 1 : 0);
}
