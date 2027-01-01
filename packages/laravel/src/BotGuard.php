<?php

declare(strict_types=1);

namespace BotGuard\Laravel;

use BotGuard\Client;
use BotGuard\Exception\BotGuardException;
use BotGuard\VerifyResult;
use Psr\Log\LoggerInterface;

/**
 * Request-scoped entry point, bound as `scoped` so its memo never leaks
 * between requests (including under Octane). A token is single-use: the
 * same token and action are verified at most once per request, so running
 * validation twice cannot burn the token.
 */
final class BotGuard
{
    /**
     * Step-up reasons. The gateway passed these tokens, but how they were
     * earned is cheap for a bot: the accessible fallback and the
     * capacity-degraded path are proof of work only, and a high-risk client
     * may be automation that solved the hardest picture. passes() and the
     * validation rules treat them as failures unless config('botguard.accept')
     * allows them; verify() returns the gateway's result unchanged.
     */
    public const STEP_UP_FALLBACK = 'STEP_UP_FALLBACK';
    public const STEP_UP_DEGRADED = 'STEP_UP_DEGRADED';
    public const STEP_UP_HIGH_RISK = 'STEP_UP_HIGH_RISK';

    /** @var array<string, VerifyResult|BotGuardException> */
    private array $memo = [];
    private VerifyResult|BotGuardException|null $last = null;
    private ?string $lastStepUp = null;

    /**
     * @param Client|\Closure(): Client $client a client, or a resolver that is
     *   only called on the first verify; it throws CallerErrorException
     *   (NOT_CONFIGURED) when BotGuard is not configured, so booting the app
     *   and rendering pages never fail for that reason.
     * @param array{fallback?: bool, degraded?: bool, high_risk?: bool} $accept
     *   step-up classes passes() lets through; all off by default.
     * @param list<string> $origins page origins a pass must come from, exact
     *   (https://shop.example.com) or https://*.example.com for any
     *   subdomain; empty checks nothing. See config('botguard.origins').
     * @param (\Closure(): ?string)|string|null $clientIp visitor IP (or lazy
     *   resolver for $request->ip()) sent when config('botguard.send_client_ip')
     *   is enabled; values that are not valid IPs are omitted safely.
     * @param bool $rejectIpChange when true, passes() treats $result->ipChanged()
     *   as a failure.
     */
    public function __construct(
        private Client|\Closure $client,
        private readonly LoggerInterface $log,
        private readonly array $accept = [],
        array $origins = [],
        private readonly \Closure|string|null $clientIp = null,
        private readonly bool $rejectIpChange = false,
    ) {
        foreach ($origins as $o) {
            $o = rtrim(strtolower(trim((string) $o)), '/');
            if (self::validOriginPattern($o)) {
                $this->origins[] = $o;
            } else {
                $this->badOrigins[] = (string) $o;
            }
        }
    }

    /** @var list<string> */
    private array $origins = [];
    /** @var list<string> */
    private array $badOrigins = [];

    /**
     * Computes the 64-character lowercase hex SHA-256 digest of $subject's exact
     * UTF-8 bytes (1–512 bytes, without trimming whitespace).
     */
    public static function hashIntent(string $subject): string
    {
        return Client::hashIntent($subject);
    }

    /**
     * Pre-signs an offline bgi1 business intent ticket for $action and $subject
     * using the configured app_key, secret_id, and secret_key.
     */
    public function signIntent(
        string $action,
        string $subject,
        int $ttlSeconds = Client::DEFAULT_INTENT_TTL,
        ?int $now = null,
    ): string {
        return $this->client()->signIntent($action, $subject, $ttlSeconds, $now);
    }

    /**
     * Full result: returns Passed/Rejected, throws CallerErrorException
     * (including NOT_CONFIGURED and a malformed action, explicit clientIp, or
     * invalid intent/intentHash) or UnknownResultException.
     *
     * @param string|array{request_id?: ?string, requestId?: ?string, client_ip?: ?string, clientIp?: ?string, intent?: ?string, intent_hash?: ?string, intentHash?: ?string}|null $requestId
     */
    public function verify(
        mixed $token,
        string $action,
        string|array|null $requestId = null,
        ?string $clientIp = null,
        ?string $intent = null,
        ?string $intentHash = null,
    ): VerifyResult {
        $token = is_string($token) ? $token : '';
        if (is_array($requestId)) {
            $opts = $requestId;
            $clientIp = array_key_exists('client_ip', $opts) ? $opts['client_ip'] : ($opts['clientIp'] ?? $clientIp);
            $intent = array_key_exists('intent', $opts) ? $opts['intent'] : $intent;
            $intentHash = array_key_exists('intent_hash', $opts) ? $opts['intent_hash'] : ($opts['intentHash'] ?? $intentHash);
            $requestId = array_key_exists('request_id', $opts) ? $opts['request_id'] : ($opts['requestId'] ?? null);
        }
        $ip = $clientIp ?? $this->resolveClientIp();
        $intentKey = is_scalar($intent) ? (string) $intent : get_debug_type($intent);
        $hashKey = is_scalar($intentHash) ? (string) $intentHash : get_debug_type($intentHash);
        $key = $action . '|' . ($ip ?? '') . '|' . $intentKey . '|' . $hashKey . '|' . $token;
        if (!array_key_exists($key, $this->memo)) {
            try {
                if (
                    ($clientIp !== null && !is_string($clientIp))
                    || ($intent !== null && !is_string($intent))
                    || ($intentHash !== null && !is_string($intentHash))
                    || ($requestId !== null && !is_string($requestId))
                ) {
                    throw new \BotGuard\Exception\CallerErrorException('BotGuard 请求未发送，参数类型错误', 0, 'INVALID_REQUEST');
                }
                $this->memo[$key] = $this->client()->verifyToken($token, $action, $requestId, $ip, $intent, $intentHash);
            } catch (BotGuardException $e) {
                $this->memo[$key] = $e;
            }
        }
        $this->last = $this->memo[$key];
        if ($this->last instanceof BotGuardException) {
            throw $this->last;
        }
        return $this->last;
    }

