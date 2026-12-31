<?php

declare(strict_types=1);

namespace BotGuard;

use BotGuard\Exception\CallerErrorException;

/**
 * One verify call. Keep requestId stable for the whole business operation:
 * retries after an unknown result must reuse it, never mint a new one.
 */
final class VerifyRequest
{
    private const INTENT_HASH_PATTERN = '/\A[0-9a-f]{64}\z/';

    public function __construct(
        public readonly string $appKey,
        public readonly string $token,
        public readonly string $action,
        public readonly string $requestId,
        public readonly ?string $clientIp = null,
        public readonly ?string $intent = null,
        public readonly ?string $intentHash = null,
    ) {
    }

    /** A UUID v4, suitable as request_id. */
    public static function newRequestId(): string
    {
        $b = random_bytes(16);
        $b[6] = chr((ord($b[6]) & 0x0f) | 0x40);
        $b[8] = chr((ord($b[8]) & 0x3f) | 0x80);
        return vsprintf('%s%s-%s-%s-%s-%s%s%s', str_split(bin2hex($b), 4));
    }

    public function resolveIntentHash(): ?string
    {
        $hasIntent = $this->intent !== null && $this->intent !== '';
        $hasHash = $this->intentHash !== null && $this->intentHash !== '';
        if ($hasIntent && $hasHash) {
            throw new CallerErrorException('BotGuard 请求未发送，intent 与 intent_hash 不能同时传入', 0, 'INVALID_REQUEST');
        }
        if ($hasIntent) {
            return Client::hashIntent((string) $this->intent);
        }
        if ($hasHash) {
            if (preg_match(self::INTENT_HASH_PATTERN, (string) $this->intentHash) !== 1) {
                throw new CallerErrorException('BotGuard 请求未发送，intent_hash 格式错误：应为 64 位小写十六进制 SHA-256', 0, 'INVALID_REQUEST');
            }
            return $this->intentHash;
        }
        return null;
    }

    public function toJson(?string $resolvedIntentHash = null): string
    {
        $body = [
            'app_key' => $this->appKey,
            'token' => $this->token,
            'action' => $this->action,
            'request_id' => $this->requestId,
        ];
        if ($this->clientIp !== null && $this->clientIp !== '') {
            $body['client_ip'] = $this->clientIp;
        }
        $hash = $resolvedIntentHash ?? $this->resolveIntentHash();
        if ($hash !== null && $hash !== '') {
            $body['intent_hash'] = $hash;
        }
        return json_encode($body, JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR);
    }
}