    /**
     * Yidun-style boolean, like yidun_captcha()->verify(): true only for a
     * pass. Configuration and availability problems also return false (fail
     * closed) but are logged as errors, so they are not mistaken for users
     * failing the check.
     */
    public function passes(mixed $token, string $action, ?string $intent = null, ?string $intentHash = null): bool
    {
        $this->lastStepUp = null;
        try {
            $result = $this->verify($token, $action, null, null, $intent, $intentHash);
            if (!$result->passed()) {
                return false;
            }
            if ($this->badOrigins !== []) {
                $this->log->error('BotGuard config botguard.origins has malformed entries, every pass is refused: ' . implode(', ', $this->badOrigins), ['action' => $action]);
                return false;
            }
            if ($this->origins !== [] && !self::originAllowed($this->origins, $result->origin)) {
                $this->log->info('BotGuard pass from an origin outside botguard.origins, treated as a failure', [
                    'action' => $action, 'origin' => $result->origin,
                ]);
                return false;
            }
            if ($this->rejectIpChange && $result->ipChanged()) {
                $this->log->info('BotGuard pass switched network prefixes, treated as a failure', [
                    'action' => $action, 'risk_reasons' => $result->riskReasons,
                ]);
                return false;
            }
            $why = self::stepUp($result);
            if ($why !== null && !$this->accepts($why)) {
                $this->lastStepUp = $why;
                $this->log->info('BotGuard pass needs a step-up, treated as a failure: ' . $why, [
                    'action' => $action, 'challenge_kind' => $result->challengeKind, 'risk_level' => $result->riskLevel,
                ]);
                return false;
            }
            return true;
        } catch (BotGuardException $e) {
            $this->log->error('BotGuard verify failed: ' . $e->getMessage(), [
                'exception' => $e::class, 'http_status' => $e->httpStatus, 'code' => $e->errorCode, 'action' => $action,
            ]);
            return false;
        }
    }

    /**
     * Whether $origin matches one of $patterns as the gateway matches allowed
     * origins: exact, or https://*.example.com for any longer host ending in
     * .example.com (not example.com itself). A null origin (older gateways)
     * matches nothing. Patterns must be lower case without a trailing slash.
     *
     * @param list<string> $patterns
     */
    public static function originAllowed(array $patterns, ?string $origin): bool
    {
        if ($origin === null || $origin === '') {
            return false;
        }
        $origin = strtolower($origin);
        foreach ($patterns as $p) {
            $i = strpos($p, '://*.');
            if ($i === false) {
                if ($p === $origin) {
                    return true;
                }
                continue;
            }
            $prefix = substr($p, 0, $i + 3);
            $suffix = substr($p, $i + 4);
            if (strlen($origin) > strlen($prefix) + strlen($suffix) && str_starts_with($origin, $prefix) && str_ends_with($origin, $suffix)) {
                return true;
            }
        }
        return false;
    }

    private static function validOriginPattern(string $p): bool
    {
        return preg_match('~^https?://(\*\.)?[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$~', $p) === 1;
    }

    /**
     * The step-up reason a passed result carries, or null: fallback first,
     * then capacity degradation, then high risk.
     */
    public static function stepUp(VerifyResult $result): ?string
    {
        return match (true) {
            !$result->passed() => null,
            $result->challengeKind === 'fallback' => self::STEP_UP_FALLBACK,
            in_array('CAPACITY_DEGRADED', $result->riskReasons, true) => self::STEP_UP_DEGRADED,
            $result->riskLevel === 'high' => self::STEP_UP_HIGH_RISK,
            default => null,
        };
    }

    /**
     * Why the last passes() call failed although the gateway passed the
     * token, e.g. to offer an SMS code instead of another captcha; null when
     * it did not fail for a step-up.
     */
    public function lastStepUp(): ?string
    {
        return $this->lastStepUp;
    }

    private function resolveClientIp(): ?string
    {
        if ($this->clientIp === null) {
            return null;
        }
        $ip = $this->clientIp instanceof \Closure ? ($this->clientIp)() : $this->clientIp;
        if (!is_string($ip) || $ip === '' || strlen($ip) > 64 || filter_var($ip, FILTER_VALIDATE_IP) === false) {
            return null;
        }
        return $ip;
    }

    private function accepts(string $why): bool
    {
        $key = [self::STEP_UP_FALLBACK => 'fallback', self::STEP_UP_DEGRADED => 'degraded', self::STEP_UP_HIGH_RISK => 'high_risk'][$why];
        return ($this->accept[$key] ?? false) === true;
    }

    /** The last result or exception, e.g. to read riskLevel after a pass. */
    public function last(): VerifyResult|BotGuardException|null
    {
        return $this->last;
    }

    private function client(): Client
    {
        if ($this->client instanceof \Closure) {
            $this->client = ($this->client)();
        }
        return $this->client;
    }
}
